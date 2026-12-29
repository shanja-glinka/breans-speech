package packstore

import (
	"context"
	"errors"
	"fmt"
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

// The persistent store lock protects names, quota decisions and launches.
// Never wait for a transfer while holding it.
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
			if err := s.reap(); err != nil {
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

func tryLock(path string, flags int) (*os.File, error) {
	f, err := writable(path, flags)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// A claim protects a pack's references or one object's temporary files.
// Only the store lock holder creates or unlinks claims. Waiters always
// retry by name, so none can acquire a lock on an unlinked inode.
func (s *Store) claim(ctx context.Context, path string) (*os.File, error) {
	for {
		lock, err := s.lock(ctx)
		if err != nil {
			return nil, err
		}
		f, err := tryLock(path+".lock", os.O_EXCL)
		lock.Close()
		if !errors.Is(err, os.ErrExist) {
			return f, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(domain.PackLockPoll):
		}
	}
}

// Launch copies cannot be live while we hold the store lock. Claims can,
// so probe them without waiting. A crash releases the flock and leaves
// the partial download available for the next installer.
func (s *Store) reap() error {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		path := filepath.Join(s.dir, entry.Name())
		if strings.HasSuffix(entry.Name(), ".lock") {
			f, err := tryLock(path, 0)
			if errors.Is(err, unix.EWOULDBLOCK) {
				continue
			}
			if err != nil {
				return err
			}
			f.Close()
			// Only network downloads can resume after the owner exits.
			if err := discard(strings.TrimSuffix(path, ".lock") + ".unpack"); err != nil {
				return err
			}
		} else if !strings.HasPrefix(entry.Name(), launchPrefix) || entry.IsDir() {
			continue
		}
		if err := discard(path); err != nil {
			return err
		}
	}
	return nil
}

// Reserve the final length before writing. A server ignoring Range may
// truncate the partial file, but the reservation still covers the full body.
func (s *Store) reserve(ctx context.Context, claim *os.File, tmp string, size, written int64) error {
	lock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer lock.Close()
	free, err := s.available()
	if err != nil {
		return err
	}
	if free < size-written {
		return domain.Fail(domain.DiskFull)
	}
	_, err = claim.WriteAt(fmt.Appendf(nil, "%s %d", filepath.Base(tmp), size), 0)
	return err
}

func (s *Store) publish(ctx context.Context, claim *os.File, tmp, path string) error {
	lock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return claim.Truncate(0)
}

// Account for each growing file once, including its unwritten suffix.
func (s *Store) available() (int64, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return 0, err
	}
	pending := make(map[string]int64)
	var used int64
	for _, e := range entries {
		info, err := e.Info()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			continue
		}
		if strings.HasSuffix(e.Name(), ".lock") {
			f, err := writable(filepath.Join(s.dir, e.Name()), 0)
			if err != nil {
				return 0, err
			}
			var tmp string
			var size int64
			_, err = fmt.Fscan(f, &tmp, &size)
			f.Close()
			if err != nil {
				return 0, err
			}
			pending[tmp] += size
			continue
		}
		pending[e.Name()] -= info.Size()
		used += info.Size()
	}
	var fs unix.Statfs_t
	if err := unix.Statfs(s.dir, &fs); err != nil {
		return 0, err
	}
	free := int64(fs.Bavail) * int64(fs.Bsize)
	if s.policy.DiskBytes != 0 {
		free = min(free, s.policy.DiskBytes-used)
	}
	for _, remaining := range pending {
		free -= max(0, remaining)
	}
	return max(0, free), nil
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
