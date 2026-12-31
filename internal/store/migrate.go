// Package store persists members, rights and web authentication in PostgreSQL.
package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Store uses the caller's PostgreSQL connection pool. The caller registers the driver.
type Store struct{ DB *sql.DB }

//go:embed migrations/*.sql
var migrationFiles embed.FS

// A stable, project-specific transaction advisory lock serializes schema changes
// and writes involving authorization, credential generations or token use.
const writeLock int64 = 0x4646574148425354

func (s *Store) write(ctx context.Context, run func(*sql.Tx) error) error {
	// Read committed ensures queries after acquiring the lock see the previous
	// lock holder's commits, even if the configured database default is different.
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, writeLock); err != nil {
		return err
	}
	if err := checkFullSession(ctx, tx); err != nil {
		return err
	}
	if err := run(tx); err != nil {
		return err
	}
	return tx.Commit()
}

type migration struct {
	version        int
	body, checksum string
}

func migrations() ([]migration, error) {
	files, err := migrationFiles.ReadDir("migrations")
	if err != nil {
		return nil, err
	}
	var out []migration
	for _, f := range files {
		prefix, _, ok := strings.Cut(f.Name(), "_")
		version, err := strconv.Atoi(prefix)
		if !ok || err != nil || len(prefix) != 3 || version != len(out)+1 {
			return nil, fmt.Errorf("invalid migration sequence at %s", f.Name())
		}
		body, err := migrationFiles.ReadFile("migrations/" + f.Name())
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(body)
		out = append(out, migration{version, string(body), hex.EncodeToString(sum[:])})
	}
	return out, nil
}

// Migrate applies all pending embedded migrations atomically and refuses a
// database with an unknown, incomplete or modified migration history.
func (s *Store) Migrate(ctx context.Context) error {
	files, err := migrations()
	if err != nil {
		return err
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
			version integer PRIMARY KEY CHECK (version > 0),
			checksum text NOT NULL CHECK (char_length(checksum) = 64),
			applied_at timestamptz NOT NULL DEFAULT clock_timestamp()
		)`); err != nil {
			return err
		}
		applied, err := tx.QueryContext(ctx, `SELECT version, checksum FROM schema_migrations ORDER BY version`)
		if err != nil {
			return err
		}
		defer applied.Close()
		n := 0
		for applied.Next() {
			var version int
			var checksum string
			if err := applied.Scan(&version, &checksum); err != nil {
				return err
			}
			if version > len(files) {
				return fmt.Errorf("database schema version %d is newer than supported version %d", version, len(files))
			}
			if version != n+1 {
				return errors.New("non-contiguous database migration history")
			}
			if checksum != files[n].checksum {
				return fmt.Errorf("database migration %d checksum mismatch", version)
			}
			n++
		}
		if err := applied.Err(); err != nil {
			return err
		}
		for _, m := range files[n:] {
			if _, err := tx.ExecContext(ctx, m.body); err != nil {
				return fmt.Errorf("apply migration %d: %w", m.version, err)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, checksum) VALUES ($1,$2)`, m.version, m.checksum); err != nil {
				return fmt.Errorf("record migration %d: %w", m.version, err)
			}
		}
		return nil
	})
}
