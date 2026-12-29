package settings

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/shanja-glinka/breans-speech/internal/domain"
	"golang.org/x/sys/unix"
)

type files struct {
	policy, settings []byte
	digest           [sha256.Size]byte
}

// Fingerprint detects edits even when an editor restores the original timestamp.
func Fingerprint(home string) ([sha256.Size]byte, error) {
	f, err := snapshot(home)
	return f.digest, err
}

// Hash the same bytes we decode so a concurrent replacement cannot mark stale settings current.
func snapshot(home string) (files, error) {
	var f files
	h := sha256.New()
	for _, entry := range []struct {
		name string
		data *[]byte
	}{
		{"policy.toml", &f.policy}, {"settings.toml", &f.settings},
	} {
		data, stamp, err := readFile(filepath.Join(home, entry.name))
		if err != nil {
			return files{}, err
		}
		*entry.data = data
		_, _ = fmt.Fprintf(h, "%s %t %d %x\n", entry.name, data != nil, stamp, sha256.Sum256(data))
	}
	copy(f.digest[:], h.Sum(nil))
	return f, nil
}

func readFile(path string) ([]byte, int64, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		// A dangling policy link must not silently enable defaults.
		if _, e := os.Lstat(path); errors.Is(e, os.ErrNotExist) {
			return nil, 0, nil
		}
	}
	invalid := domain.Fail(domain.SettingInvalid)
	if err != nil {
		return nil, 0, invalid
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > domain.ConfigBytes {
		return nil, 0, invalid
	}
	data, err := io.ReadAll(io.LimitReader(f, domain.ConfigBytes+1))
	if err != nil || len(data) > domain.ConfigBytes {
		return nil, 0, invalid
	}
	return data, info.ModTime().UnixNano(), nil
}
