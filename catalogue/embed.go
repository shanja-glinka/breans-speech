// Package catalogue reads the build's immutable pins. It never fetches files.
// All embedded entries must parse. Domain tests exercise the real catalogue.
package catalogue

import (
	"embed"
	"encoding/json"
	"github.com/shanja-glinka/breans-speech/internal/domain"
)

//go:embed *.json
var manifests embed.FS

// Load returns a fresh snapshot so callers cannot change the pins of another instance.
func Load() (domain.Catalogue, error) {
	var c domain.Catalogue
	entries, err := manifests.ReadDir(".")
	if err != nil {
		return c, err
	}
	for _, entry := range entries {
		data, err := manifests.ReadFile(entry.Name())
		if err != nil {
			return c, err
		}
		// An empty array keeps builds without published engines valid.
		if entry.Name() == "engines.json" {
			if err = json.Unmarshal(data, &c.Engines); err != nil || c.Engines == nil {
				return c, domain.Fail(domain.PackCorrupt)
			}
			continue
		}
		var m domain.Model
		if err = json.Unmarshal(data, &m); err != nil {
			return c, err
		}
		if m.ID == "" || len(m.Variants) == 0 || m.Engine == "" {
			return c, domain.Fail(domain.PackCorrupt)
		}
		c.Models = append(c.Models, m)
	}
	return c, nil
}
