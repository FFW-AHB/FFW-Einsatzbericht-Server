package store

import (
	"database/sql"
	"testing"
)

func TestMigrateResourcesPreservesAuthentication(t *testing.T) {
	db, dsn := testDB(t)
	ctx := t.Context()
	files, err := migrations()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE schema_migrations (
		version integer PRIMARY KEY CHECK (version > 0),
		checksum text NOT NULL CHECK (char_length(checksum) = 64),
		applied_at timestamptz NOT NULL DEFAULT clock_timestamp())`); err != nil {
		t.Fatal(err)
	}
	for _, m := range files[:3] {
		if _, err := db.ExecContext(ctx, m.body); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO schema_migrations(version,checksum) VALUES($1,$2)`, m.version, m.checksum); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO vehicles(name,name_key) VALUES('MTW','MTW'),('ELW','ELW'),('HLF','HLF')`); err != nil {
		t.Fatal(err)
	}
	s := &Store{DB: db}
	invite, recovery, oldSession := digest("legacy invite"), digest("legacy recovery"), digest("legacy session")
	admin, err := s.Bootstrap(ctx, "Initial", "Admin", birthday, "admin", invite)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Redeem(ctx, invite, "$admin-password-hash"); err != nil {
		t.Fatal(err)
	}
	a, err := s.Account(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetTOTP(ctx, a, "encrypted-test-seed", 100, []string{recovery}); err != nil {
		t.Fatal(err)
	}
	before, err := s.Account(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.NewSession(ctx, before, oldSession, stageOTP); err != nil {
		t.Fatal(err)
	}
	pool, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	upgraded := &Store{DB: pool}
	if err := upgraded.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	var version int
	if err := pool.QueryRowContext(ctx, `SELECT max(version) FROM schema_migrations`).Scan(&version); err != nil || version != len(files) {
		t.Fatalf("schema version: %d, %v", version, err)
	}
	vehicles, err := upgraded.Vehicles(ctx)
	if err != nil || len(vehicles) != 3 || vehicles[0] != (Vehicle{1, "MTW"}) || vehicles[1] != (Vehicle{2, "ELW"}) || vehicles[2] != (Vehicle{3, "HLF"}) {
		t.Fatalf("migration changed vehicle IDs or the existing order: %v, %v", vehicles, err)
	}
	after, err := upgraded.Account(ctx, "admin")
	if err != nil || before != after || after.ID != admin || after.Role != 3 {
		t.Fatalf("upgrade changed account: before=%+v after=%+v error=%v", before, after, err)
	}
	pending, err := upgraded.Session(ctx, oldSession)
	if err != nil || pending.Stage != stageOTP || pending.Account != before {
		t.Fatalf("existing OTP challenge: %+v, %v", pending, err)
	}
	fullSession := digest("post-upgrade session")
	wantError(t, upgraded.FinishOTP(ctx, oldSession, fullSession, 100, ""), ErrConflict)
	if err := upgraded.FinishOTP(ctx, oldSession, fullSession, 101, ""); err != nil {
		t.Fatal(err)
	}
	full, err := upgraded.Session(ctx, fullSession)
	if err != nil || full.Stage != stageFull || full.Account.ID != admin {
		t.Fatalf("post-upgrade full session: %+v, %v", full, err)
	}
	var legacyAudits int
	if err := pool.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE member_id=$1`, admin).Scan(&legacyAudits); err != nil || legacyAudits == 0 {
		t.Fatalf("missing member audits: %d, %v", legacyAudits, err)
	}
}
