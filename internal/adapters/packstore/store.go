package packstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/shanja-glinka/breans-speech/internal/domain"
)

// Store resolves only pinned catalogue keys within one private instance.
type Store struct {
	dir     string
	cat     domain.Catalogue
	policy  domain.Policy
	client  *http.Client
	workers map[string]worker
}

type worker struct {
	path     string
	pin      domain.File
	override bool
}

// New snapshots policy-authorised development workers at instance startup.
func New(home string, cat domain.Catalogue, policy domain.Policy) *Store {
	s := &Store{
		dir: filepath.Join(home, "packs"), cat: cat, policy: policy,
		client:  &http.Client{Timeout: domain.PackTransferTimeout, CheckRedirect: redirect},
		workers: map[string]worker{},
	}
	for _, e := range cat.Engines {
		if e.Platform == runtime.GOOS+"/"+runtime.GOARCH && e.Protocol == 1 && e.File.Encoding == "" {
			s.workers[e.Name] = worker{path: s.path(e.File), pin: e.File}
		}
	}
	if policy.AllowOverride {
		for _, m := range cat.Models {
			if !policy.Allows(m) {
				continue
			}
			name := strings.NewReplacer("-", "_", ".", "_").Replace(strings.ToUpper(m.Engine))
			path := os.Getenv("BREANS_SPEECH_ENGINE_" + name)
			if path == "" {
				continue
			}
			delete(s.workers, m.Engine)
			if !filepath.IsAbs(path) || checkExecutable(path) != nil {
				continue
			}
			sum, n, err := digest(context.Background(), path, domain.OverrideBytes)
			if err == nil {
				s.workers[m.Engine] = worker{path: path, pin: domain.File{SHA256: sum, Bytes: n}, override: true}
			}
		}
	}
	return s
}

func checkExecutable(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return domain.Fail(domain.PackCorrupt)
	}
	return nil
}

func (s *Store) marker(key domain.Key) string {
	return filepath.Join(s.dir, fmt.Sprintf("%x.ready", sha256.Sum256([]byte(key.Model+"\x00"+key.Variant))))
}

func (s *Store) files(key domain.Key) (worker, []domain.File, error) {
	m, v, ok := s.cat.Lookup(key)
	if !ok {
		return worker{}, nil, domain.Fail(domain.ModelUnknown)
	}
	if !s.policy.Allows(m) {
		return worker{}, nil, domain.Fail(domain.PolicyDenied)
	}
	w := s.workers[m.Engine]
	pins := slices.Concat(m.SharedFiles, v.Files)
	for _, p := range pins {
		if !validPin(p) {
			return worker{}, nil, domain.Fail(domain.PackCorrupt)
		}
	}
	if w.path != "" && !validPin(w.pin) {
		return worker{}, nil, domain.Fail(domain.PackCorrupt)
	}
	return w, pins, nil
}

func validPin(pin domain.File) bool {
	sum, err := hex.DecodeString(pin.SHA256)
	return err == nil && len(sum) == sha256.Size && pin.Bytes > 0 && (pin.Encoding == "" || pin.Encoding == "gzip")
}

func (w worker) check(ctx context.Context) error {
	if w.path == "" {
		return domain.Fail(domain.ModelNotInstalled)
	}
	if err := checkExecutable(w.path); err != nil {
		return err
	}
	return verify(ctx, w.path, w.pin)
}

// Install publishes one ready marker after every object has been verified.
func (s *Store) Install(ctx context.Context, key domain.Key) error {
	w, pins, err := s.files(key)
	if err != nil {
		return err
	}
	if w.path == "" {
		return domain.Fail(domain.ModelNotInstalled)
	}
	// Removal must retain previously verified objects while we fetch the rest.
	install, err := s.claim(ctx, s.marker(key))
	if err != nil {
		return failure(ctx, err)
	}
	defer install.Close()
	if w.override {
		err = w.check(ctx)
	} else {
		err = s.ensure(ctx, w.pin, true)
	}
	for _, p := range pins {
		if err != nil {
			break
		}
		err = s.ensure(ctx, p, false)
	}
	lock, lockErr := s.lock(ctx)
	if lockErr != nil {
		return failure(ctx, lockErr)
	}
	defer lock.Close()
	defer discard(install.Name())
	if err != nil || ctx.Err() != nil {
		return failure(ctx, err)
	}
	f, err := writable(s.marker(key), 0)
	if err != nil {
		return failure(ctx, err)
	}
	return failure(ctx, f.Close())
}

// WithAssets lends a private, verified worker copy for the duration of launch.
func (s *Store) WithAssets(ctx context.Context, key domain.Key, launch func(domain.Assets) error) error {
	w, pins, err := s.files(key)
	if err != nil {
		return err
	}
	lock, err := s.lock(ctx)
	if err != nil {
		return failure(ctx, err)
	}
	defer lock.Close()
	assets, err := s.assets(key, pins)
	if err == nil {
		assets.Executable, err = s.stage(ctx, w)
	}
	if errors.Is(err, os.ErrNotExist) {
		err = domain.Fail(domain.ModelNotInstalled)
	}
	if err != nil {
		return failure(ctx, err)
	}
	defer os.Remove(assets.Executable)
	if ctx.Err() != nil {
		return domain.Fail(domain.Cancelled)
	}
	return launch(assets)
}

