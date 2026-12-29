package packstore

import (
	"context"
	"errors"
	"os"
	"slices"

	"github.com/shanja-glinka/breans-speech/internal/domain"
)

// Remove unpublishes a variant and reclaims only its unshared objects.
func (s *Store) Remove(ctx context.Context, key domain.Key) error {
	w, pins, err := s.files(key)
	if err != nil {
		return err
	}
	lock, err := s.lock(ctx)
	if err != nil {
		return failure(ctx, err)
	}
	defer lock.Close()
	if err := discard(s.marker(key)); err != nil {
		return failure(ctx, err)
	}
	keep, err := s.references()
	if err != nil {
		return failure(ctx, err)
	}
	if !w.override && w.path != "" {
		pins = append(pins, w.pin)
	}
	for _, p := range pins {
		if keep[p.SHA256] {
			continue
		}
		for _, suffix := range []string{"", ".part", ".gz", ".gz.part", ".unpack"} {
			if err := discard(s.path(p) + suffix); err != nil {
				return failure(ctx, err)
			}
		}
	}
	return nil
}

// Include installs between objects as well as variants hidden by policy.
func (s *Store) references() (map[string]bool, error) {
	keep := make(map[string]bool)
	for _, m := range s.cat.Models {
		for _, v := range m.Variants {
			marker := s.marker(domain.Key{Model: m.ID, Variant: v.ID})
			_, err := os.Lstat(marker)
			if errors.Is(err, os.ErrNotExist) {
				_, err = os.Lstat(marker + ".lock")
			}
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			for _, p := range slices.Concat(m.SharedFiles, v.Files) {
				keep[p.SHA256] = true
			}
			for _, e := range s.cat.Engines {
				if e.Name == m.Engine {
					keep[e.File.SHA256] = true
				}
			}
		}
	}
	return keep, nil
}
