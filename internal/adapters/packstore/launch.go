package packstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/shanja-glinka/breans-speech/internal/domain"
	"golang.org/x/sys/unix"
)

const launchPrefix = ".launch-"

// A catalogue file or development binary can be replaced while the supervisor
// prepares its command. Only the exact bytes hashed here become executable.
func (s *Store) stage(ctx context.Context, w worker) (string, error) {
	if w.path == "" {
		return "", domain.Fail(domain.ModelNotInstalled)
	}
	src, err := os.OpenFile(w.path, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if errors.Is(err, unix.ELOOP) {
		return "", domain.Fail(domain.PackCorrupt)
	}
	if err != nil {
		return "", err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || info.Size() != w.pin.Bytes {
		return "", domain.Fail(domain.PackCorrupt)
	}
	free, err := s.available()
	if err != nil {
		return "", err
	}
	if free < w.pin.Bytes {
		return "", domain.Fail(domain.DiskFull)
	}
	dir, err := filepath.Abs(s.dir)
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, launchPrefix)
	if err != nil {
		return "", err
	}
	err = copyWorker(ctx, tmp, src, w.pin)
	closeErr := tmp.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	return tmp.Name(), nil
}

func copyWorker(ctx context.Context, tmp, src *os.File, pin domain.File) error {
	sum := sha256.New()
	n, err := copyBounded(ctx, io.MultiWriter(tmp, sum), src, pin.Bytes)
	if err != nil {
		return err
	}
	if n != pin.Bytes || hex.EncodeToString(sum.Sum(nil)) != pin.SHA256 {
		return domain.Fail(domain.PackCorrupt)
	}
	return tmp.Chmod(0500)
}
