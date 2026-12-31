package web

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/FFW-AHB/FFW-Einsatzbericht-Server/internal/store"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

const (
	totpPeriod      = 30
	codeError       = "Der Code ist ungültig oder wurde bereits benutzt. Warten Sie gegebenenfalls auf den nächsten Code."
	enrollmentError = "Die Einrichtung ist ungültig oder abgelaufen. Bitte beginnen Sie erneut."
)

func (s *server) otpSession(w http.ResponseWriter, r *http.Request) (store.Account, bool) {
	session, err := s.session(r)
	switch {
	case missingSession(err):
		redirect(w, "/login")
	case err != nil:
		s.storeError(w, r, err)
	case session.Stage != authOTP:
		redirect(w, "/")
	case session.Account.Secret == "":
		s.message(w, r, 401, "Die Sitzung ist ungültig. Bitte melden Sie sich erneut an.")
	default:
		return session.Account, true
	}
	return store.Account{}, false
}

func (s *server) challenge(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.otpSession(w, r); ok {
		s.render(w, r, 200, page{View: "otp", Title: "Zwei-Faktor-Anmeldung"})
	}
}

func seedBinding(a store.Account) []byte { return fmt.Appendf(nil, "ffw-totp-seed-v1:%d", a.ID) }
func enrollBinding(a store.Account, sessionKey string) []byte {
	return fmt.Appendf(nil, "ffw-totp-enrollment-v1:%d:%d:%s", a.ID, a.Generation, sessionKey)
}

func (s *server) seal(value, aad []byte) string {
	return base64.RawURLEncoding.EncodeToString(s.aead.Seal(nil, nil, value, aad))
}

func (s *server) open(value string, aad []byte) ([]byte, error) {
	data, err := base64.RawURLEncoding.Strict().DecodeString(value)
	if err != nil {
		return nil, err
	}
	return s.aead.Open(nil, nil, data, aad)
}

func codeStep(code, secret string, now time.Time) (int64, bool) {
	if len(code) != 6 {
		return 0, false
	}
	for _, b := range []byte(code) {
		if b < '0' || b > '9' {
			return 0, false
		}
	}
	opts := totp.ValidateOpts{Period: totpPeriod, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1}
	for _, delta := range []time.Duration{0, -totpPeriod * time.Second, totpPeriod * time.Second} {
		stamp := now.Add(delta)
		ok, err := totp.ValidateCustom(code, secret, stamp, opts)
		if err == nil && ok {
			return stamp.Unix() / totpPeriod, true
		}
	}
	return 0, false
}

func recoveryDigest(raw string) string {
	raw = strings.ToLower(raw)
	if len(raw) != 26 || raw[8] != '-' || raw[17] != '-' {
		return ""
	}
	if _, err := hex.DecodeString(raw[:8] + raw[9:17] + raw[18:]); err != nil {
		return ""
	}
	return tokenDigest(raw)
}

func (s *server) finishOTP(w http.ResponseWriter, r *http.Request) {
	a, ok := s.otpSession(w, r)
	if !ok || !s.attempt(w, r, fmt.Sprintf("otp:%d", a.ID)) {
		return
	}
	p := page{View: "otp", Title: "Zwei-Faktor-Anmeldung", Error: codeError}
	code := strings.TrimSpace(r.PostForm.Get("code"))
	recovery := recoveryDigest(code)
	step := int64(-1)
	if recovery == "" {
		secret, err := s.open(a.Secret, seedBinding(a))
		if err != nil {
			s.storeError(w, r, err)
			return
		}
		step, ok = codeStep(code, string(secret), s.now())
		if !ok {
			s.render(w, r, 401, p)
			return
		}
	}
	raw, key, err := Token()
	if err == nil {
		err = s.store.FinishOTP(r.Context(), s.sessionKey(r), key, step, recovery)
	}
	if err != nil {
		if missingSession(err) || errors.Is(err, store.ErrConflict) {
			s.render(w, r, 401, p)
		} else {
			s.storeError(w, r, err)
		}
		return
	}
	s.cookie(w, raw)
	redirect(w, "/")
}

func passwordOK(a store.Account, password string) bool {
	return len(password) > 0 && len(password) <= 72 && bcrypt.CompareHashAndPassword([]byte(a.Password), []byte(password)) == nil
}

type enrollment struct {
	Seed    string `json:"s"`
	Expires int64  `json:"e"`
}

