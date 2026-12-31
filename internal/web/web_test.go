package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const testOrigin = "https://fire.example"

func TestSetupDoesNotRedeemOnGetAndStoresOnlyDigest(t *testing.T) {
	s := newTestStore()
	h, err := New(s, testOrigin, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	raw, digest, err := Token()
	if err != nil {
		t.Fatal(err)
	}
	if raw == digest || len(digest) != 64 {
		t.Fatal("invalid token/digest pair")
	}
	s.invite = digest
	path := strings.TrimPrefix(InviteURL(testOrigin, raw), testOrigin)
	w := request(h, "GET", path, "", nil, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), raw) || s.redeemed != "" {
		t.Fatalf("setup form or GET mutation: %d", w.Code)
	}
	form := url.Values{"token": {raw}, "password": {"geeignetes-passwort"}, "confirm": {"geeignetes-passwort"}}
	w = request(h, "POST", "/setup", testOrigin, form, nil)
	if w.Code != 303 || w.Header().Get("Location") != "/login" || s.redeemed != digest {
		t.Fatalf("redeem: %d", w.Code)
	}
	if got := request(h, "POST", "/setup", testOrigin, form, nil).Code; got != 400 {
		t.Fatalf("reuse: %d", got)
	}
}

func TestPasswordLoginGatesMemberAdministration(t *testing.T) {
	s := newTestStore()
	h, err := New(s, testOrigin, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{"username": {"crew"}, "password": {"geeignetes-passwort"}}
	w := request(h, "POST", "/login", testOrigin, form, nil)
	if w.Code != 303 || w.Header().Get("Location") != "/" || len(w.Result().Cookies()) != 1 {
		t.Fatalf("login: %d", w.Code)
	}
	c := w.Result().Cookies()[0]
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Domain != "" || c.Path != "/" {
		t.Fatal("cookie flags")
	}
	if strings.Contains(w.Body.String(), c.Value) || s.lastKey != tokenDigest(c.Value) {
		t.Fatal("raw session did not stay in cookie")
	}
	if w = request(h, "GET", "/", "", nil, c); w.Code != 200 || !strings.Contains(w.Body.String(), "Arbeitsbereich") || strings.Contains(w.Body.String(), "/admin/members") {
		t.Fatalf("workspace: %d", w.Code)
	}
	if w = request(h, "POST", "/admin/members/new", testOrigin, url.Values{}, c); w.Code != 403 {
		t.Fatalf("non-admin mutation: %d", w.Code)
	}
	w = request(h, "POST", "/logout", testOrigin, url.Values{}, c)
	if w.Code != 303 || len(w.Result().Cookies()) != 1 || w.Result().Cookies()[0].MaxAge != -1 {
		t.Fatalf("logout: %d", w.Code)
	}
	if w = request(h, "GET", "/", "", nil, c); w.Code != 303 || w.Header().Get("Location") != "/login" {
		t.Fatalf("old session: %d", w.Code)
	}
}

func request(h http.Handler, method, path, origin string, values url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://proxy-backend.invalid"+path, strings.NewReader(values.Encode()))
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if values != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestAdminNavigationListsResourceAreas(t *testing.T) {
	s := newTestStore()
	s.a.Role = 3
	h, err := New(s, testOrigin, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	w := request(h, "POST", "/login", testOrigin, url.Values{"username": {"crew"}, "password": {"geeignetes-passwort"}}, nil)
	if w.Code != 303 || len(w.Result().Cookies()) != 1 {
		t.Fatalf("login: %d", w.Code)
	}
	w = request(h, "GET", "/admin", "", nil, w.Result().Cookies()[0])
	for _, text := range []string{"Mannschaft", "Fahrzeuge", "Berichtsvorlagen", `href="/admin/members"`, `href="/admin/vehicles"`, `href="/admin/templates"`} {
		if w.Code != 200 || !strings.Contains(w.Body.String(), text) {
			t.Errorf("admin overview: %d, missing %s", w.Code, text)
		}
	}
}

func TestRoutingErrorsInGerman(t *testing.T) {
	h, err := New(newTestStore(), testOrigin, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path, text, allow string
		status                    int
	}{
		{"GET", "/unbekannt", "Diese Seite wurde nicht gefunden.", "", 404},
		{"GET", "/logout", "Diese Anfragemethode ist hier nicht erlaubt.", "POST", 405},
		{"HEAD", "/unbekannt", "", "", 404},
	} {
		w := request(h, tc.method, tc.path, "", nil, nil)
		if w.Code != tc.status || w.Header().Get("Allow") != tc.allow || w.Header().Get("Content-Language") != "de" {
			t.Errorf("%s %s: %d %v", tc.method, tc.path, w.Code, w.Header())
		}
		if tc.method == "HEAD" && w.Body.Len() != 0 || tc.method != "HEAD" && (!strings.Contains(w.Body.String(), `lang="de"`) || !strings.Contains(w.Body.String(), tc.text)) {
			t.Errorf("%s %s: unexpected response body: %q", tc.method, tc.path, w.Body.String())
		}
	}
}

func TestLoginSurface(t *testing.T) {
	h, err := New(newTestStore(), testOrigin, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	w := request(h, "GET", "/login", "", nil, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `lang="de"`) || !strings.Contains(w.Body.String(), `name="password"`) {
		t.Fatalf("login page: %d %s", w.Code, w.Body.String())
	}
	for header, want := range map[string]string{"Cache-Control": "no-store", "Referrer-Policy": "no-referrer", "Content-Security-Policy": "default-src 'none'"} {
		if !strings.Contains(w.Header().Get(header), want) {
			t.Errorf("%s: %q", header, w.Header().Get(header))
		}
	}
	for _, origin := range []string{"", "http://proxy-backend.invalid", "https://foreign.example"} {
		if got := request(h, "POST", "/login", origin, url.Values{}, nil).Code; got != 403 {
			t.Errorf("origin %q: %d", origin, got)
		}
	}
	if w := request(h, "GET", "/style.css", "", nil, nil); w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/css") {
		t.Errorf("style: %d", w.Code)
	}
}

func TestProxyLimitSeparatesAccountsButKeepsGlobalCeiling(t *testing.T) {
	var a attempts
	now := time.Now()
	for i := 0; i < 12; i++ {
		if !a.allow("", "login:one", now) {
			t.Fatalf("account attempt %d denied", i+1)
		}
	}
	if a.allow("", "login:one", now) {
		t.Fatal("per-account cap not enforced")
	}
	for i := 12; i < 240; i++ {
		if !a.allow("", "", now) {
			t.Fatalf("proxy requests blocked at %d", i)
		}
	}
	if a.allow("", "login:other", now) {
		t.Fatal("global cap not enforced")
	}
	if !a.allow("", "login:one", now.Add(time.Minute)) {
		t.Fatal("limits did not reset")
	}
}

func TestUnsafeRequestsBoundedAndUseBrowserFetchMetadata(t *testing.T) {
	h, err := New(newTestStore(), testOrigin, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	post := func(origin, site, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "http://proxy-backend.invalid/setup", strings.NewReader(body))
		r.Header.Set("Origin", origin)
		r.Header.Set("Sec-Fetch-Site", site)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := post("null", "same-origin", "token=invalid"); w.Code != 400 {
		t.Fatalf("same-origin no-referrer form: %d", w.Code)
	}
	if w := post(testOrigin, "same-site", "token=invalid"); w.Code != 403 {
		t.Fatalf("sibling origin: %d", w.Code)
	}
	if w := post("https://other.example", "same-origin", "token=invalid"); w.Code != 403 {
		t.Fatalf("origin mismatch: %d", w.Code)
	}
	if w := post(testOrigin, "same-origin", "token="+strings.Repeat("a", 8192)); w.Code != 413 {
		t.Fatalf("oversized form: %d", w.Code)
	}
	if w := post(testOrigin, "same-origin", "token=a&token=b"); w.Code != 400 {
		t.Fatalf("duplicate form field: %d", w.Code)
	}
	for i := 1; i < 20; i++ {
		if w := post(testOrigin, "same-origin", "token=invalid"); w.Code != 400 {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	if w := post(testOrigin, "same-origin", "token=invalid"); w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatalf("attempt limit: %d", w.Code)
	}
}
