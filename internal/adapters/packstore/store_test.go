package packstore

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/shanja-glinka/breans-speech/internal/domain"
	"golang.org/x/sys/unix"
)

var testKey = domain.Key{Model: "speech", Variant: "small"}

func requireCode(t *testing.T, err error, want domain.Code) {
	t.Helper()
	if got := domain.CodeOf(err); got != want {
		t.Fatalf("got %q (%v), want %q", got, err, want)
	}
}

func fixture(t *testing.T, body, encoding string, handler http.HandlerFunc) *Store {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	path := filepath.Join(t.TempDir(), "worker")
	if err := os.WriteFile(path, []byte("worker"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BREANS_SPEECH_ENGINE_TEST_WORKER", path)
	pin := domain.File{
		URL: server.URL, Asset: "model", Bytes: int64(len(body)), Encoding: encoding,
		SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(body))),
	}
	model := domain.Model{ID: testKey.Model, Engine: "test-worker", Variants: []domain.Variant{{ID: testKey.Variant, Files: []domain.File{pin}}}}
	s := New(t.TempDir(), domain.Catalogue{Models: []domain.Model{model}}, domain.Policy{Downloads: true, AllowOverride: true})
	s.client.Transport = server.Client().Transport
	return s
}

func TestInterruptedDownload(t *testing.T) {
	const body = "some bytes"
	for _, ignore := range []bool{false, true} {
		t.Run(fmt.Sprint("ignoreRange=", ignore), func(t *testing.T) {
			var hits atomic.Int32
			s := fixture(t, body, "", func(w http.ResponseWriter, r *http.Request) {
				if hits.Add(1) == 1 {
					w.Header().Set("Content-Length", fmt.Sprint(len(body)))
					fmt.Fprint(w, "some")
					return
				}
				if got := r.Header.Get("Range"); got != "bytes=4-" {
					t.Errorf("Range %q", got)
				}
				if ignore {
					fmt.Fprint(w, body)
					return
				}
				w.Header().Set("Content-Range", "bytes 4-9/10")
				w.WriteHeader(http.StatusPartialContent)
				fmt.Fprint(w, " bytes")
			})
			s.policy.DiskBytes = int64(len(body))
			ctx := t.Context()
			requireCode(t, s.Install(ctx, testKey), domain.DownloadFailed)
			_, err := inspect(ctx, s, testKey)
			requireCode(t, err, domain.ModelNotInstalled)
			requireCode(t, s.Install(ctx, testKey), "")
			s.policy.DiskBytes += s.workers["test-worker"].pin.Bytes
			a, err := inspect(ctx, s, testKey)
			requireCode(t, err, "")
			data, err := os.ReadFile(a.Files["model"])
			if err != nil || string(data) != body {
				t.Fatalf("resume got %q, %v", data, err)
			}
		})
	}
}

