package store

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

func bundleFixture(data string, templates ...BundleTemplate) Bundle {
	return Bundle{Filename: "Vorlagen.ffwt", Templates: templates, Data: []byte(data)}
}

func bundleTemplateFixture(key string) BundleTemplate {
	return BundleTemplate{"org.example." + key, "1.0.0", "Vorlage " + key, "sha256:" + digest(key)}
}

func TestBundleLifecycleAndConcurrentExactDeduplication(t *testing.T) {
	s, _, admin := fixture(t)
	ctx := t.Context()
	b := bundleFixture("verified archive bytes", bundleTemplateFixture("b"), bundleTemplateFixture("a"))
	b.Active = true // Uploads are always inactive, even with an explicit Active value.
	type result struct {
		id  int64
		err error
	}
	out := make(chan result, 2)
	for range 2 {
		go func() {
			id, err := s.SaveBundle(ctx, admin, b)
			out <- result{id, err}
		}()
	}
	first, second := <-out, <-out
	if first.err != nil || second.err != nil || first.id <= 0 || first.id != second.id {
		t.Fatalf("concurrent import: %+v, %+v", first, second)
	}
	id := first.id
	list, err := s.Bundles(ctx)
	if err != nil || len(list) != 1 || list[0].ID != id || list[0].Active || list[0].Filename != b.Filename || list[0].Data != nil || !slices.Equal(list[0].Templates, b.Templates) {
		t.Fatalf("list projection: %+v, %v", list, err)
	}
	download, err := s.Bundle(ctx, id)
	if err != nil || download.ID != id || download.Filename != b.Filename || !bytes.Equal(download.Data, b.Data) || !slices.Equal(download.Templates, b.Templates) {
		t.Fatalf("download: %+v, %v", download, err)
	}
	if err := s.SetBundleActive(ctx, admin, id, true); err != nil {
		t.Fatal(err)
	}
	b.Filename = "anderer-name.ffwt"
	if existing, err := s.SaveBundle(ctx, admin, b); err != nil || existing != id {
		t.Fatalf("re-upload of identical bytes: %d, %v", existing, err)
	}
	list, err = s.Bundles(ctx)
	if err != nil || len(list) != 1 || !list[0].Active || list[0].Filename != download.Filename {
		t.Fatalf("re-upload changed state: %+v, %v", list, err)
	}
	if err := s.SetBundleActive(ctx, admin, id, false); err != nil {
		t.Fatal(err)
	}
	inactive, err := s.Bundle(ctx, id)
	if err != nil || inactive.Active {
		t.Fatalf("deactivate: %+v, %v", inactive, err)
	}
	if err := s.DeleteBundle(ctx, admin, id); err != nil {
		t.Fatal(err)
	}
	_, err = s.Bundle(ctx, id)
	wantError(t, err, ErrNotFound)
	wantError(t, s.SetBundleActive(ctx, admin, id, true), ErrNotFound)
	wantError(t, s.DeleteBundle(ctx, admin, id), ErrNotFound)
	var audits int
	if err := s.DB.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE action IN ('bundle.create','bundle.activate','bundle.deactivate','bundle.delete') AND actor_id=$1 AND resource_id=$2 AND member_id IS NULL`, admin, id).Scan(&audits); err != nil || audits != 4 {
		t.Fatalf("bundle audits: %d, %v", audits, err)
	}
}

func TestBundleOverlapWithIdenticalTemplateAndLongIdentity(t *testing.T) {
	s, _, admin := fixture(t)
	ctx := t.Context()
	shared := bundleTemplateFixture("shared")
	first := bundleFixture("first archive", shared)
	id, err := s.SaveBundle(ctx, admin, first)
	if err != nil {
		t.Fatal(err)
	}
	second := bundleFixture("follow-up archive", shared, bundleTemplateFixture("new"))
	other, err := s.SaveBundle(ctx, admin, second)
	if err != nil || id == other {
		t.Fatalf("follow-up archive: id=%d, error=%v", other, err)
	}
	for ref, fixture := range map[int64]Bundle{id: first, other: second} {
		loaded, err := s.Bundle(ctx, ref)
		if err != nil || !bytes.Equal(loaded.Data, fixture.Data) || !slices.Equal(loaded.Templates, fixture.Templates) {
			t.Fatalf("bundle %d did not round-trip: %v", ref, err)
		}
	}
	if err = s.DeleteBundle(ctx, admin, id); err != nil {
		t.Fatal(err)
	}
	if keep, err := s.Bundle(ctx, other); err != nil || !bytes.Equal(keep.Data, second.Data) {
		t.Fatal("deleting the original bundle removed the follow-up")
	}
	changed := shared
	changed.Digest = "sha256:" + digest("different content")
	_, err = s.SaveBundle(ctx, admin, bundleFixture("conflicting archive", changed))
	wantError(t, err, ErrConflict)
	long := bundleTemplateFixture("long")
	long.ID += strings.Repeat("a", 4000)
	long.Version += "+" + strings.Repeat("b", 4000)
	id, err = s.SaveBundle(ctx, admin, bundleFixture("long identity archive", long))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.Bundle(ctx, id); err != nil || !slices.Equal(got.Templates, []BundleTemplate{long}) {
		t.Fatal("long template identity did not round-trip")
	}
}

func TestBundleConflictsRollbackAndDeletedTemplateIdentityRemainsPinned(t *testing.T) {
	s, _, admin := fixture(t)
	ctx := t.Context()
	originalTemplate := bundleTemplateFixture("old")
	original := bundleFixture("first archive", originalTemplate)
	id, err := s.SaveBundle(ctx, admin, original)
	if err != nil {
		t.Fatal(err)
	}
	changed := originalTemplate
	changed.Digest = "sha256:" + digest("new content under old version")
	newTemplate := bundleTemplateFixture("new")
	conflict := bundleFixture("mixed archive", newTemplate, changed)
	_, err = s.SaveBundle(ctx, admin, conflict)
	wantError(t, err, ErrConflict)
	if err := s.DeleteBundle(ctx, admin, id); err != nil {
		t.Fatal(err)
	}
	_, err = s.SaveBundle(ctx, admin, conflict)
	wantError(t, err, ErrConflict)
	list, err := s.Bundles(ctx)
	if err != nil || len(list) != 0 {
		t.Fatalf("failed upload left a bundle: %+v, %v", list, err)
	}
	// Rollback must include pins for previously unseen versions in a rejected archive.
	newTemplate.Digest = "sha256:" + digest("changed after rollback")
	if _, err := s.SaveBundle(ctx, admin, bundleFixture("other archive", newTemplate)); err != nil {
		t.Fatal(err)
	}
	if newID, err := s.SaveBundle(ctx, admin, original); err != nil || newID <= id {
		t.Fatalf("exact reimport: %d, %v", newID, err)
	}
}

func TestBundleWritesRequireAdminAndValidMetadata(t *testing.T) {
	s, _, admin := fixture(t)
	ctx := t.Context()
	member := addMember(t, s, admin, 1)
	valid := bundleFixture("archive", bundleTemplateFixture("one"))
	_, err := s.SaveBundle(ctx, member, valid)
	wantError(t, err, ErrDenied)
	id, err := s.SaveBundle(ctx, admin, valid)
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, s.SetBundleActive(ctx, member, id, true), ErrDenied)
	wantError(t, s.DeleteBundle(ctx, member, id), ErrDenied)
	for name, mutate := range map[string]func(*Bundle){
		"missing data":       func(b *Bundle) { b.Data = nil },
		"oversized":          func(b *Bundle) { b.Data = make([]byte, 10<<20+1) },
		"bad extension":      func(b *Bundle) { b.Filename = "vorlage.zip" },
		"path":               func(b *Bundle) { b.Filename = `../vorlage.ffwt` },
		"filename too long":  func(b *Bundle) { b.Filename = strings.Repeat("a", 240) + ".ffwt" },
		"filename control":   func(b *Bundle) { b.Filename = "vor\nlagen.ffwt" },
		"no templates":       func(b *Bundle) { b.Templates = nil },
		"too many templates": func(b *Bundle) { b.Templates = make([]BundleTemplate, 65) },
		"duplicate template": func(b *Bundle) { b.Templates = append(b.Templates, b.Templates[0]) },
		"invalid ID":         func(b *Bundle) { b.Templates[0].ID = "org/example/bad" },
		"invalid version":    func(b *Bundle) { b.Templates[0].Version = "01.0.0" },
		"invalid digest":     func(b *Bundle) { b.Templates[0].Digest = digest("missing prefix") },
		"empty name":         func(b *Bundle) { b.Templates[0].Name = " " },
	} {
		t.Run(name, func(t *testing.T) {
			x := bundleFixture("other verified bytes", bundleTemplateFixture("new"))
			mutate(&x)
			_, err := s.SaveBundle(t.Context(), admin, x)
			wantError(t, err, ErrInvalid)
		})
	}
	list, err := s.Bundles(ctx)
	if err != nil || len(list) != 1 || list[0].ID != id || list[0].Active {
		t.Fatalf("rejected writes changed state: %+v, %v", list, err)
	}
}
