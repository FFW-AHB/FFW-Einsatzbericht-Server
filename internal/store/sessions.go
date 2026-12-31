package store

import (
	"bytes"
	"context"
	"database/sql"
)

const (
	stageFull   = "full"
	stageOTP    = "otp"
	stageEnroll = "enroll"
	fullSeconds = 12 * 60 * 60
	otpSeconds  = 5 * 60
)

// Session is an authentication stage tied to a particular credential generation.
type Session struct {
	Account Account
	Stage   string
}

type fullSessionKey struct{}

type fullSessionGuard struct {
	key                  string
	memberID, generation int64
}

// WithFullSession binds protected browser writes to the exact session that
// authorized the request. Local operator and non-session operations do not use it.
func WithFullSession(ctx context.Context, key string, account Account) context.Context {
	return context.WithValue(ctx, fullSessionKey{}, fullSessionGuard{key, account.ID, account.Generation})
}

func checkFullSession(ctx context.Context, tx *sql.Tx) error {
	guard, ok := ctx.Value(fullSessionKey{}).(fullSessionGuard)
	if !ok {
		return nil
	}
	digest, err := readDigest(guard.key)
	if err != nil {
		return ErrDenied
	}
	session, err := getSession(ctx, tx, digest)
	if err == ErrNotFound {
		return ErrDenied
	}
	if err != nil {
		return err
	}
	if session.Stage != stageFull || session.Account.ID != guard.memberID || session.Account.Generation != guard.generation {
		return ErrDenied
	}
	return nil
}

func (s *Store) NewSession(ctx context.Context, account Account, key, stage string) error {
	digest, err := readDigest(key)
	if err != nil {
		return err
	}
	if stage != stageFull && stage != stageOTP && stage != stageEnroll {
		return ErrInvalid
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		otp, err := hasCurrentAccount(ctx, tx, account)
		if err != nil {
			return err
		}
		if otp != (stage == stageOTP) {
			return ErrDenied
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM auth_sessions WHERE expires_at<=statement_timestamp()`); err != nil {
			return err
		}
		return insertSession(ctx, tx, account.ID, account.Generation, digest, stage)
	})
}

func (s *Store) Session(ctx context.Context, key string) (Session, error) {
	digest, err := readDigest(key)
	if err != nil {
		return Session{}, ErrNotFound
	}
	return getSession(ctx, s.DB, digest)
}

func (s *Store) Logout(ctx context.Context, key string) error {
	digest, err := readDigest(key)
	if err != nil {
		return ErrNotFound
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM auth_sessions WHERE key_digest=$1`, digest)
		return err
	})
}

