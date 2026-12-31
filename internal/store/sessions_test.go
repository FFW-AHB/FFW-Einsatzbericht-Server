package store

import (
	"database/sql"
	"errors"
	"testing"
)

func TestProtectedWritesRejectInvalidatedFullSession(t *testing.T) {
	for _, scenario := range []string{"logout", "expiry"} {
		t.Run(scenario, func(t *testing.T) {
			s, _, _ := fixture(t)
			ctx := t.Context()
			account, err := s.Account(ctx, "admin")
			if err != nil {
				t.Fatal(err)
			}
			key := digest("initiating full session")
			if err := s.NewSession(ctx, account, key, "full"); err != nil {
				t.Fatal(err)
			}
			request := WithFullSession(ctx, key, account)
			if scenario == "logout" {
				if err := s.Logout(ctx, key); err != nil {
					t.Fatal(err)
				}
			} else if _, err := s.DB.ExecContext(ctx, `UPDATE auth_sessions SET expires_at=clock_timestamp()-interval '1 second'`); err != nil {
				t.Fatal(err)
			}
			_, err = s.SaveMember(request, account.ID, 0, "Ina", "Muster", birthday, 0)
			wantError(t, err, ErrDenied)
			wantError(t, s.SetTOTP(request, account, "encrypted-test-seed", 100, nil), ErrDenied)
			var written int
			if err := s.DB.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE action IN ('member.create','auth.totp_set')`).Scan(&written); err != nil || written != 0 {
				t.Fatalf("invalidated request wrote %d audit records; error=%v", written, err)
			}
		})
	}
}

func accountFor(t *testing.T, s *Store, username string) Account {
	t.Helper()
	a, err := s.Account(t.Context(), username)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestSessionPersistsAcrossConnectionsAndRevokesOnRoleChange(t *testing.T) {
	s, dsn, admin := fixture(t)
	ctx := t.Context()
	id := addMember(t, s, admin, 2)
	invite := digest("session user invite")
	if err := s.Invite(ctx, admin, id, "session.user", invite, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Redeem(ctx, invite, "$encoded-web-test-hash"); err != nil {
		t.Fatal(err)
	}
	a := accountFor(t, s, "session.user")
	key := digest("persistent session")
	if err := s.NewSession(ctx, a, key, "full"); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	other := &Store{DB: db}
	if err := other.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if session, err := other.Session(ctx, key); err != nil || session.Account != a || session.Stage != "full" {
		t.Fatalf("session not persisted: %+v, %v", session, err)
	}
	if err := other.Logout(ctx, key); err != nil {
		t.Fatal(err)
	}
	_, err = s.Session(ctx, key)
	wantError(t, err, ErrNotFound)
	key = digest("changed role session")
	if err := s.NewSession(ctx, a, key, "full"); err != nil {
		t.Fatal(err)
	}
	if _, err := other.SaveMember(ctx, admin, id, "Érika", "Müller", birthday, 3); err != nil {
		t.Fatal(err)
	}
	_, err = s.Session(ctx, key)
	wantError(t, err, ErrNotFound)
	wantError(t, s.NewSession(ctx, a, digest("stale role assertion"), "full"), ErrNotFound)
	if fresh := accountFor(t, s, a.Username); fresh.Generation <= a.Generation || fresh.Role != 3 {
		t.Fatal("promotion did not replace account snapshot")
	}
}

func TestTOTPPromotionRejectsReplaysAndConsumesRecoveryOnce(t *testing.T) {
	s, _, _ := fixture(t)
	ctx := t.Context()
	unenrolled := accountFor(t, s, "admin")
	full := digest("password session")
	if err := s.NewSession(ctx, unenrolled, full, "full"); err != nil {
		t.Fatal(err)
	}
	recovery := digest("one recovery")
	if err := s.SetTOTP(ctx, unenrolled, "encrypted-test-seed", 100, []string{recovery}); err != nil {
		t.Fatal(err)
	}
	wantError(t, s.SetTOTP(ctx, unenrolled, "encrypted-stale-seed", 101, nil), ErrNotFound)
	_, err := s.Session(ctx, full)
	wantError(t, err, ErrNotFound)
	a := accountFor(t, s, "admin")
	wantError(t, s.NewSession(ctx, a, digest("bypass"), "full"), ErrDenied)
	challenge1, challenge2 := digest("challenge 1"), digest("challenge 2")
	for _, key := range []string{challenge1, challenge2} {
		if err := s.NewSession(ctx, a, key, "otp"); err != nil {
			t.Fatal(err)
		}
		if session, err := s.Session(ctx, key); err != nil || session.Stage != "otp" {
			t.Fatalf("challenge missing: %s %v", session.Stage, err)
		}
	}
	wantError(t, s.FinishOTP(ctx, challenge1, digest("enrollment step replay"), 100, ""), ErrConflict)
	out := make(chan error, 2)
	go func() { out <- s.FinishOTP(ctx, challenge1, digest("step attempt 1"), 101, "") }()
	go func() { out <- s.FinishOTP(ctx, challenge2, digest("step attempt 2"), 101, "") }()
	first, second := <-out, <-out
	if first == nil {
		first, second = second, first
	}
	wantError(t, first, ErrConflict)
	if second != nil {
		t.Fatal(second)
	}
	var pending, promoted int
	for _, key := range []string{challenge1, challenge2} {
		if _, err := s.Session(ctx, key); err == nil {
			pending++
		} else if !errors.Is(err, ErrNotFound) {
			t.Fatal(err)
		}
	}
	for _, key := range []string{digest("step attempt 1"), digest("step attempt 2")} {
		if got, err := s.Session(ctx, key); err == nil && got.Stage == "full" {
			promoted++
		}
	}
	if pending != 1 || promoted != 1 {
		t.Fatalf("got %d pending and %d full sessions", pending, promoted)
	}
	for _, label := range []string{"recovery 1", "recovery 2"} {
		if err := s.NewSession(ctx, a, digest(label), "otp"); err != nil {
			t.Fatal(err)
		}
	}
	// The colliding destination must not consume the recovery code or challenge.
	wantError(t, s.FinishOTP(ctx, digest("recovery 1"), digest("recovery 2"), -1, recovery), ErrConflict)
	if err := s.FinishOTP(ctx, digest("recovery 1"), digest("recovered"), -1, recovery); err != nil {
		t.Fatal(err)
	}
	wantError(t, s.FinishOTP(ctx, digest("recovery 2"), digest("reused recovery"), -1, recovery), ErrConflict)
	if _, err := s.DB.ExecContext(ctx, `UPDATE auth_sessions SET expires_at=clock_timestamp()-interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	_, err = s.Session(ctx, digest("recovered"))
	wantError(t, err, ErrNotFound)
	wantError(t, s.FinishOTP(ctx, digest("recovery 2"), digest("late OTP"), 102, ""), ErrNotFound)
	wantError(t, s.SetTOTP(ctx, a, "", 101, nil), ErrConflict)
	if err := s.SetTOTP(ctx, a, "", 102, nil); err != nil {
		t.Fatal(err)
	}
	if fresh := accountFor(t, s, a.Username); fresh.Secret != "" || fresh.Generation <= a.Generation {
		t.Fatal("TOTP disable did not clear the secret and increment generation")
	}
}

func TestPasswordResetPreservesTOTPUnlessExplicitlyReset(t *testing.T) {
	s, _, admin := fixture(t)
	ctx := t.Context()
	id := addMember(t, s, admin, 2)
	key := digest("web user invitation")
	if err := s.Invite(ctx, admin, id, "reset.user", key, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Redeem(ctx, key, "$encoded-test-hash"); err != nil {
		t.Fatal(err)
	}
	a := accountFor(t, s, "reset.user")
	recovery := digest("reset user recovery code")
	if err := s.SetTOTP(ctx, a, "encrypted-test-seed", 100, []string{recovery, digest("spare recovery")}); err != nil {
		t.Fatal(err)
	}
	a = accountFor(t, s, "reset.user")
	challenge := digest("reset user's challenge")
	if err := s.NewSession(ctx, a, challenge, "otp"); err != nil {
		t.Fatal(err)
	}
	key = digest("password only reset")
	if err := s.Invite(ctx, admin, id, "reset.user", key, false); err != nil {
		t.Fatal(err)
	}
	_, err := s.Session(ctx, challenge)
	wantError(t, err, ErrNotFound)
	if err := s.Redeem(ctx, key, "$new-encoded-test-hash"); err != nil {
		t.Fatal(err)
	}
	a = accountFor(t, s, "reset.user")
	if a.Secret != "encrypted-test-seed" {
		t.Fatal("ordinary password reset cleared TOTP")
	}
	challenge = digest("challenge after password reset")
	if err := s.NewSession(ctx, a, challenge, "otp"); err != nil {
		t.Fatal(err)
	}
	wantError(t, s.FinishOTP(ctx, challenge, digest("attempt with old TOTP step"), 100, ""), ErrConflict)
	if err := s.FinishOTP(ctx, challenge, digest("preserved recovery session"), -1, recovery); err != nil {
		t.Fatal(err)
	}
	key = digest("explicit TOTP reset")
	if err := s.Invite(ctx, admin, id, "reset.user", key, true); err != nil {
		t.Fatal(err)
	}
	if err := s.Redeem(ctx, key, "$another-encoded-test-hash"); err != nil {
		t.Fatal(err)
	}
	a = accountFor(t, s, "reset.user")
	if a.Secret != "" {
		t.Fatal("explicit reset preserved TOTP")
	}
	var count int
	if err := s.DB.QueryRowContext(ctx, `SELECT count(*) FROM auth_recovery WHERE member_id=$1`, id).Scan(&count); err != nil || count != 0 {
		t.Fatalf("explicit reset left %d recovery digests: %v", count, err)
	}
}
