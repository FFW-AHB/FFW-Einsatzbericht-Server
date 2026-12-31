package web

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/FFW-AHB/FFW-Einsatzbericht-Server/internal/store"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

func TestTOTPSetupRecoveryAndSessionRotation(t *testing.T) {
	s := newTestStore()
	h, err := newHandler(s, testOrigin, make([]byte, 32), s.now)
	if err != nil {
		t.Fatal(err)
	}
	password := "geeignetes-passwort"
	login := func() *http.Cookie {
		t.Helper()
		w := request(h, "POST", "/login", testOrigin, url.Values{"username": {"crew"}, "password": {password}}, nil)
		if w.Code != 303 || len(w.Result().Cookies()) != 1 {
			t.Fatalf("login: %d", w.Code)
		}
		return w.Result().Cookies()[0]
	}
	c := login()
	w := request(h, "POST", "/account/totp/start", testOrigin, url.Values{"password": {password}}, c)
	manual := regexp.MustCompile(`<code class="secret">([A-Z2-7]+)</code>`).FindStringSubmatch(w.Body.String())
	challenge := regexp.MustCompile(`name="enrollment" value="([A-Za-z0-9_-]+)"`).FindStringSubmatch(w.Body.String())
	if w.Code != 200 || len(manual) != 2 || len(challenge) != 2 || s.a.Secret != "" {
		t.Fatalf("start: %d", w.Code)
	}
	code, err := totp.GenerateCode(manual[1], s.now())
	if err != nil {
		t.Fatal(err)
	}
	enable := url.Values{"password": {password}, "enrollment": {challenge[1]}, "code": {code}}
	w = request(h, "POST", "/account/totp/enable", testOrigin, enable, c)
	if w.Code != 200 || s.a.Secret == "" || strings.Contains(s.a.Secret, manual[1]) || len(s.recovery) == 0 {
		t.Fatalf("enable: %d", w.Code)
	}
	codes := regexp.MustCompile(`<li><code>([0-9a-f]{8}-[0-9a-f]{8}-[0-9a-f]{8})</code></li>`).FindStringSubmatch(w.Body.String())
	if len(codes) != 2 {
		t.Fatal("no printable recovery code")
	}
	recovery := codes[1]
	if !s.recovery[tokenDigest(recovery)] || s.recovery[recovery] {
		t.Fatal("raw recovery code in store or incorrect digest")
	}
	if w = request(h, "GET", "/account", "", nil, c); w.Code != 303 || strings.Contains(w.Body.String(), recovery) {
		t.Fatalf("old session after enable: %d", w.Code)
	}
	c = login()
	if w = request(h, "GET", "/", "", nil, c); w.Code != 303 || w.Header().Get("Location") != "/login/otp" {
		t.Fatalf("pending bypass: %d", w.Code)
	}
	form := url.Values{"code": {recovery}}
	w = request(h, "POST", "/login/otp", testOrigin, form, c)
	if w.Code != 303 || len(w.Result().Cookies()) != 1 || w.Result().Cookies()[0].Value == c.Value || s.recovery[tokenDigest(recovery)] {
		t.Fatalf("recovery completion: %d", w.Code)
	}
	if w = request(h, "GET", "/account", "", nil, w.Result().Cookies()[0]); w.Code != 200 || strings.Contains(w.Body.String(), recovery) {
		t.Fatalf("account after recovery: %d", w.Code)
	}
	c = login()
	if w = request(h, "POST", "/login/otp", testOrigin, form, c); w.Code != 401 {
		t.Fatalf("recovery re-use: %d", w.Code)
	}
	if w = request(h, "POST", "/login/otp", testOrigin, url.Values{"code": {code}}, c); w.Code != 401 {
		t.Fatalf("enrollment TOTP time step accepted again: %d", w.Code)
	}
	s.stamp = s.stamp.Add(30 * time.Second)
	code, err = totp.GenerateCode(manual[1], s.now())
	if err != nil {
		t.Fatal(err)
	}
	w = request(h, "POST", "/login/otp", testOrigin, url.Values{"code": {code}}, c)
	if w.Code != 303 || len(w.Result().Cookies()) != 1 {
		t.Fatalf("TOTP login: %d", w.Code)
	}
	c = w.Result().Cookies()[0]
	disable := url.Values{"password": {password}, "code": {code}}
	if w = request(h, "POST", "/account/totp/disable", testOrigin, disable, c); w.Code != 401 || s.a.Secret == "" {
		t.Fatalf("disable accepted an already used code: %d", w.Code)
	}
	s.stamp = s.stamp.Add(30 * time.Second)
	code, err = totp.GenerateCode(manual[1], s.now())
	if err != nil {
		t.Fatal(err)
	}
	disable.Set("code", code)
	disable.Set("password", "falsches-passwort")
	if w = request(h, "POST", "/account/totp/disable", testOrigin, disable, c); w.Code != 401 || s.a.Secret == "" {
		t.Fatalf("disable without reauthentication: %d", w.Code)
	}
	disable.Set("password", password)
	if w = request(h, "POST", "/account/totp/disable", testOrigin, disable, c); w.Code != 200 || s.a.Secret != "" || len(s.recovery) != 0 {
		t.Fatalf("disable: %d", w.Code)
	}
	if w = request(h, "GET", "/account", "", nil, login()); w.Code != 200 || !strings.Contains(w.Body.String(), "Nicht aktiv") {
		t.Fatalf("account after disable: %d", w.Code)
	}
}

