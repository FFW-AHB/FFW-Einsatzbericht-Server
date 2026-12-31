package store

import (
	"strings"
	"testing"
)

func TestVehiclesKeepIDsAndUniqueNames(t *testing.T) {
	s, _, admin := fixture(t)
	ctx := t.Context()
	id, err := s.SaveVehicle(ctx, admin, 0, "  Löschfahrzeug  ")
	if err != nil || id <= 0 {
		t.Fatalf("create vehicle: %d, %v", id, err)
	}
	_, err = s.SaveVehicle(ctx, admin, 0, "LÖSCHFAHRZEUG")
	wantError(t, err, ErrConflict)
	vehicles, err := s.Vehicles(ctx)
	if err != nil || len(vehicles) != 1 || vehicles[0] != (Vehicle{id, "Löschfahrzeug"}) {
		t.Fatalf("vehicles: %+v, %v", vehicles, err)
	}
	if updated, err := s.SaveVehicle(ctx, admin, id, "LF 16"); err != nil || updated != id {
		t.Fatalf("update vehicle: %d, %v", updated, err)
	}
	vehicles, err = s.Vehicles(ctx)
	if err != nil || len(vehicles) != 1 || vehicles[0] != (Vehicle{id, "LF 16"}) {
		t.Fatalf("renamed vehicles: %+v, %v", vehicles, err)
	}
	if err := s.DeleteVehicle(ctx, admin, id); err != nil {
		t.Fatal(err)
	}
	wantError(t, s.DeleteVehicle(ctx, admin, id), ErrNotFound)
	_, err = s.SaveVehicle(ctx, admin, id, "LF 16")
	wantError(t, err, ErrNotFound)
	if newID, err := s.SaveVehicle(ctx, admin, 0, "LF 16"); err != nil || newID <= id {
		t.Fatalf("recreate: %d, %v", newID, err)
	}
}

func TestVehicleWritesRequireAdminAndValidNames(t *testing.T) {
	s, _, admin := fixture(t)
	ctx := t.Context()
	member := addMember(t, s, admin, 1)
	_, err := s.SaveVehicle(ctx, member, 0, "MZF")
	wantError(t, err, ErrDenied)
	id, err := s.SaveVehicle(ctx, admin, 0, strings.Repeat("ä", 100))
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, s.DeleteVehicle(ctx, member, id), ErrDenied)
	for _, invalid := range []string{" \t", "Fz\x00", "Fz\n2", "\xff", strings.Repeat("ä", 101)} {
		_, err := s.SaveVehicle(ctx, admin, id, invalid)
		wantError(t, err, ErrInvalid)
	}
	var actorID, resourceID int64
	if err := s.DB.QueryRowContext(ctx, `SELECT actor_id,resource_id FROM audit_log
		WHERE action='vehicle.create' AND member_id IS NULL`).Scan(&actorID, &resourceID); err != nil || actorID != admin || resourceID != id {
		t.Fatalf("create audit: %d %d %v", actorID, resourceID, err)
	}
	var actions int
	if err := s.DB.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE action LIKE 'vehicle.%'`).Scan(&actions); err != nil || actions != 1 {
		t.Fatalf("vehicle audits (including rejected changes): %d %v", actions, err)
	}
}
