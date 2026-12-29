package results

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/shanja-glinka/breans-speech/internal/domain"
)

// Store holds results independently of the downloadable pack store.
type Store struct{ dir string }

// New restricts the result directory to the instance user.
func New(home string) (*Store, error) {
	dir := filepath.Join(home, "results")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, storageError(err)
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, domain.Fail(domain.PolicyDenied)
	}
	return &Store{dir}, nil
}

func storageError(err error) error {
	if errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EDQUOT) {
		return domain.Fail(domain.DiskFull)
	}
	if errors.Is(err, os.ErrNotExist) {
		return domain.Fail(domain.JobNotFound)
	}
	return domain.Fail(domain.ServiceUnavailable)
}

func valid(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil && id == strings.ToLower(id)
}

// Save replaces a result only after the entire private file reaches disk.
func (s *Store) Save(j domain.Job) error {
	if !valid(j.ID) || j.ExpiresAt == nil {
		return domain.Fail(domain.RequestInvalid)
	}
	data, err := json.Marshal(j)
	if err != nil || len(data) > domain.MaxResultBytes {
		return domain.Fail(domain.EngineFailed)
	}
	f, err := os.CreateTemp(s.dir, ".writing-")
	if err != nil {
		return storageError(err)
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(s.dir, j.ID))
	}
	if err != nil {
		return storageError(err)
	}
	return nil
}

// Fetch rejects non-IDs before constructing a path.
func (s *Store) Fetch(id string) (domain.Job, error) {
	var j domain.Job
	if !valid(id) {
		return j, domain.Fail(domain.JobNotFound)
	}
	f, err := os.OpenFile(filepath.Join(s.dir, id), os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if errors.Is(err, unix.ELOOP) {
		return j, domain.Fail(domain.JobNotFound)
	}
	if err != nil {
		return j, storageError(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return j, storageError(err)
	}
	if !info.Mode().IsRegular() {
		return j, domain.Fail(domain.JobNotFound)
	}
	data, err := io.ReadAll(io.LimitReader(f, domain.MaxResultBytes+1))
	if err != nil {
		return j, storageError(err)
	}
	if len(data) > domain.MaxResultBytes || json.Unmarshal(data, &j) != nil || j.ID != id || j.ExpiresAt == nil ||
		(j.State != domain.Succeeded && j.State != domain.Failed && j.State != domain.JobCancelled) {
		return domain.Job{}, domain.Fail(domain.JobNotFound)
	}
	if j.Transcript != nil {
		if !j.Transcript.Speech {
			j.Transcript.Reason = "no_speech"
		}
		if j.Transcript.Truncated {
			j.Transcript.LimitSource = j.Transcript.Limit.Source
		}
	}
	if j.Error != nil {
		j.Error = domain.Fail(j.Error.Code)
	}
	return j, nil
}

// Delete unlinks one subscription's result.
func (s *Store) Delete(id string) error {
	if !valid(id) {
		return domain.Fail(domain.JobNotFound)
	}
	if err := os.Remove(filepath.Join(s.dir, id)); err != nil {
		return storageError(err)
	}
	return nil
}

// Sweep removes stale files and finds the next deadline after a restart.
func (s *Store) Sweep(now time.Time) (time.Time, error) {
	var next time.Time
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return next, storageError(err)
	}
	for _, entry := range entries {
		id := entry.Name()
		if strings.HasPrefix(id, ".writing-") {
			info, err := entry.Info()
			if err != nil {
				if os.IsNotExist(err) {
					continue
				}
				return next, storageError(err)
			}
			deadline := info.ModTime().Add(domain.Retention)
			if now.Before(deadline) {
				if next.IsZero() || deadline.Before(next) {
					next = deadline
				}
				continue
			}
		} else if valid(id) {
			j, err := s.Fetch(id)
			if err != nil && domain.CodeOf(err) != domain.JobNotFound {
				return next, err
			}
			if err == nil && now.Before(*j.ExpiresAt) {
				if next.IsZero() || j.ExpiresAt.Before(next) {
					next = *j.ExpiresAt
				}
				continue
			}
		} else {
			continue
		}
		if err := os.Remove(filepath.Join(s.dir, id)); err != nil && !os.IsNotExist(err) {
			return next, storageError(err)
		}
	}
	return next, nil
}

// Pending counts published subscriptions, including those recovered after a crash.
// The application timer removes expired results independently of clients.
func (s *Store) Pending() (int, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return 0, storageError(err)
	}
	count := 0
	for _, entry := range entries {
		if valid(entry.Name()) {
			count++
		}
	}
	return count, nil
}
