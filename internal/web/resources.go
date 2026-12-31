package web

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/FFW-AHB/FFW-Einsatzbericht-Server/internal/ffwt"
	"github.com/FFW-AHB/FFW-Einsatzbericht-Server/internal/store"
)

const bundleUploadPath = "/admin/templates/upload"
const bundleRequestLimit = ffwt.MaxSize + 64<<10

type resourceStore interface {
	Vehicles(context.Context) ([]store.Vehicle, error)
	SaveVehicle(context.Context, int64, int64, string) (int64, error)
	DeleteVehicle(context.Context, int64, int64) error
	MoveVehicle(context.Context, int64, int64, int64, bool) error
	Bundles(context.Context) ([]store.Bundle, error)
	Bundle(context.Context, int64) (store.Bundle, error)
	SaveBundle(context.Context, int64, store.Bundle) (int64, error)
	SetBundleActive(context.Context, int64, int64, bool) error
	DeleteBundle(context.Context, int64, int64) error
}

var _ resourceStore = (*store.Store)(nil)

type resourcePages struct {
	*server
	db         resourceStore
	uploadSlot chan struct{}
}

func (s *server) resourceRoutes(mux *http.ServeMux) {
	db, _ := s.store.(resourceStore)
	ui := resourcePages{s, db, make(chan struct{}, 1)}
	mux.HandleFunc("GET /admin", s.full(true, func(w http.ResponseWriter, r *http.Request, a store.Account) {
		ui.render(w, r, 200, resourcePage(a, "admin", "overview", "Verwaltung"))
	}))
	routes := map[string]func(http.ResponseWriter, *http.Request, store.Account){
		"GET /admin/vehicles":                ui.listVehicles,
		"POST /admin/vehicles/order":         ui.moveVehicle,
		"GET /admin/vehicles/new":            ui.vehicleForm,
		"POST /admin/vehicles/new":           ui.saveVehicle,
		"GET /admin/vehicles/{id}":           ui.vehicleForm,
		"POST /admin/vehicles/{id}":          ui.saveVehicle,
		"GET /admin/vehicles/{id}/delete":    ui.vehicleDeleteForm,
		"POST /admin/vehicles/{id}/delete":   ui.deleteVehicle,
		"GET /admin/templates":               ui.listBundles,
		"POST " + bundleUploadPath:           ui.uploadBundle,
		"GET /admin/templates/{id}/download": ui.downloadBundle,
		"POST /admin/templates/{id}/state":   ui.setBundleState,
		"GET /admin/templates/{id}/delete":   ui.bundleDeleteForm,
		"POST /admin/templates/{id}/delete":  ui.deleteBundle,
	}
	for pattern, next := range routes {
		mux.HandleFunc(pattern, s.full(true, func(w http.ResponseWriter, r *http.Request, a store.Account) {
			if ui.db == nil {
				ui.message(w, r, 503, "Die Ressourcenverwaltung ist nicht verfügbar.")
				return
			}
			next(w, r, a)
		}))
	}
}

func resourcePage(a store.Account, view, section, title string) page {
	p := accountPage(a, view, title)
	p.AdminSection = section
	return p
}

func (s resourcePages) resourceID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		s.storeError(w, r, store.ErrNotFound)
		return 0, false
	}
	return id, true
}

type vehicleRow struct {
	store.Vehicle
	Up, Down int64
}

func (s resourcePages) listVehicles(w http.ResponseWriter, r *http.Request, a store.Account) {
	p := resourcePage(a, "vehicles", "vehicles", "Fahrzeuge")
	vehicles, err := s.db.Vehicles(r.Context())
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	for i, v := range vehicles {
		row := vehicleRow{Vehicle: v}
		if i > 0 {
			row.Up = vehicles[i-1].ID
		}
		if i+1 < len(vehicles) {
			row.Down = vehicles[i+1].ID
		}
		p.Vehicles = append(p.Vehicles, row)
	}
	s.render(w, r, 200, p)
}

func (s resourcePages) moveVehicle(w http.ResponseWriter, r *http.Request, a store.Account) {
	parts := strings.SplitN(r.PostForm.Get("move"), ":", 3)
	if len(parts) != 3 || (parts[2] != "before" && parts[2] != "after") {
		s.storeError(w, r, store.ErrInvalid)
		return
	}
	id, err := strconv.ParseInt(parts[0], 10, 64)
	target, targetErr := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || targetErr != nil {
		s.storeError(w, r, store.ErrInvalid)
		return
	}
	if err := s.db.MoveVehicle(r.Context(), a.ID, id, target, parts[2] == "after"); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.message(w, r, 404, "Eines der Fahrzeuge ist nicht mehr vorhanden. Öffnen Sie die Fahrzeugliste erneut.")
			return
		}
		s.storeError(w, r, err)
		return
	}
	redirect(w, "/admin/vehicles#vehicle-"+strconv.FormatInt(id, 10))
}