func TestConcurrentInstall(t *testing.T) {
	var hits, shared atomic.Int32
	start, release := make(chan struct{}), make(chan struct{})
	s := fixture(t, "model", "", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/shared" {
			shared.Add(1)
			fmt.Fprint(w, "shared")
			return
		}
		if hits.Add(1) == 1 {
			close(start)
		}
		<-release
		fmt.Fprint(w, "model")
	})
	m := &s.cat.Models[0]
	m.SharedFiles = []domain.File{testPin(m.Variants[0].Files[0].URL+"/shared", "shared", "shared")}
	other := New(filepath.Dir(s.dir), s.cat, s.policy)
	other.client.Transport = s.client.Transport
	results := make(chan error, 2)
	go func() { results <- s.Install(t.Context(), testKey) }()
	select {
	case <-start:
	case err := <-results:
		close(release)
		t.Fatalf("install did not start: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	requireCode(t, other.Install(ctx, testKey), domain.Cancelled)
	go func() { results <- other.Install(t.Context(), testKey) }()
	close(release)
	for range 2 {
		requireCode(t, <-results, "")
	}
	if hits.Load() != 1 || shared.Load() != 1 {
		t.Fatalf("download counts: model=%d shared=%d", hits.Load(), shared.Load())
	}
}

func TestIntegrityAndRemoval(t *testing.T) {
	s := fixture(t, "weights", "", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/worker" {
			fmt.Fprint(w, "engine")
			return
		}
		fmt.Fprint(w, "weights")
	})
	model := &s.cat.Models[0]
	model.SharedFiles = model.Variants[0].Files
	model.Variants = []domain.Variant{{ID: testKey.Variant}, {ID: "large"}}
	second := domain.Key{Model: testKey.Model, Variant: "large"}
	s.cat.Engines = []domain.Engine{{
		Name: model.Engine, Platform: runtime.GOOS + "/" + runtime.GOARCH, Protocol: 1,
		File: domain.File{Bytes: int64(len("engine")), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("engine"))), URL: model.SharedFiles[0].URL + "/worker"},
	}}
	pinned := New(filepath.Dir(s.dir), s.cat, domain.Policy{Downloads: true})
	pinned.client.Transport = s.client.Transport
	ctx := t.Context()
	requireCode(t, pinned.Install(ctx, testKey), "")
	requireCode(t, pinned.Install(ctx, second), "")
	requireCode(t, pinned.Remove(ctx, testKey), "")
	ready, err := pinned.Installed(ctx)
	requireCode(t, err, "")
	if ready[testKey] || !ready[second] {
		t.Fatalf("wrong installed set %v", ready)
	}
	original := pinned.workers[model.Engine].path
	var staged, weights string
	err = pinned.WithAssets(ctx, second, func(a domain.Assets) error {
		staged, weights = a.Executable, a.Files["model"]
		if !filepath.IsAbs(staged) || staged == original {
			t.Fatalf("unsafe launch path %q", staged)
		}
		if err := os.WriteFile(original, []byte("forged"), 0700); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(staged)
		if err != nil || string(data) != "engine" {
			t.Fatalf("worker changed during launch: %q, %v", data, err)
		}
		info, err := os.Stat(staged)
		if err != nil || info.Mode().Perm() != 0500 {
			t.Fatalf("unexpected worker mode: %v %v", info, err)
		}
		return domain.Fail(domain.EngineFailed)
	})
	requireCode(t, err, domain.EngineFailed)
	if _, err := os.Stat(staged); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staged worker remained: %v", err)
	}
	err = pinned.WithAssets(ctx, second, func(domain.Assets) error {
		t.Fatal("forged worker reached launcher")
		return nil
	})
	requireCode(t, err, domain.PackCorrupt)
	requireCode(t, pinned.Remove(ctx, second), "")
	for _, path := range []string{weights, original} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unused object remained: %v", err)
		}
	}
}

func TestPolicyAndOverride(t *testing.T) {
	var hits atomic.Int32
	s := fixture(t, "weights", "", func(w http.ResponseWriter, _ *http.Request) { hits.Add(1); fmt.Fprint(w, "weights") })
	ctx := t.Context()
	noWorker := New(filepath.Dir(s.dir), s.cat, domain.Policy{Downloads: true})
	requireCode(t, noWorker.Install(ctx, testKey), domain.ModelNotInstalled)
	s.policy.Downloads = false
	requireCode(t, s.Install(ctx, testKey), domain.PolicyDenied)
	s.policy.Downloads = true
	s.policy.DiskBytes = 1
	requireCode(t, s.Install(ctx, testKey), domain.DiskFull)
	if hits.Load() != 0 {
		t.Fatal("download started despite policy or quota")
	}
	s.policy.DiskBytes = 0
	requireCode(t, s.Install(ctx, testKey), "")
	_, err := inspect(ctx, s, testKey)
	requireCode(t, err, "")
	if err := os.WriteFile(s.workers["test-worker"].path, []byte("forged"), 0700); err != nil {
		t.Fatal(err)
	}
	_, err = inspect(ctx, s, testKey)
	requireCode(t, err, domain.PackCorrupt)
}

func TestCorruptDownload(t *testing.T) {
	for _, body := range []string{"wrong", "too long"} {
		t.Run(body, func(t *testing.T) {
			s := fixture(t, "valid", "", func(w http.ResponseWriter, _ *http.Request) {
				w.(http.Flusher).Flush()
				fmt.Fprint(w, body)
			})
			requireCode(t, s.Install(t.Context(), testKey), domain.PackCorrupt)
			entries, err := os.ReadDir(s.dir)
			if err != nil || len(entries) != 1 || entries[0].Name() != "lock" {
				t.Fatalf("corrupt files left %v, %v", entries, err)
			}
		})
	}
}

