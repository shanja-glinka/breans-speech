package packstore

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/shanja-glinka/breans-speech/internal/domain"
	"golang.org/x/sys/unix"
)

func failure(ctx context.Context, err error) error {
	var known *domain.Error
	switch {
	case ctx.Err() != nil:
		return domain.Fail(domain.Cancelled)
	case err == nil:
		return nil
	case errors.Is(err, unix.ENOSPC), errors.Is(err, unix.EDQUOT):
		return domain.Fail(domain.DiskFull)
	case errors.As(err, &known):
		return known
	default:
		return domain.Fail(domain.DownloadFailed)
	}
}

// A partial download may outlive the process that created it. Never follow
// links, write to another name's inode or wait for a pipe when reopening it.
func writable(path string, flags int) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|unix.O_NONBLOCK|unix.O_NOFOLLOW|flags, 0600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || hasLinks(f) {
		f.Close()
		return nil, domain.Fail(domain.PackCorrupt)
	}
	return f, nil
}

func (s *Store) private() error {
	info, err := os.Lstat(s.dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return domain.Fail(domain.PolicyDenied)
	}
	return nil
}

// One persistent lock inode serialises quota accounting, downloads and
// reference checks across processes. Readers see the completion marker last.
func (s *Store) lock(ctx context.Context) (*os.File, error) {
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return nil, err
	}
	if err := s.private(); err != nil {
		return nil, err
	}
	f, err := writable(filepath.Join(s.dir, "lock"), 0)
	if err != nil {
		return nil, err
	}
	for ctx.Err() == nil {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			if err := s.reapLaunches(); err != nil {
				f.Close()
				return nil, err
			}
			return f, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EINTR) {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(domain.PackLockPoll):
		}
	}
	f.Close()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, err
}

// Every launcher holds the same lock through its callback and unlink, so
// any remaining copies belong to processes that exited during startup.
func (s *Store) reapLaunches() error {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), launchPrefix) && !entry.IsDir() {
			if err := discard(filepath.Join(s.dir, entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) available() (int64, error) {
	var fs unix.Statfs_t
	if err := unix.Statfs(s.dir, &fs); err != nil {
		return 0, err
	}
	free := int64(fs.Bavail) * int64(fs.Bsize)
	left := s.policy.DiskBytes
	if left == 0 {
		return max(free, 0), nil
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return 0, err
	}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			return 0, err
		}
		if info.Mode().IsRegular() {
			left -= info.Size()
			if left <= 0 {
				return 0, nil
			}
		}
	}
	return max(0, min(left, free)), nil
}

type cancellable struct {
	ctx context.Context
	r   io.Reader
}

// Read checks cancellation between local disk or decompression blocks.
func (c cancellable) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// Probe past the limit without ever writing the extra byte.
func copyBounded(ctx context.Context, w io.Writer, r io.Reader, limit int64) (int64, error) {
	reader := cancellable{ctx, r}
	n, err := io.Copy(w, io.LimitReader(reader, limit))
	if err != nil || n < limit {
		return n, err
	}
	var probe [1]byte
	if _, err = io.ReadFull(reader, probe[:]); err == io.EOF {
		return n, nil
	}
	if err != nil {
		return n, err
	}
	return n, domain.Fail(domain.PackCorrupt)
}

func discard(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func hasLinks(f *os.File) bool {
	var st unix.Stat_t
	return unix.Fstat(int(f.Fd()), &st) != nil || st.Nlink != 1
}
