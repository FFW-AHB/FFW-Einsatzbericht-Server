package ffwt

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
)

func example(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/neutral-templates.ffwt")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestValidatePinnedAppExample(t *testing.T) {
	data := example(t)
	if hash := fmt.Sprintf("%x", sha256.Sum256(data)); hash != "af4a435eaa000acccdd9749ee1a4d6c15f818be2061fdbaa06a9f6b9c1e7ddc0" {
		t.Fatalf("fixture SHA-256: %s", hash)
	}
	want := []Template{
		{ID: "org.example.neutral-a", Version: "1.0.0", Name: "Neutraler Prüfbericht", Digest: "sha256:122fa74944eccbf3897ade8934bc5861bf3c9583810f176fe06eb7d755240206"},
		{ID: "org.example.neutral-b", Version: "1.1.0", Name: "Neutrale Checkliste", Digest: "sha256:5c90d4f5ecd78df2ef6f591f7a617fdad478ee58657d9a8578d22e5982231cce"},
	}
	got, err := Validate(data)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Validate = %#v, %v; want %#v", got, err, want)
	}
}

func TestValidateRejectsInvalidFormat(t *testing.T) {
	if MaxSize != 10<<20 {
		t.Fatalf("MaxSize = %d", MaxSize)
	}
	data := example(t)
	for _, tc := range []struct {
		name string
		data []byte
		want string
	}{
		{"empty", nil, "Template-Archiv ist leer oder zu groß"},
		{"not ZIP", []byte("Kein Vorlagenarchiv"), "Template-Archiv ungültig"},
		{"limit inclusive", make([]byte, MaxSize), "Template-Archiv ungültig"},
		{"compressed size limit", make([]byte, MaxSize+1), "Template-Archiv ist leer oder zu groß"},
		{"missing manifest", rewriteExample(t, data, func(name string, body []byte) []byte {
			if name == "manifest.json" {
				return nil
			}
			return body
		}), "manifest.json fehlt"},
		{"changed content", rewriteExample(t, data, func(name string, body []byte) []byte {
			if name == "templates/neutral-b/form.html" {
				return append(body, '\n')
			}
			return body
		}), "Digest stimmt nicht"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Validate(tc.data)
			if got != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate = %#v, %v; want nil, %q", got, err, tc.want)
			}
		})
	}
}

func TestValidateProtectsBundledCoreIdentities(t *testing.T) {
	data := example(t)
	for _, id := range []string{"de.ffw.core.einsatz", "de.ffw.core.sicherheitswache", "de.ffw.core.uebung"} {
		for _, version := range []string{"1.0.0", "1.1.0"} {
			t.Run(id+"@"+version, func(t *testing.T) {
				// Only repoint the manifest identity; all declarative content remains unchanged.
				got, err := Validate(withFirstIdentity(t, data, id, version))
				if got != nil || err == nil || !strings.Contains(err.Error(), "ist mit anderem Digest installiert") {
					t.Fatalf("Validate = %#v, %v; want core conflict", got, err)
				}
			})
		}
	}
	// The app checks concrete installed ID/version pairs, not a prefix or the ID alone.
	got, err := Validate(withFirstIdentity(t, data, "de.ffw.core.einsatz", "2.0.0"))
	if err != nil || len(got) != 2 || got[0].ID != "de.ffw.core.einsatz" || got[0].Version != "2.0.0" {
		t.Fatalf("Validate = %#v, %v; want accepted non-conflicting version", got, err)
	}
}

func withFirstIdentity(t *testing.T, data []byte, id, version string) []byte {
	t.Helper()
	return rewriteExample(t, data, func(name string, body []byte) []byte {
		if name != "manifest.json" {
			return body
		}
		var manifest struct {
			FormatVersion int
			Templates     []map[string]any
		}
		if err := json.Unmarshal(body, &manifest); err != nil {
			t.Fatal(err)
		}
		manifest.Templates[0]["id"], manifest.Templates[0]["version"] = id, version
		updated, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		return updated
	})
}

func rewriteExample(t *testing.T, data []byte, replace func(string, []byte) []byte) []byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, file := range zr.File {
		r, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(r)
		if closeErr := r.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			t.Fatal(err)
		}
		body = replace(file.Name, body)
		if body == nil {
			continue
		}
		w, err := zw.Create(file.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}
