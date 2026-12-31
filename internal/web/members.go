package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/FFW-AHB/FFW-Einsatzbericht-Server/internal/store"
)

var rightNames = [...]string{"Kein Zugriff", "Nur App", "App und Arbeitsbereich", "App, Arbeitsbereich und Verwaltung"}

type roleView struct {
	Value    int
	Name     string
	Selected bool
}

type memberView struct {
	ID                                                      int64
	First, Last, Birth, Username, Age, Rights, Status, Path string
	Role                                                    int
	Web, Ready, TOTP                                        bool
}

func roleChoices(role int) []roleView {
	out := make([]roleView, len(rightNames))
	for i, name := range rightNames {
		out[i] = roleView{Value: i, Name: name, Selected: i == role}
	}
	return out
}

func ageAt(birth, now time.Time) string {
	if birth.IsZero() {
		return "–"
	}
	by, bm, bd := birth.Date()
	ny, nm, nd := now.Date()
	years := ny - by
	if nm < bm || (nm == bm && nd < bd) {
		years--
	}
	if years < 0 {
		return "–"
	}
	return strconv.Itoa(years)
}

func memberDisplay(m store.Member, now time.Time) memberView {
	v := memberView{ID: m.ID, First: m.First, Last: m.Last, Username: m.Username, Role: m.Role, Path: memberPath(m.ID), Age: ageAt(m.Birth, now), Web: webRole(m.Role), Ready: m.Ready, TOTP: m.TOTP}
	if !m.Birth.IsZero() {
		v.Birth = m.Birth.Format(time.DateOnly)
	}
	v.Rights = "Unbekannt"
	if m.Role >= 0 && m.Role < len(rightNames) {
		v.Rights = rightNames[m.Role]
	}
	switch {
	case !v.Web:
		v.Status = "Kein Webzugang"
	case v.Ready:
		v.Status = "Aktiv · " + v.Username
	case v.Username != "":
		v.Status = "Passwort ausstehend · " + v.Username
	default:
		v.Status = "Noch nicht eingerichtet"
	}
	return v
}

func (s *server) members(w http.ResponseWriter, r *http.Request, a store.Account) {
	members, err := s.store.Members(r.Context())
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	p := accountPage(a, "members", "Mitglieder")
	now := s.now()
	for _, m := range members {
		p.Members = append(p.Members, memberDisplay(m, now))
	}
	s.render(w, r, 200, p)
}

func (s *server) findMember(w http.ResponseWriter, r *http.Request) (memberView, bool) {
	raw := r.PathValue("id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || raw != strconv.FormatInt(id, 10) {
		s.storeError(w, r, store.ErrNotFound)
		return memberView{}, false
	}
	members, err := s.store.Members(r.Context())
	if err != nil {
		s.storeError(w, r, err)
		return memberView{}, false
	}
	for _, m := range members {
		if m.ID == id {
			return memberDisplay(m, s.now()), true
		}
	}
	s.storeError(w, r, store.ErrNotFound)
	return memberView{}, false
}

func memberPage(a store.Account, m memberView) page {
	title := "Mitglied bearbeiten"
	if m.ID == 0 {
		title = "Mitglied anlegen"
	}
	p := accountPage(a, "member", title)
	p.Member, p.Roles = m, roleChoices(m.Role)
	return p
}

func (s *server) newMember(w http.ResponseWriter, r *http.Request, a store.Account) {
	s.render(w, r, 200, memberPage(a, memberView{Path: "/admin/members/new"}))
}

func (s *server) editMember(w http.ResponseWriter, r *http.Request, a store.Account) {
	if m, ok := s.findMember(w, r); ok {
		s.render(w, r, 200, memberPage(a, m))
	}
}

func (s *server) saveNewMember(w http.ResponseWriter, r *http.Request, a store.Account) {
	s.save(w, r, a, memberView{Path: "/admin/members/new"})
}

func (s *server) saveMember(w http.ResponseWriter, r *http.Request, a store.Account) {
	if m, ok := s.findMember(w, r); ok {
		s.save(w, r, a, m)
	}
}

func validName(name string) bool {
	return name != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= 100 && strings.IndexFunc(name, unicode.IsControl) == -1
}