func (s *server) startTOTP(w http.ResponseWriter, r *http.Request, a store.Account) {
	if !s.attempt(w, r, fmt.Sprintf("settings:%d", a.ID)) {
		return
	}
	p := accountPage(a, "account", "Mein Konto")
	if a.Secret != "" {
		redirect(w, "/account")
		return
	}
	if !passwordOK(a, r.PostForm.Get("password")) {
		p.Error = "Das Passwort ist ungültig."
		s.render(w, r, 401, p)
		return
	}
	key, err := totp.Generate(totp.GenerateOpts{Issuer: "Feuerwehr-Einsatzbericht", AccountName: a.Username, Period: totpPeriod, SecretSize: 20})
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	data, err := json.Marshal(enrollment{Seed: key.Secret(), Expires: s.now().Add(10 * time.Minute).Unix()})
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	p.View, p.Title = "enroll", "Zwei-Faktor-Anmeldung einrichten"
	p.SetupKey, p.Enrollment = key.Secret(), s.seal(data, enrollBinding(a, s.sessionKey(r)))
	s.render(w, r, 200, p)
}

func newRecovery() (raw, digests []string, err error) {
	for range 10 {
		var data [12]byte
		if _, err = rand.Read(data[:]); err != nil {
			return nil, nil, err
		}
		encoded := hex.EncodeToString(data[:])
		code := encoded[:8] + "-" + encoded[8:16] + "-" + encoded[16:]
		raw = append(raw, code)
		digests = append(digests, tokenDigest(code))
	}
	return raw, digests, nil
}

func (s *server) enableTOTP(w http.ResponseWriter, r *http.Request, a store.Account) {
	if !s.attempt(w, r, fmt.Sprintf("settings:%d", a.ID)) {
		return
	}
	if a.Secret != "" {
		redirect(w, "/account")
		return
	}
	now := s.now()
	token := r.PostForm.Get("enrollment")
	var e enrollment
	unsealed, err := s.open(token, enrollBinding(a, s.sessionKey(r)))
	if len(token) > 256 || err != nil || json.Unmarshal(unsealed, &e) != nil || e.Seed == "" || now.Unix() >= e.Expires {
		s.render(w, r, 400, accountPageWithError(a, enrollmentError))
		return
	}
	p := accountPage(a, "enroll", "Zwei-Faktor-Anmeldung einrichten")
	p.SetupKey, p.Enrollment = e.Seed, token
	if !passwordOK(a, r.PostForm.Get("password")) {
		// Do not redisplay the seed without fresh password verification.
		s.render(w, r, 401, accountPageWithError(a, "Das Passwort ist ungültig. Bitte beginnen Sie die Einrichtung erneut."))
		return
	}
	step, ok := codeStep(strings.TrimSpace(r.PostForm.Get("code")), e.Seed, now)
	if !ok {
		p.Error = codeError
		s.render(w, r, 401, p)
		return
	}
	raw, digests, err := newRecovery()
	if err == nil {
		err = s.store.SetTOTP(r.Context(), a, s.seal([]byte(e.Seed), seedBinding(a)), step, digests)
	}
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	// Store revoked existing sessions. Never duplicate the recovery codes on GET.
	s.cookie(w, "")
	s.render(w, r, 200, page{View: "recovery", Title: "Wiederherstellungscodes sichern", Recovery: raw})
}

func accountPageWithError(a store.Account, text string) page {
	p := accountPage(a, "account", "Mein Konto")
	p.Error = text
	return p
}

func (s *server) disableTOTP(w http.ResponseWriter, r *http.Request, a store.Account) {
	if !s.attempt(w, r, fmt.Sprintf("settings:%d", a.ID)) {
		return
	}
	if a.Secret == "" {
		redirect(w, "/account")
		return
	}
	if !passwordOK(a, r.PostForm.Get("password")) {
		s.render(w, r, 401, accountPageWithError(a, "Das Passwort ist ungültig."))
		return
	}
	secret, err := s.open(a.Secret, seedBinding(a))
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	step, ok := codeStep(strings.TrimSpace(r.PostForm.Get("code")), string(secret), s.now())
	if !ok {
		s.render(w, r, 401, accountPageWithError(a, codeError))
		return
	}
	if err = s.store.SetTOTP(r.Context(), a, "", step, nil); err != nil {
		if errors.Is(err, store.ErrInvalid) || errors.Is(err, store.ErrConflict) {
			s.render(w, r, 401, accountPageWithError(a, codeError))
		} else {
			s.storeError(w, r, err)
		}
		return
	}
	s.cookie(w, "")
	s.render(w, r, 200, page{View: "message", Title: "Zwei-Faktor-Anmeldung deaktiviert", Notice: "Melden Sie sich erneut mit Ihrem Passwort an."})
}