// FinishOTP consumes the short-lived challenge and the verified factor in the
// same transaction that creates the full session. The caller verifies the TOTP
// value cryptographically and supplies the time step on which it was accepted.
func (s *Store) FinishOTP(ctx context.Context, key, newKey string, step int64, recovery string) error {
	oldDigest, err := readDigest(key)
	if err != nil {
		return ErrNotFound
	}
	newDigest, err := readDigest(newKey)
	if err != nil {
		return err
	}
	if bytes.Equal(oldDigest, newDigest) {
		return ErrConflict
	}
	var code []byte
	if recovery != "" {
		code, err = readDigest(recovery)
		if err != nil {
			return err
		}
	} else if step < 0 {
		return ErrInvalid
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		session, err := getSession(ctx, tx, oldDigest)
		if err != nil {
			return err
		}
		account := session.Account
		if session.Stage != stageOTP || account.Secret == "" {
			return ErrNotFound
		}
		if code != nil {
			res, err := tx.ExecContext(ctx, `DELETE FROM auth_recovery WHERE member_id=$1 AND code_digest=$2`, account.ID, code)
			if err := requireChange(res, err, ErrConflict); err != nil {
				return err
			}
			if err := audit(ctx, tx, "auth.recovery_used", account.ID, account.ID); err != nil {
				return err
			}
		} else {
			res, err := tx.ExecContext(ctx, `UPDATE credentials SET last_totp_step=$2 WHERE member_id=$1
				AND (last_totp_step IS NULL OR last_totp_step<$2)`, account.ID, step)
			if err := requireChange(res, err, ErrConflict); err != nil {
				return err
			}
		}
		if err := insertSession(ctx, tx, account.ID, account.Generation, newDigest, stageFull); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM auth_sessions WHERE key_digest=$1 AND expires_at>clock_timestamp()`, oldDigest)
		return requireChange(res, err, ErrNotFound)
	})
}

// SetTOTP changes a web account's encrypted TOTP secret and recovery digests
// against the authenticated generation. A fresh verified step is required to
// change an existing setting, including when secret is empty (disable TOTP).
func (s *Store) SetTOTP(ctx context.Context, account Account, secret string, step int64, recovery []string) error {
	if step < 0 || (secret == "" && len(recovery) != 0) || (secret != "" && !validOpaque(secret)) || len(recovery) > 100 {
		return ErrInvalid
	}
	codes := make([][]byte, 0, len(recovery))
	for _, key := range recovery {
		digest, err := readDigest(key)
		if err != nil {
			return err
		}
		codes = append(codes, digest)
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := hasCurrentAccount(ctx, tx, account); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE credentials SET totp_secret=NULLIF($2,''),
			last_totp_step=CASE WHEN $2='' THEN NULL ELSE $3 END,generation=generation+1
			WHERE member_id=$1 AND ($2<>'' OR totp_secret IS NOT NULL)
			AND (last_totp_step IS NULL OR last_totp_step<$3)`, account.ID, secret, step)
		if err := requireChange(res, err, ErrConflict); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM auth_recovery WHERE member_id=$1`, account.ID); err != nil {
			return err
		}
		for _, digest := range codes {
			if _, err := tx.ExecContext(ctx, `INSERT INTO auth_recovery(member_id,code_digest) VALUES($1,$2)`, account.ID, digest); err != nil {
				return mapDBError(err)
			}
		}
		if err := revokeSessions(ctx, tx, account.ID); err != nil {
			return err
		}
		action := "auth.totp_set"
		if secret == "" {
			action = "auth.totp_disable"
		}
		return audit(ctx, tx, action, account.ID, account.ID)
	})
}

func hasCurrentAccount(ctx context.Context, tx *sql.Tx, a Account) (bool, error) {
	var otp bool
	err := tx.QueryRowContext(ctx, `SELECT c.totp_secret IS NOT NULL
		FROM credentials c JOIN member_rights r USING(member_id)
		WHERE c.member_id=$1 AND c.generation=$2 AND c.password_hash IS NOT NULL AND r.role>=2`, a.ID, a.Generation).Scan(&otp)
	return otp, mapDBError(err)
}

func insertSession(ctx context.Context, tx *sql.Tx, id, generation int64, digest []byte, stage string) error {
	seconds := otpSeconds
	if stage == stageFull {
		seconds = fullSeconds
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO auth_sessions(key_digest,member_id,generation,stage,expires_at)
		VALUES($1,$2,$3,$4,clock_timestamp()+$5::integer*interval '1 second')`, digest, id, generation, stage, seconds)
	return mapDBError(err)
}

func getSession(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, digest []byte) (Session, error) {
	var session Session
	a := &session.Account
	err := q.QueryRowContext(ctx, `SELECT c.member_id,c.username,c.password_hash,COALESCE(c.totp_secret,''),
		r.role,c.generation,s.stage FROM auth_sessions s JOIN credentials c USING(member_id)
		JOIN member_rights r USING(member_id) WHERE s.key_digest=$1 AND s.expires_at>clock_timestamp()
		AND s.generation=c.generation AND c.password_hash IS NOT NULL AND r.role>=2`, digest).Scan(
		&a.ID, &a.Username, &a.Password, &a.Secret, &a.Role, &a.Generation, &session.Stage)
	if err != nil {
		return Session{}, mapDBError(err)
	}
	return session, nil
}

func requireChange(res sql.Result, err, missing error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return missing
	}
	return nil
}
