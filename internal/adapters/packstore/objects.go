package packstore

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/shanja-glinka/breans-speech/internal/domain"
)

func (s *Store) path(pin domain.File) string {
	return filepath.Join(s.dir, pin.SHA256)
}

func digest(ctx context.Context, path string, limit int64) (string, int64, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", 0, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > limit {
		return "", 0, domain.Fail(domain.PackCorrupt)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := copyBounded(ctx, h, f, limit)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

func verify(ctx context.Context, path string, pin domain.File) error {
	sum, n, err := digest(ctx, path, pin.Bytes)
	if err != nil {
		return err
	}
	if n != pin.Bytes || sum != pin.SHA256 {
		return domain.Fail(domain.PackCorrupt)
	}
	return nil
}

func (s *Store) ensure(ctx context.Context, pin domain.File, executable bool) error {
	path := s.path(pin)
	wire := path
	if pin.Encoding == "gzip" {
		wire += ".gz"
	}
	if err := verify(ctx, wire, pin); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := s.download(ctx, pin, wire+".part"); err != nil {
			return err
		}
		if executable {
			if err := os.Chmod(wire+".part", 0700); err != nil {
				return err
			}
		}
		if err := os.Rename(wire+".part", wire); err != nil {
			return err
		}
	}
	if pin.Encoding == "gzip" {
		return s.unpack(ctx, path)
	}
	if executable {
		return checkExecutable(path)
	}
	return nil
}

// Retain the pinned archive so a later variant sharing this object can
// authenticate the installed bytes without trusting a local checksum file.
func (s *Store) unpack(ctx context.Context, path string) error {
	f, err := os.Open(path + ".gz")
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return domain.Fail(domain.PackCorrupt)
	}
	defer gz.Close()
	sum, _, err := digest(ctx, path, domain.PackExpansionBytes)
	if err == nil {
		hash := sha256.New()
		if _, err := copyBounded(ctx, hash, gz, domain.PackExpansionBytes); err != nil || hex.EncodeToString(hash.Sum(nil)) != sum {
			return domain.Fail(domain.PackCorrupt)
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	tmp := path + ".unpack"
	if err := discard(tmp); err != nil {
		return err
	}
	free, err := s.available()
	if err != nil {
		return err
	}
	out, err := writable(tmp, os.O_EXCL)
	if err != nil {
		return err
	}
	defer discard(tmp)
	err = extract(ctx, out, gz, free)
	closeErr := out.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp, path)
}

func extract(ctx context.Context, out *os.File, gz io.Reader, free int64) error {
	bound := min(domain.PackExpansionBytes, free)
	n, err := copyBounded(ctx, out, gz, bound)
	if err != nil {
		if domain.CodeOf(err) == domain.PackCorrupt && free < domain.PackExpansionBytes {
			return domain.Fail(domain.DiskFull)
		}
		var writeErr *os.PathError
		if errors.As(err, &writeErr) {
			return err
		}
		return domain.Fail(domain.PackCorrupt)
	}
	if n == 0 {
		return domain.Fail(domain.PackCorrupt)
	}
	return out.Sync()
}
