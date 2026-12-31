package store

import (
	"context"
	"database/sql"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Vehicle struct {
	ID   int64
	Name string
}

func (s *Store) Vehicles(ctx context.Context) ([]Vehicle, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id,name FROM vehicles ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	vehicles := []Vehicle{}
	for rows.Next() {
		var v Vehicle
		if err := rows.Scan(&v.ID, &v.Name); err != nil {
			return nil, err
		}
		vehicles = append(vehicles, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return vehicles, nil
}

// SaveVehicle creates a vehicle when id is zero; otherwise it preserves the ID.
func (s *Store) SaveVehicle(ctx context.Context, actor, id int64, name string) (int64, error) {
	name = strings.TrimSpace(name)
	if id < 0 || !validResourceText(name, 100) {
		return 0, ErrInvalid
	}
	// Use a Unicode case-folded key independent of the database locale.
	key := strings.Map(func(r rune) rune {
		min := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f < min {
				min = f
			}
		}
		return min
	}, name)
	err := s.write(ctx, func(tx *sql.Tx) error {
		if err := requireAdmin(ctx, tx, actor); err != nil {
			return err
		}
		if id == 0 {
			if err := tx.QueryRowContext(ctx, `INSERT INTO vehicles(name,name_key) VALUES($1,$2) RETURNING id`, name, key).Scan(&id); err != nil {
				return mapDBError(err)
			}
			return auditResource(ctx, tx, "vehicle.create", actor, id)
		}
		if err := tx.QueryRowContext(ctx, `UPDATE vehicles SET name=$2,name_key=$3 WHERE id=$1 RETURNING id`, id, name, key).Scan(&id); err != nil {
			return mapDBError(err)
		}
		return auditResource(ctx, tx, "vehicle.update", actor, id)
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

func (s *Store) DeleteVehicle(ctx context.Context, actor, id int64) error {
	if id <= 0 {
		return ErrInvalid
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := requireAdmin(ctx, tx, actor); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `DELETE FROM vehicles WHERE id=$1 RETURNING id`, id).Scan(&id); err != nil {
			return mapDBError(err)
		}
		return auditResource(ctx, tx, "vehicle.delete", actor, id)
	})
}

func validResourceText(s string, maxRunes int) bool {
	n := utf8.RuneCountInString(s)
	return n > 0 && n <= maxRunes && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) == -1
}

func auditResource(ctx context.Context, tx *sql.Tx, action string, actor, resource int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO audit_log(action,actor_id,resource_id) VALUES($1,$2,$3)`, action, actor, resource)
	return err
}
