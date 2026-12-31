package web

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/FFW-AHB/FFW-Einsatzbericht-Server/internal/ffwt"
)

func checkResourceWorkflow(t *testing.T, h http.Handler, admin, crew *http.Cookie) {
	t.Helper()
	post := func(path string, data url.Values, c *http.Cookie, want int) {
		t.Helper()
		if w := request(h, "POST", path, testOrigin, data, c); w.Code != want {
			t.Fatalf("POST %s = %d, want %d", path, w.Code, want)
		}
	}
	get := func(path string, c *http.Cookie, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := request(h, "GET", path, "", nil, c)
		if w.Code != want {
			t.Fatalf("GET %s = %d, want %d", path, w.Code, want)
		}
		return w
	}
	for _, path := range []string{"/admin", "/admin/vehicles", "/admin/templates", "/admin/templates/1/download"} {
		get(path, nil, 303)
		get(path, crew, 403)
	}
	get("/admin", admin, 200)
	post("/admin/vehicles/new", url.Values{"name": {"LF 20"}}, crew, 403)
	post("/admin/vehicles/new", url.Values{"name": {"LF 20"}}, admin, 303)
	post("/admin/vehicles/new", url.Values{"name": {" lf 20 "}}, admin, 409)
	post("/admin/vehicles/1", url.Values{"name": {"HLF 20"}}, admin, 303)
	if got := get("/admin/vehicles", admin, 200).Body.String(); !strings.Contains(got, ">HLF 20<") {
		t.Fatal("vehicle edit not shown")
	}
	get("/admin/vehicles/1/delete", admin, 200)
	post("/admin/vehicles/1/delete", url.Values{}, admin, 400)
	post("/admin/vehicles/1/delete", url.Values{"confirm": {"1"}}, admin, 303)

	upload := func(name string, data []byte, c *http.Cookie, origin string, want int) {
		t.Helper()
		var body bytes.Buffer
		mp := multipart.NewWriter(&body)
		part, err := mp.CreateFormFile("bundle", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = part.Write(data); err != nil {
			t.Fatal(err)
		}
		if err = mp.Close(); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", bundleUploadPath, &body)
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", mp.FormDataContentType())
		r.AddCookie(c)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("upload %q = %d, want %d", name, w.Code, want)
		}
	}
	data, err := os.ReadFile("../ffwt/testdata/neutral-templates.ffwt")
	if err != nil {
		t.Fatal(err)
	}
	upload("Neutral.ffwt", data, crew, testOrigin, 403)
	upload("Neutral.ffwt", data, admin, "https://anderer-server.example.org", 403)
	upload("Neutral.zip", data, admin, testOrigin, 400)
	upload("Neutral.ffwt", []byte("kein Vorlagenpaket"), admin, testOrigin, 400)
	upload("Neutral.ffwt", make([]byte, (10<<20)+1), admin, testOrigin, 413)
	data = bundleWithTabbedName(t, data)
	if _, err := ffwt.Validate(data); err != nil {
		t.Fatalf("modified fixture no longer validates: %v", err)
	}
	upload("Übung.ffwt", data, admin, testOrigin, 303)
	if got := get("/admin/templates", admin, 200).Body.String(); !strings.Contains(got, "Übung.ffwt") || !strings.Contains(got, ">Inaktiv<") || !strings.Contains(got, "Neutraler Prüfbericht") {
		t.Fatal("uploaded package not listed as inactive")
	}
	w := get("/admin/templates/1/download", admin, 200)
	mode, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
	if err != nil || mode != "attachment" || params["filename"] != "Übung.ffwt" || !bytes.Equal(w.Body.Bytes(), data) {
		t.Fatal("download differs from original bundle")
	}
	post("/admin/templates/1/state", url.Values{"active": {"1"}}, admin, 303)
	if got := get("/admin/templates", admin, 200).Body.String(); !strings.Contains(got, ">Aktiv<") {
		t.Fatal("activation not shown")
	}
	get("/admin/templates/1/delete", admin, 200)
	post("/admin/templates/1/delete", url.Values{}, admin, 400)
	post("/admin/templates/1/delete", url.Values{"confirm": {"1"}}, admin, 303)
	get("/admin/templates/1/download", admin, 404)
}

func bundleWithTabbedName(t *testing.T, data []byte) []byte {
	t.Helper()
	input, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	z := zip.NewWriter(&output)
	changed := false
	for _, entry := range input.File {
		if entry.Name != "manifest.json" {
			if err = z.Copy(entry); err != nil {
				t.Fatal(err)
			}
			continue
		}
		r, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		manifest, err := io.ReadAll(r)
		closeErr := r.Close()
		if err != nil || closeErr != nil {
			t.Fatalf("read manifest: %v, %v", err, closeErr)
		}
		name, err := json.Marshal("Neutraler" + string(rune(9)) + "Prüfbericht")
		if err != nil {
			t.Fatal(err)
		}
		modified := bytes.Replace(manifest, []byte(`"Neutraler Prüfbericht"`), name, 1)
		if bytes.Equal(modified, manifest) {
			t.Fatal("name not found in sample manifest")
		}
		w, err := z.Create(entry.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write(modified); err != nil {
			t.Fatal(err)
		}
		changed = true
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("manifest not found")
	}
	return output.Bytes()
}