func (s *server) save(w http.ResponseWriter, r *http.Request, a store.Account, m memberView) {
	first := strings.TrimSpace(r.PostForm.Get("first"))
	last := strings.TrimSpace(r.PostForm.Get("last"))
	rawBirth := r.PostForm.Get("birth")
	rawRole := r.PostForm.Get("role")
	birth, birthErr := time.Parse(time.DateOnly, rawBirth)
	role, roleErr := strconv.Atoi(rawRole)
	p := memberPage(a, m)
	p.Member.First, p.Member.Last, p.Member.Birth = first, last, rawBirth
	if roleErr == nil && role >= 0 && role < len(rightNames) {
		p.Roles = roleChoices(role)
	}
	switch {
	case !validName(first) || !validName(last):
		p.Error = "Bitte geben Sie einen gültigen Vor- und Nachnamen an (jeweils höchstens 100 Zeichen)."
	case birthErr != nil || birth.Year() < 1900 || ageAt(birth, s.now()) == "–":
		p.Error = "Bitte geben Sie ein Geburtsdatum ab 1900 an, das nicht in der Zukunft liegt."
	case roleErr != nil || role < 0 || role >= len(rightNames) || strconv.Itoa(role) != rawRole:
		p.Error = "Bitte wählen Sie gültige Zugriffsrechte aus."
	}
	if p.Error != "" {
		s.render(w, r, 400, p)
		return
	}
	id, err := s.store.SaveMember(r.Context(), a.ID, m.ID, first, last, birth, role)
	if err != nil {
		status, text := storeProblem(err)
		if status == 403 {
			s.storeError(w, r, err)
			return
		}
		p.Error = text
		s.render(w, r, status, p)
		return
	}
	redirect(w, memberPath(id))
}

func (s *server) confirmDelete(w http.ResponseWriter, r *http.Request, a store.Account) {
	if m, ok := s.findMember(w, r); ok {
		p := accountPage(a, "delete", "Mitglied löschen")
		p.Member = m
		s.render(w, r, 200, p)
	}
}

func (s *server) deleteMember(w http.ResponseWriter, r *http.Request, a store.Account) {
	if r.PostForm.Get("confirm") != "1" {
		s.message(w, r, 400, "Bestätigen Sie zuerst das Löschen des Mitglieds.")
		return
	}
	m, ok := s.findMember(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteMember(r.Context(), a.ID, m.ID); err != nil {
		s.storeError(w, r, err)
		return
	}
	redirect(w, "/admin/members")
}

func (s *server) invite(w http.ResponseWriter, r *http.Request, a store.Account) {
	m, ok := s.findMember(w, r)
	if !ok {
		return
	}
	if !m.Web {
		s.message(w, r, 403, "Für dieses Mitglied ist kein Webzugang freigegeben.")
		return
	}
	p := memberPage(a, m)
	username := strings.TrimSpace(r.PostForm.Get("username"))
	reset := r.PostForm.Get("reset_otp")
	if !validUsername(username) {
		p.Error = "Der Benutzername beginnt mit einem Buchstaben (a–z) oder einer Ziffer. Danach sind auch Punkt, Unterstrich, @, Plus und Bindestrich erlaubt (maximal 64 Zeichen)."
		s.render(w, r, 400, p)
		return
	}
	if reset != "" && reset != "1" {
		s.message(w, r, 400, "Ungültige Auswahl zur Zwei-Faktor-Anmeldung.")
		return
	}
	p.Member.Username = username
	raw, key, err := Token()
	if err == nil {
		err = s.store.Invite(r.Context(), a.ID, m.ID, username, key, reset == "1")
	}
	if err != nil {
		status, text := storeProblem(err)
		if status == 403 {
			s.storeError(w, r, err)
			return
		}
		if status == 400 {
			text = "Der Benutzername ist ungültig. Bitte korrigieren Sie Ihre Angaben."
		}
		if errors.Is(err, store.ErrConflict) {
			text = "Der Benutzername ist bereits vergeben oder der Kontostand wurde inzwischen geändert."
		}
		p.Error = text
		s.render(w, r, status, p)
		return
	}
	p.View, p.Title = "invite", "Einmaliger Link"
	p.Link = InviteURL(s.origin, raw)
	if m.ID == a.ID {
		p.User = ""
		s.cookie(w, "")
	}
	s.render(w, r, 200, p)
}
