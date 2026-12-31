package web

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/FFW-AHB/FFW-Einsatzbericht-Server/internal/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pquerna/otp/totp"
)

func TestPostgresWebAccountSurvivesRestartAndRevocation(t *testing.T) {
	dsn := os.Getenv("FFW_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("FFW_TEST_DATABASE_URL not set")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid PostgreSQL test DSN")
	}
	base := stdlib.OpenDB(*cfg)
	defer base.Close()
	var random [8]byte
	if _, err = rand.Read(random[:]); err != nil {
		t.Fatal(err)
	}
	schema := "ffw_web_" + hex.EncodeToString(random[:])
	if _, err = base.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err = base.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	cfg.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*cfg)
	defer func() { _ = db.Close() }()
	s := &store.Store{DB: db}
	if err = s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(30 * time.Second).Add(5 * time.Second)
	key := make([]byte, 32)
	if _, err = rand.Read(key); err != nil {
		t.Fatal(err)
	}
	makeHandler := func() http.Handler {
		t.Helper()
		h, err := newHandler(s, testOrigin, key, func() time.Time { return now })
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	h := makeHandler()
	raw, digest, err := Token()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Bootstrap(t.Context(), "Alex", "Muster", time.Date(1990, 1, 1, 0, 0, 0, 0, time.UTC), "operator", digest); err != nil {
		t.Fatal(err)
	}
	const password = "ein langes Testkennwort"
	form := func(path string, data url.Values, c *http.Cookie, status int) (string, *http.Cookie, string) {
		t.Helper()
		w := request(h, "POST", path, testOrigin, data, c)
		if w.Code != status {
			t.Fatalf("%s: status=%d, expected=%d", path, w.Code, status)
		}
		var newCookie *http.Cookie
		if cookies := w.Result().Cookies(); len(cookies) > 0 {
			newCookie = cookies[0]
		}
		return w.Body.String(), newCookie, w.Header().Get("Location")
	}
	setup := func(token string, status int) {
		t.Helper()
		form("/setup", url.Values{"token": {token}, "password": {password}, "confirm": {password}}, nil, status)
	}
	login := func(user string, status int, want string) *http.Cookie {
		t.Helper()
		_, cookie, loc := form("/login", url.Values{"username": {user}, "password": {password}}, nil, status)
		if loc != want || (status == 303 && cookie == nil) {
			t.Fatalf("login redirect=%q; want %q", loc, want)
		}
		return cookie
	}
	match := func(pattern, body string) string {
		t.Helper()
		m := regexp.MustCompile(pattern).FindStringSubmatch(body)
		if len(m) != 2 {
			t.Fatalf("missing expected field %s", pattern)
		}
		return m[1]
	}
	setup(raw, 303)
	admin := login("operator", 303, "/")
	_, _, member := form("/admin/members/new", url.Values{"first": {"Mara"}, "last": {"Muster"}, "birth": {"2000-01-02"}, "role": {"2"}}, admin, 303)
	body, _, _ := form(member+"/invite", url.Values{"username": {"crew"}}, admin, 200)
	setup(match(`/setup\?token=([A-Za-z0-9_-]+)`, body), 303)
	crew := login("crew", 303, "/")
	if w := request(h, "GET", "/admin/members", "", nil, crew); w.Code != 403 {
		t.Fatalf("non-admin admin page: %d", w.Code)
	}
	t.Run("Stammdaten und Vorlagen", func(t *testing.T) { checkResourceWorkflow(t, h, admin, crew) })
	body, _, _ = form("/account/totp/start", url.Values{"password": {password}}, crew, 200)
	seed := match(`<code class="secret">([A-Z2-7]+)</code>`, body)
	enrollment := match(`name="enrollment" value="([A-Za-z0-9_-]+)"`, body)
	otpCode := func() string {
		t.Helper()
		v, err := totp.GenerateCode(seed, now)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	body, _, _ = form("/account/totp/enable", url.Values{"password": {password}, "enrollment": {enrollment}, "code": {otpCode()}}, crew, 200)
	recovery := match(`<li><code>([0-9a-f]{8}-[0-9a-f]{8}-[0-9a-f]{8})</code></li>`, body)
	now = now.Add(30 * time.Second)
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db = stdlib.OpenDB(*cfg)
	s = &store.Store{DB: db}
	if err = s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	h = makeHandler()
	if w := request(h, "GET", "/admin/members", "", nil, admin); w.Code != 200 {
		t.Fatalf("admin session did not survive restart: %d", w.Code)
	}
	partial := login("crew", 303, "/login/otp")
	if w := request(h, "GET", "/", "", nil, partial); w.Code != 303 || w.Header().Get("Location") != "/login/otp" {
		t.Fatal("second factor bypass")
	}
	_, crew, _ = form("/login/otp", url.Values{"code": {otpCode()}}, partial, 303)
	partial = login("crew", 303, "/login/otp")
	form("/login/otp", url.Values{"code": {otpCode()}}, partial, 401)
	form("/login/otp", url.Values{"code": {recovery}}, partial, 303)
	partial = login("crew", 303, "/login/otp")
	form("/login/otp", url.Values{"code": {recovery}}, partial, 401)
	form(member, url.Values{"first": {"Mara"}, "last": {"Muster"}, "birth": {"2000-01-02"}, "role": {"1"}}, admin, 303)
	if w := request(h, "GET", "/", "", nil, crew); w.Code != 303 || w.Header().Get("Location") != "/login" {
		t.Fatal("revoked session still in workspace")
	}
	login("crew", 401, "")
	if w := request(h, "GET", "/admin/members", "", nil, admin); w.Code != 200 || !strings.Contains(w.Body.String(), "Mara") {
		t.Fatal("role revocation removed member")
	}
	form(member+"/delete", url.Values{"confirm": {"1"}}, admin, 303)
	if w := request(h, "GET", "/admin/members", "", nil, admin); w.Code != 200 || strings.Contains(w.Body.String(), "Mara") {
		t.Fatal("member was not deleted")
	}
}