func TestAdminViewsAndLastAdminErrors(t *testing.T) {
	s := newTestStore()
	s.a.Role = 3
	s.members = []store.Member{{ID: 7, First: "<script>", Last: "Beispiel", Birth: s.now().AddDate(-28, 0, 0), Role: 3, Username: s.a.Username, Ready: true}}
	h, err := newHandler(s, testOrigin, make([]byte, 32), s.now)
	if err != nil {
		t.Fatal(err)
	}
	w := request(h, "POST", "/login", testOrigin, url.Values{"username": {"crew"}, "password": {"geeignetes-passwort"}}, nil)
	if w.Code != 303 {
		t.Fatalf("login: %d", w.Code)
	}
	c := w.Result().Cookies()[0]
	w = request(h, "GET", "/admin/members", "", nil, c)
	if w.Code != 200 || strings.Contains(w.Body.String(), "<script>") || !strings.Contains(w.Body.String(), "&lt;script&gt;") || !strings.Contains(w.Body.String(), ">28</td>") {
		t.Fatalf("member list: %d", w.Code)
	}
	w = request(h, "GET", "/admin/members/7/delete", "", nil, c)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "endgültig löschen") || s.deleted {
		t.Fatalf("confirmation: %d", w.Code)
	}
	if w = request(h, "POST", "/admin/members/7/delete", testOrigin, url.Values{}, c); w.Code != 400 || s.deleted {
		t.Fatalf("unconfirmed deletion: %d", w.Code)
	}
	w = request(h, "POST", "/admin/members/7/delete", testOrigin, url.Values{"confirm": {"1"}}, c)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "einsatzbereiter Administrator") {
		t.Fatalf("last admin error: %d", w.Code)
	}
	form := url.Values{"username": {"crew"}}
	w = request(h, "POST", "/admin/members/7/invite", testOrigin, form, c)
	if w.Code != 200 || s.invite == "" || strings.Contains(w.Body.String(), s.invite) {
		t.Fatalf("invite: %d", w.Code)
	}
	raw := regexp.MustCompile(`/setup\?token=([A-Za-z0-9_-]+)`).FindStringSubmatch(w.Body.String())
	if len(raw) != 2 || tokenDigest(raw[1]) != s.invite {
		t.Fatal("invite digest mismatch")
	}
	w = request(h, "GET", "/admin/members/7", "", nil, c)
	if w.Code != 200 || strings.Contains(w.Body.String(), raw[1]) {
		t.Fatalf("invite shown again: %d", w.Code)
	}
	w = request(h, "POST", "/admin/members/new", testOrigin, url.Values{"first": {"Ada"}, "last": {"Beispiel"}, "birth": {"2000-01-01"}, "role": {"1"}}, c)
	if w.Code != 303 || w.Header().Get("Location") != "/admin/members/8" || s.members[1].Role != 1 {
		t.Fatalf("member creation: %d", w.Code)
	}
	if w = request(h, "POST", "/admin/members/new", testOrigin, url.Values{"first": {"Ada"}, "last": {"Beispiel"}, "birth": {"1800-01-01"}, "role": {"1"}}, c); w.Code != 400 || len(s.members) != 2 {
		t.Fatalf("invalid birth year: %d", w.Code)
	}
}

