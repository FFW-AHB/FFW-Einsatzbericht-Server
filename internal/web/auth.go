package web

import (
	"errors"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/FFW-AHB/FFW-Einsatzbericht-Server/internal/store"
	"golang.org/x/crypto/bcrypt"
)

const (
	authFull   = "full"
	authOTP    = "otp"
	loginError = "Benutzername oder Passwort ist ungültig."
	setupError = "Der Link ist ungültig, abgelaufen oder wurde bereits benutzt. Lassen Sie sich bei Bedarf einen neuen Link erstellen."
)

// A process-wide ceiling bounds expensive operations even when source addresses
// change. Per-account buckets work behind the local proxy without trusting headers.
type attempts struct {
	mu       sync.Mutex
	until    time.Time
	total    int
	peers    map[string]int
	accounts map[string]int
}

func (a *attempts) allow(peer, account string, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !now.Before(a.until) {
		a.until = now.Add(time.Minute)
		a.total = 0
		a.peers = make(map[string]int)
		a.accounts = make(map[string]int)
	}
	if a.total >= 240 || (peer != "" && a.peers[peer] >= 20) || (account != "" && a.accounts[account] >= 12) {
		return false
	}
	a.total++
	if peer != "" {
		a.peers[peer]++
	}
	if account != "" {
		a.accounts[account]++
	}
	return true
}

func (s *server) attempt(w http.ResponseWriter, r *http.Request, account string) bool {
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		peer = "unknown"
	}
	if s.secure && net.ParseIP(peer).IsLoopback() {
		// Production HTTPS terminates at the local proxy. Avoid treating every
		// browser as one peer; the proxy must throttle per client at the edge.
		peer = ""
	}
	if !s.attempts.allow(peer, account, time.Now()) {
		w.Header().Set("Retry-After", "60")
		s.message(w, r, 429, "Zu viele Anmelde- oder Sicherheitsversuche. Bitte warten Sie eine Minute.")
		return false
	}
	return true
}

func (s *server) routes(mux *http.ServeMux) {
	s.resourceRoutes(mux)
	mux.HandleFunc("GET /{$}", s.full(false, s.workspace))
	mux.HandleFunc("POST /login", s.login)
	mux.HandleFunc("GET /login/otp", s.challenge)
	mux.HandleFunc("POST /login/otp", s.finishOTP)
	mux.HandleFunc("POST /logout", s.logout)
	mux.HandleFunc("GET /setup", s.setupPage)
	mux.HandleFunc("POST /setup", s.setup)
	mux.HandleFunc("GET /account", s.full(false, s.account))
	mux.HandleFunc("POST /account/totp/start", s.full(false, s.startTOTP))
	mux.HandleFunc("POST /account/totp/enable", s.full(false, s.enableTOTP))
	mux.HandleFunc("POST /account/totp/disable", s.full(false, s.disableTOTP))
	mux.HandleFunc("GET /admin/members", s.full(true, s.members))
	mux.HandleFunc("GET /admin/members/new", s.full(true, s.newMember))
	mux.HandleFunc("POST /admin/members/new", s.full(true, s.saveNewMember))
	mux.HandleFunc("GET /admin/members/{id}", s.full(true, s.editMember))
	mux.HandleFunc("POST /admin/members/{id}", s.full(true, s.saveMember))
	mux.HandleFunc("GET /admin/members/{id}/delete", s.full(true, s.confirmDelete))
	mux.HandleFunc("POST /admin/members/{id}/delete", s.full(true, s.deleteMember))
	mux.HandleFunc("POST /admin/members/{id}/invite", s.full(true, s.invite))
}

func (s *server) cookieName() string {
	if s.secure {
		return "__Host-ffw_session"
	}
	return "ffw_session"
}

func (s *server) cookie(w http.ResponseWriter, raw string) {
	c := &http.Cookie{Name: s.cookieName(), Value: raw, Path: "/", Secure: s.secure, HttpOnly: true, SameSite: http.SameSiteLaxMode}
	if raw == "" {
		c.MaxAge = -1
		c.Expires = time.Unix(1, 0)
	}
	http.SetCookie(w, c)
}

func (s *server) sessionKey(r *http.Request) string {
	matches := r.CookiesNamed(s.cookieName())
	if len(matches) != 1 || !validToken(matches[0].Value) {
		return ""
	}
	return tokenDigest(matches[0].Value)
}

func (s *server) session(r *http.Request) (store.Session, error) {
	key := s.sessionKey(r)
	if key == "" {
		return store.Session{}, store.ErrNotFound
	}
	session, err := s.store.Session(r.Context(), key)
	if err == nil && (session.Account.ID <= 0 || !webRole(session.Account.Role) || (session.Stage != authFull && session.Stage != authOTP)) {
		return store.Session{}, store.ErrNotFound
	}
	return session, err
}

func missingSession(err error) bool {
	return errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrDenied) || errors.Is(err, store.ErrInvalid)
}

type authenticated func(http.ResponseWriter, *http.Request, store.Account)