func TestGzip(t *testing.T) {
	var buf bytes.Buffer
	weights := strings.Repeat("model", 100)
	writer := gzip.NewWriter(&buf)
	if _, err := writer.Write([]byte(weights)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	body := buf.String()
	s := fixture(t, body, "gzip", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("automatic decompression enabled")
		}
		fmt.Fprint(w, body)
	})
	s.policy.DiskBytes = int64(len(body) + len(weights) - 1)
	ctx := t.Context()
	requireCode(t, s.Install(ctx, testKey), domain.DiskFull)
	s.policy.DiskBytes++
	requireCode(t, s.Install(ctx, testKey), "")
	s.policy.DiskBytes += s.workers["test-worker"].pin.Bytes
	a, err := inspect(ctx, s, testKey)
	requireCode(t, err, "")
	data, err := os.ReadFile(a.Files["model"])
	if err != nil || string(data) != weights {
		t.Fatalf("unpack failed: %v", err)
	}
	bad := fixture(t, "bad gzip", "gzip", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "bad gzip") })
	requireCode(t, bad.Install(ctx, testKey), domain.PackCorrupt)
}

func TestRejectInsecureURL(t *testing.T) {
	s := fixture(t, "model", "", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://example.invalid/", http.StatusFound)
	})
	requireCode(t, s.Install(t.Context(), testKey), domain.DownloadFailed)
	s.cat.Models[0].Variants[0].Files[0].URL = "http://example.invalid/"
	requireCode(t, s.Install(t.Context(), testKey), domain.PolicyDenied)
}

func inspect(ctx context.Context, s *Store, key domain.Key) (domain.Assets, error) {
	var assets domain.Assets
	err := s.WithAssets(ctx, key, func(a domain.Assets) error {
		assets.Files = a.Files
		return nil
	})
	return assets, err
}

func TestRedirectFollowsOnlyTheStorageOfTheOrigin(t *testing.T) {
	const release = "https://github.com/owner/project/releases/download/v1/worker"
	const model = "https://huggingface.co/owner/model/resolve/main/model.bin"
	for _, tc := range []struct {
		from, to string
		allowed  bool
	}{
		{release, "https://release-assets.githubusercontent.com/file?sig=1", true},
		{model, "https://cas-bridge.xethub.hf.co/file?sig=1", true},
		{release, "https://cas-bridge.xethub.hf.co/file", false},
		{release, "https://githubusercontent.com.example.org/file", false},
		{release, "https://release-assets.githubusercontent.com:8443/file", false},
		{release, "http://release-assets.githubusercontent.com/file", false},
	} {
		from, err := http.NewRequest(http.MethodGet, tc.from, nil)
		if err != nil {
			t.Fatal(err)
		}
		to, err := http.NewRequest(http.MethodGet, tc.to, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := redirect(to, []*http.Request{from}) == nil; got != tc.allowed {
			t.Errorf("%s to %s: allowed %v, want %v", tc.from, tc.to, got, tc.allowed)
		}
	}
}

func TestLaunchQuotaAndRecovery(t *testing.T) {
	const weights = "model"
	s := fixture(t, weights, "", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, weights) })
	ctx := t.Context()
	s.policy.DiskBytes = int64(len(weights))
	requireCode(t, s.Install(ctx, testKey), "")
	err := s.WithAssets(ctx, testKey, func(domain.Assets) error {
		t.Fatal("launched without space for the executable")
		return nil
	})
	requireCode(t, err, domain.DiskFull)
	s.policy.DiskBytes += s.workers["test-worker"].pin.Bytes
	orphan := filepath.Join(s.dir, launchPrefix+"abandoned")
	for _, op := range []string{"launch", "install", "remove"} {
		if err := os.WriteFile(orphan, []byte("abandoned"), 0500); err != nil {
			t.Fatal(err)
		}
		switch op {
		case "launch":
			err = s.WithAssets(ctx, testKey, func(a domain.Assets) error {
				other, err := os.Open(filepath.Join(s.dir, "lock"))
				if err != nil {
					t.Fatal(err)
				}
				defer other.Close()
				if err := unix.Flock(int(other.Fd()), unix.LOCK_EX|unix.LOCK_NB); !errors.Is(err, unix.EWOULDBLOCK) {
					t.Fatalf("active launch unprotected: %v", err)
				}
				free, err := s.available()
				if err != nil || free != 0 {
					t.Fatalf("expected exact quota during launch: %d %v", free, err)
				}
				return nil
			})
		case "install":
			err = s.Install(ctx, testKey)
		case "remove":
			err = s.Remove(ctx, testKey)
		}
		requireCode(t, err, "")
		if _, err := os.Stat(orphan); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s left an abandoned copy: %v", op, err)
		}
	}
}
