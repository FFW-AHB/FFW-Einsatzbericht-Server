package store

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// A fresh schema per test keeps fixtures away from the configured database's
// application tables. The test role only needs permission to create schemas.
func testDB(t *testing.T) (*sql.DB, string) {
	t.Helper()
	dsn := os.Getenv("FFW_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("FFW_TEST_DATABASE_URL is not set")
	}
	base, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = base.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	schema := fmt.Sprintf("ffw_store_test_%d_%d", os.Getpid(), time.Now().UnixNano())
	if _, err := base.ExecContext(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := base.ExecContext(ctx, `DROP SCHEMA `+schema+` CASCADE`); err != nil {
			t.Error(err)
		}
	})
	// Verify the input with pgx. Both PostgreSQL URL and keyword DSNs work.
	if _, err := pgx.ParseConfig(dsn); err != nil {
		t.Fatal(err)
	}
	if u, err := url.Parse(dsn); err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql") {
		q := u.Query()
		q.Set("search_path", schema)
		u.RawQuery = q.Encode()
		dsn = u.String()
	} else {
		dsn += " search_path=" + schema
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, dsn
}

func TestMigrateConcurrent(t *testing.T) {
	db, _ := testDB(t)
	s := &Store{DB: db}
	ctx := t.Context()
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			if err := s.Migrate(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	var count int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&count); err != nil || count < 1 {
		t.Fatalf("migration ledger entries: %d, %v", count, err)
	}
}

func TestMigrateFromMembersOnlyPreservesData(t *testing.T) {
	db, _ := testDB(t)
	ctx := t.Context()
	files, err := migrations()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, files[0].body); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `CREATE TABLE schema_migrations (
		version integer PRIMARY KEY CHECK (version > 0),
		checksum text NOT NULL CHECK (char_length(checksum) = 64),
		applied_at timestamptz NOT NULL DEFAULT clock_timestamp())`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO schema_migrations(version, checksum) VALUES (1,$1)`, files[0].checksum); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := db.QueryRowContext(ctx, `INSERT INTO members(first_name,last_name,birth)
		VALUES ('Ria','Muster','2001-02-03') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO member_rights(member_id, role) VALUES ($1,1)`, id); err != nil {
		t.Fatal(err)
	}
	s := &Store{DB: db}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	members, err := s.Members(ctx)
	if err != nil || len(members) != 1 || members[0].ID != id || members[0].First != "Ria" || members[0].Birth.Format(time.DateOnly) != "2001-02-03" || members[0].Role != 1 {
		t.Fatalf("upgrade did not preserve the existing member and rights: %v, %v", members, err)
	}
}

func TestMigrateRollsBackOnFailure(t *testing.T) {
	db, _ := testDB(t)
	s := &Store{DB: db}
	ctx := t.Context()
	// Force migration 002 to fail after 001 has executed.
	if _, err := db.ExecContext(ctx, `CREATE TABLE credentials (id integer)`); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(ctx); err == nil {
		t.Fatal("migrate succeeded despite a conflicting table")
	}
	var clean bool
	if err := db.QueryRowContext(ctx, `SELECT to_regclass('members') IS NULL AND to_regclass('schema_migrations') IS NULL`).Scan(&clean); err != nil || !clean {
		t.Fatalf("failed migration left partial schema: clean=%t, %v", clean, err)
	}
	if _, err := db.ExecContext(ctx, `DROP TABLE credentials`); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateRefusesChangedAndNewerSchema(t *testing.T) {
	for _, tc := range []struct{ name, mutation string }{
		{"changed", `UPDATE schema_migrations SET checksum = repeat('0',64) WHERE version = 1`},
		{"newer", `INSERT INTO schema_migrations(version,checksum) VALUES(999,repeat('0',64))`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, _ := testDB(t)
			s := &Store{DB: db}
			ctx := t.Context()
			if err := s.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(ctx, tc.mutation); err != nil {
				t.Fatal(err)
			}
			if err := s.Migrate(ctx); err == nil {
				t.Fatal("migrate accepted an incompatible schema")
			}
		})
	}
}