func (s *server) full(admin bool, next authenticated) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		session, err := s.session(r)
		switch {
		case missingSession(err):
			redirect(w, "/login")
		case err != nil:
			s.storeError(w, r, err)
		case session.Stage == authOTP:
			redirect(w, "/login/otp")
		case admin && session.Account.Role != 3:
			s.message(w, r, 403, "Für diese Aktion fehlt die Berechtigung.")
		default:
			if r.Method == http.MethodPost {
				r = r.WithContext(store.WithFullSession(r.Context(), s.sessionKey(r), session.Account))
			}
			next(w, r, session.Account)
		}
	}
}

func webRole(role int) bool { return role == 2 || role == 3 }

func (s *server) loginPage(w http.ResponseWriter, r *http.Request) {
	session, err := s.session(r)
	switch {
	case missingSession(err):
		s.render(w, r, 200, page{View: "login", Title: "Anmelden"})
	case err != nil:
		s.storeError(w, r, err)
	case session.Stage == authOTP:
		redirect(w, "/login/otp")
	default:
		redirect(w, "/")
	}
}

func (s *server) login(w http.ResponseWriter, r *http.Request) {
	username := strings.TrimSpace(r.PostForm.Get("username"))
	scope := "login:invalid"
	if validUsername(username) {
		scope = "login:" + strings.ToLower(username)
	}
	if !s.attempt(w, r, scope) {
		return
	}
	if s.sessionKey(r) != "" {
		session, err := s.session(r)
		if err == nil {
			if session.Stage == authOTP {
				redirect(w, "/login/otp")
			} else {
				redirect(w, "/")
			}
			return
		}
		if !missingSession(err) {
			s.storeError(w, r, err)
			return
		}
	}
	password := r.PostForm.Get("password")
	var a store.Account
	var err error
	if validUsername(username) {
		a, err = s.store.Account(r.Context(), username)
	}
	hash := s.dummy
	known := err == nil && a.ID > 0 && webRole(a.Role) && a.Password != ""
	if known {
		hash = []byte(a.Password)
	}
	eligible := password != "" && len(password) <= 72
	if !eligible {
		password = "invalid"
	}
	good := bcrypt.CompareHashAndPassword(hash, []byte(password)) == nil
	if !known || !eligible || !good {
		s.render(w, r, 401, page{View: "login", Title: "Anmelden", Error: loginError})
		return
	}
	stage, location := authFull, "/"
	if a.Secret != "" {
		stage, location = authOTP, "/login/otp"
	}
	raw, key, err := Token()
	if err == nil {
		err = s.store.NewSession(r.Context(), a, key, stage)
	}
	if err != nil {
		if missingSession(err) || errors.Is(err, store.ErrConflict) {
			s.render(w, r, 401, page{View: "login", Title: "Anmelden", Error: loginError})
		} else {
			s.storeError(w, r, err)
		}
		return
	}
	s.cookie(w, raw)
	redirect(w, location)
}

var usernamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._@+-]{0,63}$`)

func validUsername(username string) bool {
	return usernamePattern.MatchString(strings.ToLower(username))
}

func (s *server) workspace(w http.ResponseWriter, r *http.Request, a store.Account) {
	s.render(w, r, 200, accountPage(a, "workspace", "Arbeitsbereich"))
}

func (s *server) account(w http.ResponseWriter, r *http.Request, a store.Account) {
	s.render(w, r, 200, accountPage(a, "account", "Mein Konto"))
}

func (s *server) logout(w http.ResponseWriter, r *http.Request) {
	if key := s.sessionKey(r); key != "" {
		if err := s.store.Logout(r.Context(), key); err != nil && !missingSession(err) {
			s.storeError(w, r, err)
			return
		}
	}
	s.cookie(w, "")
	redirect(w, "/login")
}

func (s *server) setupPage(w http.ResponseWriter, r *http.Request) {
	tokens := r.URL.Query()["token"]
	if len(tokens) != 1 || !validToken(tokens[0]) {
		s.message(w, r, 400, setupError)
		return
	}
	s.render(w, r, 200, page{View: "setup", Title: "Passwort festlegen", Token: tokens[0]})
}

func (s *server) setup(w http.ResponseWriter, r *http.Request) {
	if !s.attempt(w, r, "") {
		return
	}
	raw := r.PostForm.Get("token")
	if !validToken(raw) {
		s.message(w, r, 400, setupError)
		return
	}
	p := page{View: "setup", Title: "Passwort festlegen", Token: raw}
	password := r.PostForm.Get("password")
	switch {
	case len(password) > 72 || !utf8.ValidString(password) || utf8.RuneCountInString(password) < 12:
		p.Error = "Das Passwort muss mindestens 12 Zeichen und darf höchstens 72 UTF-8-Bytes enthalten."
	case password != r.PostForm.Get("confirm"):
		p.Error = "Die beiden Passwörter stimmen nicht überein."
	}
	if p.Error != "" {
		s.render(w, r, 400, p)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err == nil {
		err = s.store.Redeem(r.Context(), tokenDigest(raw), string(hash))
	}
	if err != nil {
		if missingSession(err) || errors.Is(err, store.ErrConflict) {
			s.message(w, r, 400, setupError)
		} else {
			s.storeError(w, r, err)
		}
		return
	}
	// Let a user who already has a session sign in with the newly set password.
	if key := s.sessionKey(r); key != "" {
		s.cookie(w, "")
	}
	redirect(w, "/login")
}
