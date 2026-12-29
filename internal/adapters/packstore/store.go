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
	lock, err := s.lock(ctx)
	if err != nil {
		return failure(ctx, err)
	}
	defer lock.Close()
	if w.override {
		err = w.check(ctx)
	} else {
		err = s.ensure(ctx, w.pin, true)
	}
	if err != nil {
		return failure(ctx, err)
	}
	for _, p := range pins {
		if err := s.ensure(ctx, p, false); err != nil {
			return failure(ctx, err)
		}
	}
	if ctx.Err() != nil {
		return domain.Fail(domain.Cancelled)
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
