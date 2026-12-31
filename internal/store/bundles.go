package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Bundle struct {
	ID        int64
	Filename  string
	Templates []BundleTemplate
	Active    bool
	Data      []byte
}

type BundleTemplate struct{ ID, Version, Name, Digest string }

// Keep the archive size aligned with ffwt.MaxSize and migration 003.
const maxBundleSize = 10 << 20

var (
	bundleIDPattern      = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[.-][a-z0-9]+){2,}$`)
	bundleVersionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)
	bundleDigestPattern  = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// One statement reads a consistent view of the bundle and its templates. The
// listing does not select or load bytea payloads.
const bundleProjection = `SELECT b.id,b.filename,b.active,(
	SELECT json_agg(json_build_object('ID',p.template_id,'Version',p.version,'Name',t.name,'Digest',p.digest) ORDER BY t.ordinal)
	FROM bundle_templates t JOIN template_pins p USING(identity_key) WHERE t.bundle_id=b.id
)`

func (s *Store) Bundles(ctx context.Context) ([]Bundle, error) {
	rows, err := s.DB.QueryContext(ctx, bundleProjection+` FROM template_bundles b ORDER BY b.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	bundles := []Bundle{}
	for rows.Next() {
		b, err := scanBundle(rows, false)
		if err != nil {
			return nil, err
		}
		bundles = append(bundles, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return bundles, nil
}

// Bundle loads a single archive for download. Read authorization is the caller's responsibility.
func (s *Store) Bundle(ctx context.Context, id int64) (Bundle, error) {
	return scanBundle(s.DB.QueryRowContext(ctx, bundleProjection+`,b.data FROM template_bundles b WHERE b.id=$1`, id), true)
}

func scanBundle(row interface{ Scan(...any) error }, payload bool) (Bundle, error) {
	var b Bundle
	var metadata []byte
	dest := []any{&b.ID, &b.Filename, &b.Active, &metadata}
	if payload {
		dest = append(dest, &b.Data)
	}
	if err := row.Scan(dest...); err != nil {
		return Bundle{}, mapDBError(err)
	}
	if err := json.Unmarshal(metadata, &b.Templates); err != nil {
		return Bundle{}, err
	}
	return b, nil
}

// SaveBundle accepts already validated archive bytes and corresponding template
// metadata. Uploads start inactive; an identical re-upload changes no state.
// Archives may share identical template versions. Every version stays bound to
// its initial digest even after all referencing archives have been deleted.
func (s *Store) SaveBundle(ctx context.Context, actor int64, b Bundle) (int64, error) {
	b.Filename = strings.TrimSpace(b.Filename)
	if err := validateBundleMetadata(b); err != nil {
		return 0, err
	}
	sum := sha256.Sum256(b.Data)
	var id int64
	err := s.write(ctx, func(tx *sql.Tx) error {
		if err := requireAdmin(ctx, tx, actor); err != nil {
			return err
		}
		var stored []byte
		err := tx.QueryRowContext(ctx, `SELECT id,data FROM template_bundles WHERE archive_hash=$1`, sum[:]).Scan(&id, &stored)
		if err == nil {
			if !bytes.Equal(b.Data, stored) {
				return ErrConflict
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO template_bundles(filename,archive_hash,data) VALUES($1,$2,$3) RETURNING id`, b.Filename, sum[:], b.Data).Scan(&id); err != nil {
			return mapDBError(err)
		}
		for ordinal, t := range b.Templates {
			// Neither component can contain NUL. Compare the full identity as
			// well as the content digest before accepting a matching index key.
			key := sha256.Sum256([]byte(t.ID + "\x00" + t.Version))
			if _, err := tx.ExecContext(ctx, `INSERT INTO template_pins(identity_key,template_id,version,digest) VALUES($1,$2,$3,$4)
				ON CONFLICT(identity_key) DO NOTHING`, key[:], t.ID, t.Version, t.Digest); err != nil {
				return err
			}
			result, err := tx.ExecContext(ctx, `INSERT INTO bundle_templates(bundle_id,ordinal,identity_key,name)
				SELECT $1,$2,identity_key,$3 FROM template_pins WHERE identity_key=$4 AND template_id=$5 AND version=$6 AND digest=$7`,
				id, ordinal, bundleDisplayName(t.Name), key[:], t.ID, t.Version, t.Digest)
			if err != nil {
				return mapDBError(err)
			}
			count, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if count == 0 {
				return ErrConflict // pinned to another digest, including after deletion
			}
		}
		return auditResource(ctx, tx, "bundle.create", actor, id)
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

func validateBundleMetadata(b Bundle) error {
	if len(b.Data) == 0 || len(b.Data) > maxBundleSize || len(b.Templates) == 0 || len(b.Templates) > 64 ||
		len(b.Filename) <= 5 || len(b.Filename) > 240 || !validResourceText(b.Filename, 240) ||
		strings.ContainsAny(b.Filename, `/\`) || !strings.EqualFold(b.Filename[len(b.Filename)-5:], ".ffwt") {
		return ErrInvalid
	}
	seen := make(map[[2]string]bool, len(b.Templates))
	for _, t := range b.Templates {
		key := [2]string{t.ID, t.Version}
		if seen[key] || !bundleIDPattern.MatchString(t.ID) || !bundleVersionPattern.MatchString(t.Version) ||
			len(t.Name) > 100 || !utf8.ValidString(t.Name) || strings.TrimSpace(t.Name) == "" ||
			!bundleDigestPattern.MatchString(t.Digest) {
			return ErrInvalid
		}
		seen[key] = true
	}
	return nil
}

// Archive names support more whitespace and control characters than PostgreSQL
// text and the list view. Normalize only the display projection; retain the
// exact original bytes for download.
func bundleDisplayName(name string) string {
	words := strings.FieldsFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
	if len(words) == 0 {
		return "Unbenannte Vorlage"
	}
	return strings.Join(words, " ")
}

func (s *Store) SetBundleActive(ctx context.Context, actor, id int64, active bool) error {
	if id <= 0 {
		return ErrInvalid
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := requireAdmin(ctx, tx, actor); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `UPDATE template_bundles SET active=$2 WHERE id=$1 RETURNING id`, id, active).Scan(&id); err != nil {
			return mapDBError(err)
		}
		action := "bundle.deactivate"
		if active {
			action = "bundle.activate"
		}
		return auditResource(ctx, tx, action, actor, id)
	})
}

func (s *Store) DeleteBundle(ctx context.Context, actor, id int64) error {
	if id <= 0 {
		return ErrInvalid
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := requireAdmin(ctx, tx, actor); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `DELETE FROM template_bundles WHERE id=$1 RETURNING id`, id).Scan(&id); err != nil {
			return mapDBError(err)
		}
		return auditResource(ctx, tx, "bundle.delete", actor, id)
	})
}