func (s resourcePages) findVehicle(w http.ResponseWriter, r *http.Request) (store.Vehicle, bool) {
	id, ok := s.resourceID(w, r)
	if !ok {
		return store.Vehicle{}, false
	}
	rows, err := s.db.Vehicles(r.Context())
	if err != nil {
		s.storeError(w, r, err)
		return store.Vehicle{}, false
	}
	for _, row := range rows {
		if row.ID == id {
			return row, true
		}
	}
	s.storeError(w, r, store.ErrNotFound)
	return store.Vehicle{}, false
}

func vehiclePage(a store.Account, v store.Vehicle) page {
	title := "Fahrzeug anlegen"
	if v.ID != 0 {
		title = "Fahrzeug bearbeiten"
	}
	p := resourcePage(a, "vehicle", "vehicles", title)
	p.Vehicle = v
	return p
}

func (s resourcePages) vehicleForm(w http.ResponseWriter, r *http.Request, a store.Account) {
	var v store.Vehicle
	if r.PathValue("id") != "" {
		var ok bool
		v, ok = s.findVehicle(w, r)
		if !ok {
			return
		}
	}
	s.render(w, r, 200, vehiclePage(a, v))
}

func (s resourcePages) saveVehicle(w http.ResponseWriter, r *http.Request, a store.Account) {
	var v store.Vehicle
	if r.PathValue("id") != "" {
		var ok bool
		v.ID, ok = s.resourceID(w, r)
		if !ok {
			return
		}
	}
	v.Name = strings.TrimSpace(r.PostForm.Get("name"))
	if _, err := s.db.SaveVehicle(r.Context(), a.ID, v.ID, v.Name); err != nil {
		status, text := storeProblem(err)
		if errors.Is(err, store.ErrInvalid) {
			text = "Geben Sie eine Fahrzeugbezeichnung mit höchstens 100 Zeichen ein."
		}
		if errors.Is(err, store.ErrConflict) {
			text = "Ein Fahrzeug mit dieser Bezeichnung ist bereits vorhanden."
		}
		p := vehiclePage(a, v)
		p.Error = text
		s.render(w, r, status, p)
		return
	}
	redirect(w, "/admin/vehicles")
}

func (s resourcePages) vehicleDeleteForm(w http.ResponseWriter, r *http.Request, a store.Account) {
	v, ok := s.findVehicle(w, r)
	if !ok {
		return
	}
	p := resourcePage(a, "vehicle-delete", "vehicles", "Fahrzeug löschen")
	p.Vehicle = v
	s.render(w, r, 200, p)
}

func (s resourcePages) deleteVehicle(w http.ResponseWriter, r *http.Request, a store.Account) {
	id, ok := s.resourceID(w, r)
	if !ok {
		return
	}
	if r.PostForm.Get("confirm") != "1" {
		s.message(w, r, 400, "Bestätigen Sie zuerst das Löschen des Fahrzeugs.")
		return
	}
	if err := s.db.DeleteVehicle(r.Context(), a.ID, id); err != nil {
		s.storeError(w, r, err)
		return
	}
	redirect(w, "/admin/vehicles")
}

func (s resourcePages) listBundles(w http.ResponseWriter, r *http.Request, a store.Account) {
	s.showBundles(w, r, a, 200, "")
}

func (s resourcePages) showBundles(w http.ResponseWriter, r *http.Request, a store.Account, status int, message string) {
	p := resourcePage(a, "bundles", "templates", "Berichtsvorlagen")
	p.Error = message
	var err error
	p.Bundles, err = s.db.Bundles(r.Context())
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	s.render(w, r, status, p)
}

var errBundleSize = errors.New("bundle exceeds size limit")

func readBundleUpload(r *http.Request) (string, []byte, error) {
	reader, err := r.MultipartReader()
	if err != nil {
		return "", nil, err
	}
	part, err := reader.NextRawPart()
	if err != nil {
		return "", nil, err
	}
	// Do not basename user input: reject ZIPs disguised with a path component.
	_, params, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
	name := strings.TrimSpace(params["filename"])
	if err != nil || part.FormName() != "bundle" || !utf8.ValidString(name) || len(name) > 240 || len(name) <= 5 || strings.ContainsAny(name, "/\\") || strings.ContainsFunc(name, unicode.IsControl) || !strings.EqualFold(name[len(name)-5:], ".ffwt") {
		return "", nil, store.ErrInvalid
	}
	if part.Header.Get("Content-Transfer-Encoding") != "" {
		return "", nil, store.ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(part, ffwt.MaxSize+1))
	if err != nil {
		return "", nil, err
	}
	if len(data) > ffwt.MaxSize {
		return "", nil, errBundleSize
	}
	if len(data) == 0 {
		return "", nil, store.ErrInvalid
	}
	if _, err = reader.NextRawPart(); err != io.EOF {
		if err == nil {
			err = store.ErrInvalid
		}
		return "", nil, err
	}
	if _, err = io.Copy(io.Discard, r.Body); err != nil {
		return "", nil, err
	}
	return name, data, nil
}