func (s *testStore) NewSession(_ context.Context, a store.Account, key, stage string) error {
	s.lastKey = key
	s.sessions[key] = store.Session{Account: a, Stage: stage}
	return nil
}

func (s *testStore) Session(_ context.Context, key string) (store.Session, error) {
	v, ok := s.sessions[key]
	if !ok {
		return store.Session{}, store.ErrNotFound
	}
	return v, nil
}

func (s *testStore) Account(_ context.Context, username string) (store.Account, error) {
	if username != s.a.Username {
		return store.Account{}, store.ErrNotFound
	}
	return s.a, nil
}

func (s *testStore) Logout(_ context.Context, key string) error {
	delete(s.sessions, key)
	return nil
}

func (s *testStore) Redeem(_ context.Context, key, password string) error {
	if key != s.invite || s.redeemed != "" || bcrypt.CompareHashAndPassword([]byte(password), []byte("geeignetes-passwort")) != nil {
		return store.ErrInvalid
	}
	s.redeemed = key
	return nil
}

type testStore struct {
	a                         store.Account
	sessions                  map[string]store.Session
	invite, redeemed, lastKey string
	recovery                  map[string]bool
	lastStep                  int64
	members                   []store.Member
	deleted                   bool
	stamp                     time.Time
}

func newTestStore() *testStore {
	hash, err := bcrypt.GenerateFromPassword([]byte("geeignetes-passwort"), bcrypt.MinCost)
	if err != nil {
		panic(err)
	}
	return &testStore{a: store.Account{ID: 7, Username: "crew", Password: string(hash), Role: 2, Generation: 1}, sessions: make(map[string]store.Session), lastStep: -1, stamp: time.Date(2026, 1, 1, 11, 0, 10, 0, time.UTC)}
}

func (s *testStore) now() time.Time { return s.stamp }

func (s *testStore) Members(context.Context) ([]store.Member, error) { return s.members, nil }

func (s *testStore) SaveMember(_ context.Context, actor, id int64, first, last string, birth time.Time, role int) (int64, error) {
	if actor != s.a.ID {
		return 0, store.ErrDenied
	}
	for i, m := range s.members {
		if m.ID == id {
			m.First, m.Last, m.Birth, m.Role = first, last, birth, role
			s.members[i] = m
			return id, nil
		}
	}
	if id != 0 {
		return 0, store.ErrNotFound
	}
	id = int64(len(s.members)) + 7
	s.members = append(s.members, store.Member{ID: id, First: first, Last: last, Birth: birth, Role: role})
	return id, nil
}

func (s *testStore) DeleteMember(_ context.Context, actor, id int64) error {
	s.deleted = true
	return store.ErrLastAdmin
}

func (s *testStore) Invite(_ context.Context, actor, id int64, username, key string, resetOTP bool) error {
	if actor != s.a.ID {
		return store.ErrDenied
	}
	s.invite = key
	return nil
}

func (s *testStore) SetTOTP(_ context.Context, a store.Account, secret string, step int64, recovery []string) error {
	if a.ID != s.a.ID || a.Generation != s.a.Generation {
		return store.ErrDenied
	}
	if step <= s.lastStep {
		return store.ErrInvalid
	}
	s.a.Secret = secret
	s.a.Generation++
	s.lastStep = step
	s.sessions = make(map[string]store.Session)
	s.recovery = make(map[string]bool)
	for _, digest := range recovery {
		s.recovery[digest] = true
	}
	return nil
}

func (s *testStore) FinishOTP(_ context.Context, key, newKey string, step int64, recovery string) error {
	session, ok := s.sessions[key]
	if !ok || session.Stage != "otp" {
		return store.ErrNotFound
	}
	if recovery != "" {
		if !s.recovery[recovery] {
			return store.ErrInvalid
		}
		delete(s.recovery, recovery)
	} else {
		if step <= s.lastStep {
			return store.ErrInvalid
		}
		s.lastStep = step
	}
	delete(s.sessions, key)
	session.Stage = "full"
	s.sessions[newKey] = session
	return nil
}
