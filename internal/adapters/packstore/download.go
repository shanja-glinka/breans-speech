package packstore

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/shanja-glinka/breans-speech/internal/domain"
)

// storages names the hosts to which a catalogue origin hands its files over with signed addresses.
var storages = map[string][]string{
	"huggingface.co": {".hf.co", ".huggingface.co"},
	"github.com":     {".githubusercontent.com"},
}

func secure(u *url.URL) bool {
	return u.Scheme == "https" && u.Hostname() != "" && u.User == nil
}

func redirect(req *http.Request, via []*http.Request) error {
	if !secure(req.URL) || len(via) >= domain.PackRedirects {
		return domain.Fail(domain.DownloadFailed)
	}
	origin := via[0].URL
	if req.URL.Host == origin.Host {
		return nil
	}
	if req.URL.Port() == "" {
		for _, storage := range storages[origin.Host] {
			if strings.HasSuffix(req.URL.Hostname(), storage) {
				return nil
			}
		}
	}
	return domain.Fail(domain.DownloadFailed)
}

func (s *Store) download(ctx context.Context, pin domain.File, path string, claim *os.File) error {
	if !s.policy.Downloads {
		return domain.Fail(domain.PolicyDenied)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pin.URL, nil)
	if err != nil || !secure(req.URL) {
		return domain.Fail(domain.PolicyDenied)
	}
	// HTTP content decoding would change both the pinned digest and range offsets.
	req.Header.Set("Accept-Encoding", "identity")
	f, err := writable(path, 0)
	if err != nil {
		return err
	}
	err = s.resume(ctx, f, req, pin.Bytes, claim)
	closeErr := f.Close()
	if err != nil {
		if domain.CodeOf(err) == domain.PackCorrupt {
			discard(path)
		}
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	err = verify(ctx, path, pin)
	if domain.CodeOf(err) == domain.PackCorrupt {
		discard(path)
	}
	return err
}

func (s *Store) resume(ctx context.Context, f *os.File, req *http.Request, size int64, claim *os.File) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	start := info.Size()
	if start > size {
		return domain.Fail(domain.PackCorrupt)
	}
	if start == size {
		return nil
	}
	if err := s.reserve(ctx, claim, f.Name(), size, start); err != nil {
		return err
	}
	if start != 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", start))
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusPartialContent:
		want := fmt.Sprintf("bytes %d-%d/%d", start, size-1, size)
		if resp.Header.Get("Content-Range") != want {
			return domain.Fail(domain.DownloadFailed)
		}
	case http.StatusOK:
		// Keep the quota scan and statfs on the same side of a shrink
		// when the server ignores Range.
		if start != 0 {
			lock, err := s.lock(ctx)
			if err != nil {
				return err
			}
			err = f.Truncate(0)
			lock.Close()
			if err != nil {
				return err
			}
			start = 0
		}
	default:
		return domain.Fail(domain.DownloadFailed)
	}
	if resp.ContentLength > size-start {
		return domain.Fail(domain.PackCorrupt)
	}
	if _, err = f.Seek(start, 0); err != nil {
		return err
	}
	n, err := copyBounded(ctx, f, resp.Body, size-start)
	if err != nil {
		return err
	}
	if n != size-start {
		return domain.Fail(domain.DownloadFailed)
	}
	return f.Sync()
}