func (s resourcePages) uploadBundle(w http.ResponseWriter, r *http.Request, a store.Account) {
	select {
	case s.uploadSlot <- struct{}{}:
		defer func() { <-s.uploadSlot }()
	default:
		w.Header().Set("Retry-After", "5")
		s.showBundles(w, r, a, 503, "Es wird bereits eine Vorlagendatei geprüft. Bitte versuchen Sie es erneut.")
		return
	}
	if r.ContentLength > bundleRequestLimit {
		s.showBundles(w, r, a, 413, "Die Vorlagendatei darf höchstens 10 MiB groß sein.")
		return
	}
	name, data, err := readBundleUpload(r)
	if err != nil {
		var limit *http.MaxBytesError
		if errors.Is(err, errBundleSize) || errors.As(err, &limit) {
			s.showBundles(w, r, a, 413, "Die Vorlagendatei darf höchstens 10 MiB groß sein.")
			return
		}
		s.showBundles(w, r, a, 400, "Wählen Sie genau eine gültige Datei mit der Endung .ffwt aus.")
		return
	}
	definitions, err := ffwt.Validate(data)
	if err != nil {
		s.showBundles(w, r, a, 400, "Die Datei ist kein gültiges Vorlagenpaket. Prüfen Sie, ob sie sich in der Feuerwehr-Einsatzbericht-App importieren lässt.")
		return
	}
	b := store.Bundle{Filename: name, Data: data, Templates: make([]store.BundleTemplate, 0, len(definitions))}
	for _, d := range definitions {
		b.Templates = append(b.Templates, store.BundleTemplate{ID: d.ID, Version: d.Version, Name: d.Name, Digest: d.Digest})
	}
	if _, err = s.db.SaveBundle(r.Context(), a.ID, b); err != nil {
		status, text := storeProblem(err)
		if errors.Is(err, store.ErrConflict) {
			text = "Mindestens eine Vorlagenkennung und Version sind bereits an einen anderen Inhalt gebunden. Verwenden Sie für die geänderte Vorlage eine neue Version."
		}
		s.showBundles(w, r, a, status, text)
		return
	}
	redirect(w, "/admin/templates")
}

func (s resourcePages) downloadBundle(w http.ResponseWriter, r *http.Request, _ store.Account) {
	id, ok := s.resourceID(w, r)
	if !ok {
		return
	}
	b, err := s.db.Bundle(r.Context(), id)
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": b.Filename}))
	w.Header().Set("Content-Length", strconv.Itoa(len(b.Data)))
	if r.Method != http.MethodHead {
		_, _ = w.Write(b.Data)
	}
}

func (s resourcePages) setBundleState(w http.ResponseWriter, r *http.Request, a store.Account) {
	id, ok := s.resourceID(w, r)
	if !ok {
		return
	}
	action := r.PostForm.Get("active")
	if action != "0" && action != "1" {
		s.storeError(w, r, store.ErrInvalid)
		return
	}
	if err := s.db.SetBundleActive(r.Context(), a.ID, id, action == "1"); err != nil {
		s.storeError(w, r, err)
		return
	}
	redirect(w, "/admin/templates")
}

func (s resourcePages) bundleDeleteForm(w http.ResponseWriter, r *http.Request, a store.Account) {
	id, ok := s.resourceID(w, r)
	if !ok {
		return
	}
	list, err := s.db.Bundles(r.Context())
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	for _, b := range list {
		if b.ID == id {
			p := resourcePage(a, "bundle-delete", "templates", "Vorlagenpaket löschen")
			p.Bundle = b
			s.render(w, r, 200, p)
			return
		}
	}
	s.storeError(w, r, store.ErrNotFound)
}

func (s resourcePages) deleteBundle(w http.ResponseWriter, r *http.Request, a store.Account) {
	id, ok := s.resourceID(w, r)
	if !ok {
		return
	}
	if r.PostForm.Get("confirm") != "1" {
		s.message(w, r, 400, "Bestätigen Sie zuerst das Löschen des Vorlagenpakets.")
		return
	}
	if err := s.db.DeleteBundle(r.Context(), a.ID, id); err != nil {
		s.storeError(w, r, err)
		return
	}
	redirect(w, "/admin/templates")
}
