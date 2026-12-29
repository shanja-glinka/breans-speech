package packstore

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/shanja-glinka/breans-speech/internal/domain"
)

var largeKey = domain.Key{Model: testKey.Model, Variant: "large"}

func testPin(url, asset, body string) domain.File {
	return domain.File{URL: url, Asset: asset, Bytes: int64(len(body)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(body)))}
}

// The server never finishes the large response until the test lets it.
// Both variants need the same shared object before their own weights.
func blockedInstall(t *testing.T, quota int64, installed ...domain.Key) (*Store, func()) {
	t.Helper()
	started, release := make(chan struct{}), make(chan struct{})
	s := fixture(t, "small", "", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/large":
			close(started)
			<-release
			fmt.Fprint(w, "large weights")
		case "/shared":
			fmt.Fprint(w, "shared")
		default:
			fmt.Fprint(w, "small")
		}
	})
	m := &s.cat.Models[0]
	url := m.Variants[0].Files[0].URL
	m.SharedFiles = []domain.File{testPin(url+"/shared", "shared", "shared")}
	m.Variants = append(m.Variants, domain.Variant{ID: largeKey.Variant, Files: []domain.File{testPin(url+"/large", "model", "large weights")}})
	s.policy.DiskBytes = quota
	for _, key := range installed {
		requireCode(t, s.Install(t.Context(), key), "")
	}
	other := New(filepath.Dir(s.dir), s.cat, s.policy)
	other.client.Transport = s.client.Transport
	done := make(chan error, 1)
	go func() { done <- other.Install(t.Context(), largeKey) }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("large install stopped before transfer: %v", err)
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("large download did not start")
	}
	finish := sync.OnceValue(func() error {
		close(release)
		return <-done
	})
	t.Cleanup(func() { _ = finish() })
	return s, func() { requireCode(t, finish(), "") }
}

func TestLaunchDuringDownload(t *testing.T) {
	s, finish := blockedInstall(t, 0, testKey)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	ready, err := s.Installed(ctx)
	requireCode(t, err, "")
	if !ready[testKey] || ready[largeKey] {
		t.Fatalf("wrong installed set during download: %v", ready)
	}
	_, err = inspect(ctx, s, testKey)
	requireCode(t, err, "")
	finish()
	ready, err = s.Installed(ctx)
	requireCode(t, err, "")
	if !ready[largeKey] {
		t.Fatal("completed install not visible")
	}
}

func TestInstallDuringDownload(t *testing.T) {
	s, finish := blockedInstall(t, 0)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	requireCode(t, s.Install(ctx, testKey), "")
	_, err := inspect(ctx, s, testKey)
	requireCode(t, err, "")
	finish()
}

func TestObjectLockAcrossProcesses(t *testing.T) {
	const home = "BREANS_TEST_PACK_HOME"
	if dir := os.Getenv(home); dir != "" {
		// Different pack, same digest. This process must wait for the owner
		// without starting its own request or writing to the partial file.
		s := fixture(t, "large weights", "", func(http.ResponseWriter, *http.Request) {
			t.Error("second process downloaded an in-flight object")
		})
		s.dir = dir
		ctx, cancel := context.WithTimeout(t.Context(), 3*domain.PackLockPoll)
		defer cancel()
		requireCode(t, s.Install(ctx, testKey), domain.Cancelled)
		return
	}
	s, finish := blockedInstall(t, 0)
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestObjectLockAcrossProcesses$")
	cmd.Env = append(os.Environ(), home+"="+s.dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("competing process: %v\n%s", err, out)
	}
	finish()
}

func TestRemoveDuringDownload(t *testing.T) {
	s, finish := blockedInstall(t, 0)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	requireCode(t, s.Remove(ctx, largeKey), "")
	finish()
	a, err := inspect(ctx, s, largeKey)
	requireCode(t, err, "")
	for asset, want := range map[string]string{"shared": "shared", "model": "large weights"} {
		if got, err := os.ReadFile(a.Files[asset]); err != nil || string(got) != want {
			t.Fatalf("%s after concurrent removal: %q, %v", asset, got, err)
		}
	}
}

func TestAbandonedTransfer(t *testing.T) {
	s := fixture(t, "weights", "", func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Range"); got != "bytes=3-" {
			t.Errorf("lost partial download: Range %q", got)
		}
		w.Header().Set("Content-Range", "bytes 3-6/7")
		w.WriteHeader(http.StatusPartialContent)
		fmt.Fprint(w, "ghts")
	})
	s.policy.DiskBytes = int64(len("weights"))
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	path := s.path(s.cat.Models[0].Variants[0].Files[0])
	pack, err := s.claim(ctx, s.marker(testKey))
	requireCode(t, err, "")
	object, err := s.claim(ctx, path)
	requireCode(t, err, "")
	requireCode(t, s.reserve(ctx, object, path+".part", s.policy.DiskBytes, 0), "")
	if err := os.WriteFile(path+".part", []byte("wei"), 0600); err != nil {
		t.Fatal(err)
	}
	// A process exit releases both flocks without publishing or clearing
	// the reservation. Only the partial file should count on restart.
	object.Close()
	pack.Close()
	requireCode(t, s.Install(ctx, testKey), "")
}

func TestConcurrentQuota(t *testing.T) {
	const total = int64(len("shared") + len("large weights") + len("small"))
	for _, quota := range []int64{total - 1, total} {
		t.Run(fmt.Sprint(quota), func(t *testing.T) {
			s, finish := blockedInstall(t, quota)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			want := domain.Code("")
			if quota < total {
				want = domain.DiskFull
			}
			requireCode(t, s.Install(ctx, testKey), want)
			finish()
			requireCode(t, s.Install(ctx, testKey), want)
		})
	}
}
