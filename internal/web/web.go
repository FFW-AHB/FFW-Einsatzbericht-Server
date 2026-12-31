// Package web serves the server's HTML account and member management UI.
package web

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/FFW-AHB/FFW-Einsatzbericht-Server/internal/store"
	"golang.org/x/crypto/bcrypt"
)

// Store owns authorization, expiry, generation checks, and atomic state transitions.
type Store interface {
	Members(context.Context) ([]store.Member, error)
	SaveMember(ctx context.Context, actor, id int64, first, last string, birth time.Time, role int) (int64, error)
	DeleteMember(ctx context.Context, actor, id int64) error
	Invite(ctx context.Context, actor, id int64, username, key string, resetOTP bool) error
	Redeem(ctx context.Context, key, password string) error
	Account(ctx context.Context, username string) (store.Account, error)
	NewSession(ctx context.Context, account store.Account, key, stage string) error
	Session(ctx context.Context, key string) (store.Session, error)
	Logout(ctx context.Context, key string) error
	FinishOTP(ctx context.Context, key, newKey string, step int64, recovery string) error
	SetTOTP(ctx context.Context, account store.Account, secret string, step int64, recovery []string) error
}

//go:embed templates/*.html style.css vehicle-order.js
var assets embed.FS

type server struct {
	store    Store
	origin   string
	secure   bool
	aead     cipher.AEAD
	tmpl     *template.Template
	css      []byte
	posts    chan struct{}
	attempts attempts
	dummy    []byte
	now      func() time.Time
}

// New configures a handler for a dedicated browser origin. HTTPS is required
// except on explicitly configured HTTP loopback development origins.
func New(s Store, origin string, otpKey []byte) (http.Handler, error) {
	return newHandler(s, origin, otpKey, time.Now)
}

func newHandler(s Store, origin string, otpKey []byte, now func() time.Time) (http.Handler, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Path != "" || origin != u.Scheme+"://"+u.Host {
		return nil, errors.New("web: expected an exact origin without a path")
	}
	secure := u.Scheme == "https"
	if !secure {
		ip := net.ParseIP(u.Hostname())
		if u.Scheme != "http" || !(u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())) {
			return nil, errors.New("web: HTTPS is required outside loopback")
		}
	}
	if s == nil || len(otpKey) != 32 {
		return nil, errors.New("web: store and 32-byte OTP key required")
	}
	block, err := aes.NewCipher(otpKey)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	tmpl, err := template.ParseFS(assets, "templates/*.html")
	if err != nil {
		return nil, err
	}
	css, err := assets.ReadFile("style.css")
	if err != nil {
		return nil, err
	}
	dummy, err := bcrypt.GenerateFromPassword([]byte("dummy password never accepted"), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	app := &server{store: s, origin: origin, secure: secure, aead: aead, tmpl: tmpl, css: css, posts: make(chan struct{}, 16), dummy: dummy, now: now}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /style.css", app.style)
	mux.HandleFunc("GET /vehicle-order.js", func(w http.ResponseWriter, r *http.Request) {
		script, err := assets.ReadFile("vehicle-order.js")
		if err != nil {
			app.message(w, r, 500, "Die Sortierfunktion konnte nicht geladen werden.")
			return
		}
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		if r.Method != http.MethodHead {
			_, _ = w.Write(script)
		}
	})
	mux.HandleFunc("GET /login", app.loginPage)
	app.routes(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { app.serve(w, r, mux) }), nil
}

// Token returns a random bearer token and the SHA-256 digest to persist.
func Token() (raw, digest string, err error) {
	var data [32]byte
	if _, err = rand.Read(data[:]); err != nil {
		return "", "", err
	}
	raw = base64.RawURLEncoding.EncodeToString(data[:])
	return raw, tokenDigest(raw), nil
}

func tokenDigest(raw string) string {
	hash := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(hash[:])
}

