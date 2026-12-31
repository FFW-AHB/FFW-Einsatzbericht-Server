// Package ffwt validates report-template uploads without installing or rendering them.
package ffwt

import (
	"errors"

	"github.com/FFW-AHB/FFW-Einsatzbericht-Server/internal/ffwt/internal/pinned"
)

// MaxSize is the server limit in bytes for the compressed archive.
const MaxSize = 10 << 20

// Template contains the validated metadata of one template version.
type Template struct{ ID, Version, Name, Digest string }

// Validate returns the metadata of newly importable templates in manifest order.
// A template already in the bundled Core registry with the same digest is a no-op.
func Validate(data []byte) ([]Template, error) {
	if len(data) > MaxSize {
		return nil, errors.New("Template-Archiv ist leer oder zu groß")
	}
	entries, err := pinned.Import(data)
	if err != nil {
		return nil, err
	}
	out := make([]Template, len(entries))
	for i, entry := range entries {
		out[i] = Template{ID: entry.ID, Version: entry.Version, Name: entry.Name, Digest: entry.Digest}
	}
	return out, nil
}
