package store

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	ErrNotFound  = errors.New("not found")
	ErrConflict  = errors.New("conflict")
	ErrDenied    = errors.New("denied")
	ErrLastAdmin = errors.New("cannot change the last ready administrator")
	ErrInvalid   = errors.New("invalid input")
)

// Member is the directory projection; it never contains credential material.
type Member struct {
	ID          int64
	First, Last string
	Birth       time.Time
	Role        int
	Username    string
	Ready       bool
	TOTP        bool
}

func (s *Store) Members(ctx context.Context) ([]Member, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT m.id,m.first_name,m.last_name,m.birth,
		COALESCE(r.role,0),COALESCE(c.username,''),
		COALESCE(r.role>=2 AND c.password_hash IS NOT NULL,false),
		COALESCE(r.role>=2 AND c.totp_secret IS NOT NULL,false)
		FROM members m LEFT JOIN member_rights r ON r.member_id=m.id
		LEFT JOIN credentials c ON c.member_id=m.id ORDER BY m.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	members := []Member{}
	for rows.Next() {
		var m Member
		if err := rows.Scan(&m.ID, &m.First, &m.Last, &m.Birth, &m.Role, &m.Username, &m.Ready, &m.TOTP); err != nil {
			return nil, err
		}
		members = append(members, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return members, nil
}

// SaveMember creates a member when id is zero; otherwise it preserves the ID.
func (s *Store) SaveMember(ctx context.Context, actor, id int64, first, last string, birth time.Time, role int) (int64, error) {
	first, last, birth, err := memberFields(first, last, birth, role)
	if err != nil || id < 0 {
		return 0, ErrInvalid
	}
	err = s.write(ctx, func(tx *sql.Tx) error {
		if err := requireAdmin(ctx, tx, actor); err != nil {
			return err
		}
		if id == 0 {
			created, err := insertMember(ctx, tx, first, last, birth, role)
			if err != nil {
				return err
			}
			id = created
			return audit(ctx, tx, "member.create", actor, id)
		}
		oldRole, err := memberRole(ctx, tx, id)
		if err != nil {
			return err
		}
		if oldRole == 3 && role < 3 {
			if err := protectLastAdmin(ctx, tx, actor, id); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE members SET first_name=$2,last_name=$3,birth=$4 WHERE id=$1`, id, first, last, birth); err != nil {
			return err
		}
		if oldRole != role {
			if err := setRight(ctx, tx, id, role); err != nil {
				return err
			}
			if err := changeCredentialRole(ctx, tx, id, role); err != nil {
				return err
			}
			if err := audit(ctx, tx, "member.role", actor, id); err != nil {
				return err
			}
		}
		return audit(ctx, tx, "member.update", actor, id)
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

func (s *Store) DeleteMember(ctx context.Context, actor, id int64) error {
	if id <= 0 {
		return ErrInvalid
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := requireAdmin(ctx, tx, actor); err != nil {
			return err
		}
		if _, err := memberRole(ctx, tx, id); err != nil {
			return err
		}
		if err := protectLastAdmin(ctx, tx, actor, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM members WHERE id=$1`, id); err != nil {
			return err
		}
		return audit(ctx, tx, "member.delete", actor, id)
	})
}

func memberFields(first, last string, birth time.Time, role int) (string, string, time.Time, error) {
	first, last = strings.TrimSpace(first), strings.TrimSpace(last)
	validName := func(s string) bool {
		if n := utf8.RuneCountInString(s); n < 1 || n > 100 || !utf8.ValidString(s) {
			return false
		}
		return strings.IndexFunc(s, unicode.IsControl) == -1
	}
	y, m, d := birth.Date()
	birth = time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	y, m, d = time.Now().Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	if !validName(first) || !validName(last) || birth.Year() < 1900 || birth.After(today) || role < 0 || role > 3 {
		return "", "", time.Time{}, ErrInvalid
	}
	return first, last, birth, nil
}

var usernamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._@+-]{0,63}$`)

func normalizedUsername(name string) (string, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if !usernamePattern.MatchString(name) {
		return "", ErrInvalid
	}
	return name, nil
}

func insertMember(ctx context.Context, tx *sql.Tx, first, last string, birth time.Time, role int) (int64, error) {
	var id int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO members(first_name,last_name,birth) VALUES($1,$2,$3) RETURNING id`, first, last, birth).Scan(&id); err != nil {
		return 0, err
	}
	return id, setRight(ctx, tx, id, role)
}

func setRight(ctx context.Context, tx *sql.Tx, id int64, role int) error {
	if role == 0 {
		_, err := tx.ExecContext(ctx, `DELETE FROM member_rights WHERE member_id=$1`, id)
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO member_rights(member_id,role) VALUES($1,$2)
		ON CONFLICT(member_id) DO UPDATE SET role=EXCLUDED.role`, id, role)
	return err
}

func memberRole(ctx context.Context, tx *sql.Tx, id int64) (int, error) {
	var role int
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(r.role,0) FROM members m
		LEFT JOIN member_rights r ON r.member_id=m.id WHERE m.id=$1`, id).Scan(&role)
	return role, mapDBError(err)
}

func requireAdmin(ctx context.Context, tx *sql.Tx, actor int64) error {
	if actor == 0 { // trusted local CLI
		return nil
	}
	ready, err := readyAdminExists(ctx, tx, `r.member_id=$1`, actor)
	if err != nil {
		return err
	}
	if !ready {
		return ErrDenied
	}
	return nil
}

func protectLastAdmin(ctx context.Context, tx *sql.Tx, actor, target int64) error {
	if actor != target { // the currently authorized web actor is another ready admin (or CLI)
		return nil
	}
	other, err := readyAdminExists(ctx, tx, `r.member_id<>$1`, target)
	if err != nil {
		return err
	}
	if !other {
		return ErrLastAdmin
	}
	return nil
}

func readyAdminExists(ctx context.Context, tx *sql.Tx, condition string, args ...any) (bool, error) {
	// condition is exclusively a fixed predicate supplied by store code.
	var ready bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM member_rights r
		JOIN credentials c USING(member_id) WHERE r.role=3 AND c.password_hash IS NOT NULL AND `+condition+`)`, args...).Scan(&ready)
	return ready, err
}

func audit(ctx context.Context, tx *sql.Tx, action string, actor, member int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO audit_log(action,actor_id,member_id) VALUES($1,$2,$3)`, action, actor, member)
	return err
}

func mapDBError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	var state interface{ SQLState() string }
	if errors.As(err, &state) && state.SQLState() == "23505" {
		return ErrConflict
	}
	return err
}