func validToken(raw string) bool {
	if len(raw) != 43 {
		return false
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(raw)
	return err == nil && len(b) == 32
}

// InviteURL builds the manual setup/reset URL for a raw one-time token.
// The dedicated origin's proxy/access logs must omit the query string.
func InviteURL(origin, raw string) string {
	return strings.TrimSuffix(origin, "/") + "/setup?token=" + url.QueryEscape(raw)
}

func (s *server) serve(w http.ResponseWriter, r *http.Request, mux *http.ServeMux) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	csp := "default-src 'none'; style-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
	if r.URL.Path == "/admin/vehicles" {
		csp += "; script-src 'self'"
	}
	h.Set("Content-Security-Policy", csp)
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
		if !s.sameOrigin(r) {
			s.message(w, r, 403, "Anfrage abgelehnt.")
			return
		}
	}
	if r.Method == http.MethodPost {
		select {
		case s.posts <- struct{}{}:
			defer func() { <-s.posts }()
		default:
			w.Header().Set("Retry-After", "5")
			s.message(w, r, 503, "Zu viele gleichzeitige Anfragen. Bitte erneut versuchen.")
			return
		}
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if r.URL.Path == bundleUploadPath {
			if err != nil || media != "multipart/form-data" {
				s.message(w, r, 415, "Wählen Sie eine Vorlagendatei zum Hochladen aus.")
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, bundleRequestLimit)
			mux.ServeHTTP(w, r)
			return
		}
		if err != nil || media != "application/x-www-form-urlencoded" {
			s.message(w, r, 415, "Unbekanntes Formularformat.")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 8192)
		if err := r.ParseForm(); err != nil {
			var large *http.MaxBytesError
			if errors.As(err, &large) {
				s.message(w, r, 413, "Das Formular ist zu groß.")
			} else {
				s.message(w, r, 400, "Ungültiges Formular.")
			}
			return
		}
		for _, values := range r.PostForm {
			if len(values) != 1 {
				s.message(w, r, 400, "Ungültiges Formular.")
				return
			}
		}
	}
	if fallback, pattern := mux.Handler(r); pattern == "" {
		// Keep the mux's status and Allow header, not its English error body.
		result := &routingError{header: h}
		fallback.ServeHTTP(result, r)
		if result.status == http.StatusMethodNotAllowed {
			s.message(w, r, result.status, "Diese Anfragemethode ist hier nicht erlaubt.")
		} else {
			s.message(w, r, http.StatusNotFound, "Diese Seite wurde nicht gefunden.")
		}
		return
	}
	mux.ServeHTTP(w, r)
}

type routingError struct {
	header http.Header
	status int
}

func (e *routingError) Header() http.Header         { return e.header }
func (e *routingError) WriteHeader(status int)      { e.status = status }
func (e *routingError) Write(p []byte) (int, error) { return len(p), nil }

func (s *server) sameOrigin(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	sites := r.Header.Values("Sec-Fetch-Site")
	if len(origins) > 1 || len(sites) > 1 || (len(sites) == 1 && sites[0] != "same-origin") {
		return false
	}
	if len(origins) == 1 && origins[0] == s.origin {
		return true
	}
	// A same-origin navigation POST may carry Origin: null because of no-referrer.
	// Fetch Metadata is set by the browser and cannot be set by cross-origin script.
	return len(sites) == 1 && (len(origins) == 0 || origins[0] == "null")
}

func (s *server) style(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	if r.Method != http.MethodHead {
		_, _ = w.Write(s.css)
	}
}

type page struct {
	View, Title, Error, Notice        string
	User                              string
	Admin, TOTP                       bool
	Member                            memberView
	Members                           []memberView
	Roles                             []roleView
	Token, Link, SetupKey, Enrollment string
	Recovery                          []string
	AdminSection                      string
	Vehicles                          []vehicleRow
	Vehicle                           store.Vehicle
	Bundles                           []store.Bundle
	Bundle                            store.Bundle
}

func (s *server) render(w http.ResponseWriter, r *http.Request, status int, p page) {
	if p.Admin && p.AdminSection == "" {
		if strings.HasPrefix(r.URL.Path, "/admin/members") {
			p.AdminSection = "members"
		}
	}
	w.Header().Set("Content-Language", "de")
	var body bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&body, "page", p); err != nil {
		http.Error(w, "Seite konnte nicht angezeigt werden.", 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, &body)
	}
}

func (s *server) message(w http.ResponseWriter, r *http.Request, status int, text string) {
	s.render(w, r, status, page{View: "message", Title: "Hinweis", Error: text})
}

func redirect(w http.ResponseWriter, p string) {
	w.Header().Set("Location", p)
	w.WriteHeader(http.StatusSeeOther)
}

func accountPage(a store.Account, view, title string) page {
	return page{View: view, Title: title, User: a.Username, Admin: a.Role == 3, TOTP: a.Secret != ""}
}

func storeProblem(err error) (int, string) {
	switch {
	case errors.Is(err, store.ErrLastAdmin):
		return 409, "Mindestens ein einsatzbereiter Administrator muss verbleiben. Richten Sie zuerst einen weiteren Administrator ein."
	case errors.Is(err, store.ErrConflict):
		return 409, "Die Angaben stehen im Konflikt mit bestehenden Daten oder wurden inzwischen geändert. Bitte prüfen Sie den aktuellen Stand."
	case errors.Is(err, store.ErrDenied):
		return 403, "Für diese Aktion fehlt die Berechtigung."
	case errors.Is(err, store.ErrNotFound):
		return 404, "Der Eintrag ist nicht mehr vorhanden."
	case errors.Is(err, store.ErrInvalid):
		return 400, "Die Angaben sind ungültig."
	default:
		return 500, "Die Anfrage konnte nicht verarbeitet werden. Bitte versuchen Sie es später erneut."
	}
}

func (s *server) storeError(w http.ResponseWriter, r *http.Request, err error) {
	status, text := storeProblem(err)
	s.message(w, r, status, text)
}

func memberPath(id int64) string { return fmt.Sprintf("/admin/members/%d", id) }
