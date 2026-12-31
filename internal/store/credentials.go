package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"time"
	"unicode/utf8"
)

// Account contains the stored password hash and encrypted TOTP secret. It is
// intended only for the authentication service, never for a client response.
type Account struct {
	ID                         int64
	Username, Password, Secret string
	Role                       int
	Generation                 int64
}

func (s *Store) Account(ctx context.Context, username string) (Account, error) {
	username, err := normalizedUsername(username)
	if err != nil {
		return Account{}, ErrNotFound
	}
	var account Account
	err = s.DB.QueryRowContext(ctx, `SELECT c.member_id,c.username,c.password_hash,
		COALESCE(c.totp_secret,''),r.role,c.generation FROM credentials c
		JOIN member_rights r USING(member_id)
		WHERE c.username=$1 AND c.password_hash IS NOT NULL AND r.role>=2`, username).Scan(
		&account.ID, &account.Username, &account.Password, &account.Secret, &account.Role, &account.Generation)
	if err != nil {
		return Account{}, mapDBError(err)
	}
	return account, nil
}

// Bootstrap creates an invited administrator only while no ready admin exists.
func (s *Store) Bootstrap(ctx context.Context, first, last string, birth time.Time, username, key string) (int64, error) {
	first, last, birth, err := memberFields(first, last, birth, 3)
	if err != nil {
		return 0, err
	}
	username, err = normalizedUsername(username)
	if err != nil {
		return 0, err
	}
	keyDigest, err := readDigest(key)
	if err != nil {
		return 0, err
	}
	var id int64
	err = s.write(ctx, func(tx *sql.Tx) error {
		ready, err := readyAdminExists(ctx, tx, `true`)
		if err != nil {
			return err
		}
		if ready {
			return ErrConflict
		}
		id, err = insertMember(ctx, tx, first, last, birth, 3)
		if err != nil {
			return err
		}
		if err := issueInvite(ctx, tx, id, username, keyDigest, false); err != nil {
			return err
		}
		return audit(ctx, tx, "admin.bootstrap", 0, id)
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

func (s *Store) Invite(ctx context.Context, actor, id int64, username, key string, resetOTP bool) error {
	username, err := normalizedUsername(username)
	if err != nil || id <= 0 {
		return ErrInvalid
	}
	keyDigest, err := readDigest(key)
	if err != nil {
		return err
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := requireAdmin(ctx, tx, actor); err != nil {
			return err
		}
		role, err := memberRole(ctx, tx, id)
		if err != nil {
			return err
		}
		if role < 2 {
			return ErrDenied
		}
		if err := protectLastAdmin(ctx, tx, actor, id); err != nil {
			return err
		}
		if err := issueInvite(ctx, tx, id, username, keyDigest, resetOTP); err != nil {
			return err
		}
		action := "auth.invite"
		if resetOTP {
			action = "auth.invite_reset_totp"
		}
		return audit(ctx, tx, action, actor, id)
	})
}

func issueInvite(ctx context.Context, tx *sql.Tx, id int64, username string, key []byte, resetOTP bool) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO credentials(member_id,username) VALUES($1,$2)
		ON CONFLICT(member_id) DO UPDATE SET username=EXCLUDED.username, password_hash=NULL,
		generation=credentials.generation+1, totp_secret=CASE WHEN $3 THEN NULL ELSE credentials.totp_secret END,
		last_totp_step=CASE WHEN $3 THEN NULL ELSE credentials.last_totp_step END`, id, username, resetOTP); err != nil {
		return mapDBError(err)
	}
	if err := revokeSessions(ctx, tx, id); err != nil {
		return err
	}
	if resetOTP {
		if _, err := tx.ExecContext(ctx, `DELETE FROM auth_recovery WHERE member_id=$1`, id); err != nil {
			return err
		}
	}
	// A caller must supply a fresh key. Do not silently renew an identical
	// invitation even for the same member; uniqueness violations roll back.
	if _, err := tx.ExecContext(ctx, `DELETE FROM auth_invites WHERE member_id=$1 AND key_digest<>$2`, id, key); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO auth_invites(key_digest,member_id,expires_at)
		VALUES($1,$2,clock_timestamp()+interval '1 hour')`, key, id)
	return mapDBError(err)
}

func (s *Store) Redeem(ctx context.Context, key, password string) error {
	keyDigest, err := readDigest(key)
	if err != nil {
		return ErrNotFound
	}
	if !validOpaque(password) {
		return ErrInvalid
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		var id int64
		err := tx.QueryRowContext(ctx, `DELETE FROM auth_invites i USING member_rights r
			WHERE i.key_digest=$1 AND i.expires_at>clock_timestamp() AND i.member_id=r.member_id AND r.role>=2
			RETURNING i.member_id`, keyDigest).Scan(&id)
		if err != nil {
			return mapDBError(err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE credentials SET password_hash=$2,generation=generation+1 WHERE member_id=$1`, id, password); err != nil {
			return err
		}
		return audit(ctx, tx, "auth.redeem", id, id)
	})
}

func changeCredentialRole(ctx context.Context, tx *sql.Tx, id int64, role int) error {
	if err := revokeSessions(ctx, tx, id); err != nil {
		return err
	}
	if role >= 2 {
		_, err := tx.ExecContext(ctx, `UPDATE credentials SET generation=generation+1 WHERE member_id=$1`, id)
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM auth_invites WHERE member_id=$1`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM auth_recovery WHERE member_id=$1`, id); err != nil {
		return err
	}
	// Preserve the generation across revocation and any later regrant.
	_, err := tx.ExecContext(ctx, `UPDATE credentials SET username=NULL,password_hash=NULL,totp_secret=NULL,
		last_totp_step=NULL,generation=generation+1 WHERE member_id=$1`, id)
	return err
}

func revokeSessions(ctx context.Context, tx *sql.Tx, id int64) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM auth_sessions WHERE member_id=$1`, id)
	return err
}

// readDigest accepts the usual hex or base64 encodings of a SHA-256 digest and
// stores exactly its 32 bytes, not any original token or alternate encoding.
func readDigest(key string) ([]byte, error) {
	if len(key) == sha256.Size*2 {
		if decoded, err := hex.DecodeString(key); err == nil {
			return decoded, nil
		}
	}
	if len(key) == 43 || len(key) == 44 {
		for _, enc := range []*base64.Encoding{base64.RawURLEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.StdEncoding} {
			if decoded, err := enc.Strict().DecodeString(key); err == nil && len(decoded) == sha256.Size {
				return decoded, nil
			}
		}
	}
	return nil, ErrInvalid
}

func validOpaque(s string) bool {
	return len(s) > 0 && len(s) <= 8192 && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}
