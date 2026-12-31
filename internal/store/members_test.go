package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
	"testing"
	"time"
)

var birthday = time.Date(1990, 7, 12, 0, 0, 0, 0, time.UTC)

func digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func wantError(t *testing.T, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("got error %v, want %v", got, want)
	}
}

func fixture(t *testing.T) (*Store, string, int64) {
	t.Helper()
	db, dsn := testDB(t)
	s := &Store{DB: db}
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	key := digest("initial admin invitation")
	admin, err := s.Bootstrap(t.Context(), "Initial", "Admin", birthday, " Admin ", key)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Redeem(t.Context(), key, "$encoded-admin-test-hash"); err != nil {
		t.Fatal(err)
	}
	return s, dsn, admin
}

func addMember(t *testing.T, s *Store, actor int64, role int) int64 {
	t.Helper()
	id, err := s.SaveMember(t.Context(), actor, 0, "Érika", "Müller", birthday, role)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestMemberRightsAndLastReadyAdmin(t *testing.T) {
	s, _, admin := fixture(t)
	ctx := t.Context()
	member := addMember(t, s, admin, 0)
	var rights int
	if err := s.DB.QueryRowContext(ctx, `SELECT count(*) FROM member_rights WHERE member_id=$1`, member).Scan(&rights); err != nil || rights != 0 {
		t.Fatalf("role 0 created a right: %d, %v", rights, err)
	}
	members, err := s.Members(ctx)
	if err != nil || len(members) != 2 || members[0].ID != admin || members[0].Username != "admin" || !members[0].Ready || members[1].ID != member || !members[1].Birth.Equal(birthday) {
		t.Fatalf("unexpected members: %+v, %v", members, err)
	}
	_, err = s.SaveMember(ctx, member, admin, "X", "Y", birthday, 0)
	wantError(t, err, ErrDenied)
	_, err = s.SaveMember(ctx, admin, admin, "X", "Y", birthday, 2)
	wantError(t, err, ErrLastAdmin)
	wantError(t, s.DeleteMember(ctx, admin, admin), ErrLastAdmin)
	wantError(t, s.Invite(ctx, admin, admin, "admin", digest("blocked reset"), false), ErrLastAdmin)
	_, err = s.Bootstrap(ctx, "Second", "Admin", birthday, "second", digest("blocked bootstrap"))
	wantError(t, err, ErrConflict)
	_, err = s.SaveMember(ctx, admin, member, "\n", "Y", birthday, 4)
	wantError(t, err, ErrInvalid)
	if err := s.DeleteMember(ctx, admin, member); err != nil {
		t.Fatal(err)
	}
	var actorID, subjectID int64
	if err := s.DB.QueryRowContext(ctx, `SELECT actor_id,member_id FROM audit_log WHERE action='member.delete'`).Scan(&actorID, &subjectID); err != nil || actorID != admin || subjectID != member {
		t.Fatalf("missing deletion audit: %d %d %v", actorID, subjectID, err)
	}
}

func TestConcurrentAdminDemotionsPreserveReadyAdmin(t *testing.T) {
	s, _, first := fixture(t)
	ctx := t.Context()
	second := addMember(t, s, first, 3)
	key := digest("second admin invitation")
	if err := s.Invite(ctx, first, second, "admin2", key, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Redeem(ctx, key, "$encoded-second-test-hash"); err != nil {
		t.Fatal(err)
	}
	out := make(chan error, 2)
	var wg sync.WaitGroup
	for _, id := range []int64{first, second} {
		wg.Go(func() {
			_, err := s.SaveMember(ctx, id, id, "Demoted", "Admin", birthday, 2)
			out <- err
		})
	}
	wg.Wait()
	close(out)
	var successes, lastAdmin int
	for err := range out {
		if err == nil {
			successes++
		} else if errors.Is(err, ErrLastAdmin) {
			lastAdmin++
		} else {
			t.Fatal(err)
		}
	}
	if successes != 1 || lastAdmin != 1 {
		t.Fatalf("got %d successful demotions, %d rejected", successes, lastAdmin)
	}
}

func TestInvitationsAreAtomicExpiringAndSingleUse(t *testing.T) {
	s, _, admin := fixture(t)
	ctx := t.Context()
	member := addMember(t, s, admin, 2)
	old, current := digest("old invitation"), digest("current invitation")
	if err := s.Invite(ctx, admin, member, " User-1 ", old, false); err != nil {
		t.Fatal(err)
	}
	wantError(t, s.Invite(ctx, admin, member, "ADMIN", current, false), ErrConflict)
	// The conflict must not disable the pending invite or change its username.
	if err := s.Redeem(ctx, old, "$encoded-test-hash"); err != nil {
		t.Fatal(err)
	}
	before, err := s.Account(ctx, "USER-1")
	if err != nil || before.Username != "user-1" || before.ID != member {
		t.Fatalf("account = %+v, %v", before, err)
	}
	wantError(t, s.Redeem(ctx, old, "replacement"), ErrNotFound)
	if err := s.Invite(ctx, admin, member, "user-1", current, false); err != nil {
		t.Fatal(err)
	}
	_, err = s.Account(ctx, "user-1")
	wantError(t, err, ErrNotFound)
	if _, err := s.DB.ExecContext(ctx, `UPDATE auth_invites SET expires_at = clock_timestamp() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	wantError(t, s.Redeem(ctx, current, "replacement"), ErrNotFound)
	pending := digest("pending invitation")
	if err := s.Invite(ctx, admin, member, "user-1", pending, false); err != nil {
		t.Fatal(err)
	}
	other := addMember(t, s, admin, 2)
	wantError(t, s.Invite(ctx, admin, other, "user-2", pending, false), ErrConflict)
	fresh := digest("fresh invitation")
	if err := s.Invite(ctx, admin, member, "user-1", fresh, false); err != nil {
		t.Fatal(err)
	}
	wantError(t, s.Redeem(ctx, pending, "$encoded-obsolete-test-hash"), ErrNotFound)
	out := make(chan error, 2)
	for range 2 {
		go func() { out <- s.Redeem(ctx, fresh, "$encoded-new-test-hash") }()
	}
	a, b := <-out, <-out
	if a == nil {
		a, b = b, a
	}
	wantError(t, a, ErrNotFound)
	if b != nil {
		t.Fatal(b)
	}
	after, err := s.Account(ctx, "user-1")
	if err != nil || after.Password != "$encoded-new-test-hash" || after.Generation <= before.Generation {
		t.Fatalf("replacement account not ready or newer: %+v, %v", after, err)
	}
	if _, err := s.SaveMember(ctx, admin, member, "Érika", "Müller", birthday, 1); err != nil {
		t.Fatal(err)
	}
	_, err = s.Account(ctx, "user-1")
	wantError(t, err, ErrNotFound)
	wantError(t, s.Invite(ctx, admin, member, "user-1", digest("app invite"), false), ErrDenied)
	if _, err := s.SaveMember(ctx, admin, member, "Érika", "Müller", birthday, 2); err != nil {
		t.Fatal(err)
	}
	if err := s.Invite(ctx, admin, member, "user-1", digest("valid regrant"), false); err != nil {
		t.Fatal(err)
	}
}

func TestBootstrapRollbackAndCLIRecovery(t *testing.T) {
	s, _, admin := fixture(t)
	ctx := context.Background()
	if err := s.Invite(ctx, 0, admin, "admin", digest("CLI recovery"), true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Bootstrap(ctx, "Duplicate", "Name", birthday, "admin", digest("new admin invite")); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate bootstrap: %v", err)
	}
	before, err := s.Members(ctx)
	if err != nil || len(before) != 1 || before[0].Ready {
		t.Fatalf("failed bootstrap did not roll back: %+v, %v", before, err)
	}
	key := digest("emergency")
	id, err := s.Bootstrap(ctx, "Emergency", "Admin", birthday, "emergency", key)
	if err != nil || id == admin {
		t.Fatalf("emergency bootstrap: %d, %v", id, err)
	}
	if err := s.Redeem(ctx, key, "$encoded-test-hash"); err != nil {
		t.Fatal(err)
	}
}