func (s *Store) assets(key domain.Key, pins []domain.File) (domain.Assets, error) {
	var empty domain.Assets
	if err := s.private(); err != nil {
		return empty, err
	}
	info, err := os.Lstat(s.marker(key))
	if err != nil {
		return empty, err
	}
	if !info.Mode().IsRegular() {
		return empty, domain.Fail(domain.PackCorrupt)
	}
	files := make(map[string]string)
	for _, p := range pins {
		path := s.path(p)
		info, err := os.Lstat(path)
		if err != nil {
			return empty, err
		}
		if !info.Mode().IsRegular() || info.Size() <= 0 || (p.Encoding == "" && info.Size() != p.Bytes) || (p.Encoding == "gzip" && info.Size() > domain.PackExpansionBytes) {
			return empty, domain.Fail(domain.PackCorrupt)
		}
		files[p.Asset] = path
	}
	return domain.Assets{Files: files}, nil
}

// Installed lists variants with both local weights and a usable worker.
func (s *Store) Installed(ctx context.Context) (map[domain.Key]bool, error) {
	ready := make(map[domain.Key]bool)
	// Many language packs use the same executable. Hash it once per status
	// request. WithAssets still makes a fresh check for every actual launch.
	checked := make(map[string]error)
	for _, m := range s.cat.Models {
		if !s.policy.Allows(m) {
			continue
		}
		for _, v := range m.Variants {
			key := domain.Key{Model: m.ID, Variant: v.ID}
			w, pins, err := s.files(key)
			if err == nil {
				_, err = s.assets(key, pins)
			}
			if err == nil {
				if _, ok := checked[m.Engine]; !ok {
					checked[m.Engine] = w.check(ctx)
				}
				err = checked[m.Engine]
			}
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			switch domain.CodeOf(err) {
			case "":
				ready[key] = true
			case domain.ModelNotInstalled, domain.PackCorrupt:
			default:
				return nil, failure(ctx, err)
			}
		}
	}
	return ready, failure(ctx, nil)
}

// Check verifies home writability, available quota and published pack contents.
// No missing file may trigger a download during diagnosis.
func (s *Store) Check(ctx context.Context) error {
	lock, err := s.lock(ctx)
	if err != nil {
		return failure(ctx, err)
	}
	free, err := s.available()
	lock.Close()
	if err != nil || free <= 0 {
		return domain.Fail(domain.DiskFull)
	}
	allowed, available := false, false
	for _, m := range s.cat.Models {
		if !s.policy.Allows(m) {
			continue
		}
		if m.Kind != "detector" {
			allowed = true
			available = available || s.workers[m.Engine].path != ""
		}
		for _, v := range m.Variants {
			key := domain.Key{Model: m.ID, Variant: v.ID}
			if _, err := os.Lstat(s.marker(key)); os.IsNotExist(err) {
				continue
			}
			w, pins, err := s.files(key)
			if err != nil {
				return err
			}
			if w.check(ctx) != nil {
				return domain.Fail(domain.PackCorrupt)
			}
			if _, err = s.assets(key, pins); err != nil {
				return domain.Fail(domain.PackCorrupt)
			}
			for _, pin := range pins {
				path := s.path(pin)
				if pin.Encoding == "gzip" {
					if verify(ctx, path+".gz", pin) != nil || s.unpack(ctx, path, nil) != nil {
						return domain.Fail(domain.PackCorrupt)
					}
				} else if verify(ctx, path, pin) != nil {
					return domain.Fail(domain.PackCorrupt)
				}
			}
		}
	}
	if allowed && !available {
		return domain.Fail(domain.EngineFailed)
	}
	return nil
}

// UpgradeFailure recovers the last failed attempt across standalone exits.
func (s *Store) UpgradeFailure(key domain.Key) (time.Time, error) {
	info, err := os.Lstat(s.marker(key) + ".failed")
	if os.IsNotExist(err) {
		return time.Time{}, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return time.Time{}, domain.Fail(domain.PackCorrupt)
	}
	return info.ModTime(), nil
}

// RecordUpgradeFailure publishes only a timestamp. A manual install can still
// proceed while the service avoids automatic retries.
func (s *Store) RecordUpgradeFailure(key domain.Key, at time.Time) error {
	f, err := os.CreateTemp(s.dir, ".failure-")
	if err != nil {
		return domain.Fail(domain.DiskFull)
	}
	defer os.Remove(f.Name())
	if f.Close() != nil || os.Chtimes(f.Name(), at, at) != nil || os.Rename(f.Name(), s.marker(key)+".failed") != nil {
		return domain.Fail(domain.DiskFull)
	}
	return nil
}
