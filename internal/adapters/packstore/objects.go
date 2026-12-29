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
	claim, err := s.claim(ctx, path)
	if err != nil {
		return err
	}
	defer claim.Close()
	wire := path
	if pin.Encoding == "gzip" {
		wire += ".gz"
	}
	if err := verify(ctx, wire, pin); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := s.download(ctx, pin, wire+".part", claim); err != nil {
			return err
		}
		if executable {
			if err := os.Chmod(wire+".part", 0700); err != nil {
				return err
			}
		}
		if err := s.publish(ctx, claim, wire+".part", wire); err != nil {
			return err
		}
	}
	if pin.Encoding == "gzip" {
		return s.unpack(ctx, path, claim)
	}
	if executable {
		return checkExecutable(path)
	}
	return nil
}

// Retain the pinned archive so a later variant sharing this object can
// authenticate the installed bytes without trusting a local checksum file.
func (s *Store) unpack(ctx context.Context, path string, claim *os.File) error {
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
	if !errors.Is(err, os.ErrNotExist) || claim == nil {
		return err
	}
	// The catalogue pins only the archive. Count a bounded expansion before
	// reserving space so other packs can still use the remaining quota.
	size, err := copyBounded(ctx, io.Discard, gz, domain.PackExpansionBytes)
	if err != nil || size == 0 {
		return domain.Fail(domain.PackCorrupt)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := gz.Reset(f); err != nil {
		return domain.Fail(domain.PackCorrupt)
	}
	tmp := path + ".unpack"
	if err := discard(tmp); err != nil {
		return err
	}
	out, err := writable(tmp, os.O_EXCL)
	if err != nil {
		return err
	}
	defer discard(tmp)
	if err = s.reserve(ctx, claim, tmp, size, 0); err == nil {
		err = extract(ctx, out, gz, size)
	}
	closeErr := out.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return s.publish(ctx, claim, tmp, path)
}

func extract(ctx context.Context, out *os.File, gz io.Reader, size int64) error {
	n, err := copyBounded(ctx, out, gz, size)
	if err != nil {
		var writeErr *os.PathError
		if errors.As(err, &writeErr) {
			return err
		}
		return domain.Fail(domain.PackCorrupt)
	}
	if n != size {
		return domain.Fail(domain.PackCorrupt)
	}
	return out.Sync()
}
