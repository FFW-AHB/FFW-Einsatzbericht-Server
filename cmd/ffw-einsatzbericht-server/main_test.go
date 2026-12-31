package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestPostgresCLI(t *testing.T) {
	dsn := os.Getenv("FFW_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("FFW_TEST_DATABASE_URL not set")
	}
	base, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid test PostgreSQL configuration")
	}
	db := stdlib.OpenDB(*base)
	t.Cleanup(func() { _ = db.Close() })
	rnd := make([]byte, 8)
	if _, err = rand.Read(rnd); err != nil {
		t.Fatal(err)
	}
	schema := "ffw_cli_" + hex.EncodeToString(rnd)
	if _, err = db.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Error(err)
		}
	})
	// Only touch an isolated schema and keep production execution on its real CLI path.
	// pgx's test configuration may be a URL or keyword connection string.
	cliDSN := dsn + " search_path=" + schema
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		sep := "?"
		if strings.Contains(dsn, "?") {
			sep = "&"
		}
		cliDSN = dsn + sep + "search_path=" + schema
	}
	env := map[string]string{"FFW_DATABASE_URL": cliDSN, "FFW_ORIGIN": "https://berichte.example.org"}
	invoke := func(args ...string) (string, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var stdout strings.Builder
		err := run(ctx, args, &stdout, io.Discard, func(k string) string { return env[k] })
		return stdout.String(), err
	}
	if _, err = invoke("migrate"); err != nil {
		t.Fatal(err)
	}
	out, err := invoke("bootstrap", "-first", "Jana", "-last", "Muster", "-birth", "1997-03-22", "-username", "jana")
	if err != nil || !strings.Contains(out, "https://berichte.example.org/") {
		t.Fatalf("bootstrap did not return a setup link, error=%v", err)
	}
	if _, err = invoke("migrate"); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = db.QueryRow("SELECT count(*) FROM " + schema + ".members").Scan(&count); err != nil || count != 1 {
		t.Fatalf("migrate affected stored member: count=%d, error=%v", count, err)
	}
}
