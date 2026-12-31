package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/FFW-AHB/FFW-Einsatzbericht-Server/internal/store"
	"github.com/FFW-AHB/FFW-Einsatzbericht-Server/internal/web"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

const usage = `Usage: ffw-einsatzbericht-server <command>
  serve       Migrate the database and start the web server
  migrate     Apply pending database migrations without serving HTTP
  bootstrap   Create the first or emergency admin and print an invitation
  reinvite    Issue a new invitation for an existing web account
  keygen      Generate a persistent TOTP encryption key (stdout)
`

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr, os.Getenv); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out, diagnostic io.Writer, getenv func(string) string) error {
	if len(args) == 0 {
		args = []string{"serve"}
	}
	command := args[0]
	if command == "help" || command == "-h" || command == "--help" {
		_, err := io.WriteString(out, usage)
		return err
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(diagnostic)
	var first, last, birth, username string
	var id int64
	var reset bool
	switch command {
	case "serve", "migrate", "keygen":
	case "bootstrap":
		flags.StringVar(&first, "first", "", "first name")
		flags.StringVar(&last, "last", "", "last name")
		flags.StringVar(&birth, "birth", "", "birth date (YYYY-MM-DD)")
		flags.StringVar(&username, "username", "", "web login name")
	case "reinvite":
		flags.Int64Var(&id, "id", 0, "member ID")
		flags.StringVar(&username, "username", "", "web login name")
		flags.BoolVar(&reset, "reset-totp", false, "also remove the former second factor and recovery codes")
	default:
		return fmt.Errorf("unknown command %q; run with --help", command)
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments to %s", command)
	}
	if command == "keygen" {
		return keygen(out)
	}

	var public string
	var err error
	if command != "migrate" {
		public, err = origin(getenv("FFW_ORIGIN"))
		if err != nil {
			return err
		}
	}
	var birthDate time.Time
	if command == "bootstrap" {
		birthDate, err = time.Parse(time.DateOnly, birth)
		if err != nil || first == "" || last == "" || username == "" {
			return errors.New("bootstrap requires -first, -last, -birth YYYY-MM-DD and -username")
		}
	}
	if command == "reinvite" && (id < 1 || username == "") {
		return errors.New("reinvite requires -id and -username")
	}
	var key []byte
	addr := getenv("FFW_LISTEN")
	if command == "serve" {
		if addr == "" {
			addr = "127.0.0.1:8080"
		}
		if err = listen(addr); err != nil {
			return err
		}
		if key, err = readKey(getenv("FFW_TOTP_KEY_FILE")); err != nil {
			return err
		}
	}
	dsn := getenv("FFW_DATABASE_URL")
	if dsn == "" {
		return errors.New("FFW_DATABASE_URL is required")
	}
	pg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return errors.New("invalid FFW_DATABASE_URL")
	}
	db := stdlib.OpenDB(*pg)
	defer db.Close()
	db.SetMaxOpenConns(12)
	db.SetMaxIdleConns(4)
	db.SetConnMaxIdleTime(5 * time.Minute)
	return operate(ctx, command, &store.Store{DB: db}, public, addr, key, first, last, birthDate, username, id, reset, out, diagnostic)
}

func operate(ctx context.Context, command string, s *store.Store, public, addr string, key []byte, first, last string, birthDate time.Time, username string, id int64, reset bool, out, diagnostic io.Writer) error {
	startup, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if err := s.DB.PingContext(startup); err != nil {
		return errors.New("PostgreSQL connection failed; check FFW_DATABASE_URL, connectivity and PostgreSQL logs")
	}
	if err := s.Migrate(startup); err != nil {
		return fmt.Errorf("database migration failed: %w", err)
	}
	switch command {
	case "migrate":
		_, err := fmt.Fprintln(out, "Database schema is current.")
		return err
	case "bootstrap", "reinvite":
		raw, digest, err := web.Token()
		if err != nil {
			return err
		}
		if command == "bootstrap" {
			id, err = s.Bootstrap(startup, first, last, birthDate, username, digest)
		} else {
			err = s.Invite(startup, 0, id, username, digest, reset)
		}
		if err != nil {
			return fmt.Errorf("issue invitation: %w", err)
		}
		// The opaque link is deliberately printed only to the operator's output.
		_, err = fmt.Fprintf(out, "Member ID: %d\nInvitation (share privately):\n%s\n", id, web.InviteURL(public, raw))
		return err
	default:
		handler, err := web.New(s, public, key)
		if err != nil {
			return err
		}
		return serve(ctx, addr, handler, diagnostic)
	}
}

func serve(ctx context.Context, addr string, handler http.Handler, diagnostic io.Writer) error {
	srv := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	defer ln.Close()
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	fmt.Fprintf(diagnostic, "Serving on %s\n", ln.Addr())
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdown); err != nil {
			_ = srv.Close()
			return err
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}
