package instance

import (
	"crypto/sha256"
	"fmt"
	"net"
	"os"
	"path/filepath"

	"github.com/shanja-glinka/breans-speech/internal/domain"
	"golang.org/x/sys/unix"
)

// Home resolves the explicit option before the instance environment.
func Home(home string) (string, error) {
	if home == "" {
		home = os.Getenv("BREANS_SPEECH_HOME")
	}
	if home == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return "", domain.Fail(domain.SettingInvalid)
		}
		home = filepath.Join(base, "breans-speech")
	}
	if !filepath.IsAbs(home) {
		return "", domain.Fail(domain.SettingInvalid)
	}
	return filepath.Clean(home), nil
}

func private(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return domain.Fail(domain.ServiceUnavailable)
	}
	var info unix.Stat_t
	if unix.Lstat(dir, &info) != nil || info.Mode&unix.S_IFMT != unix.S_IFDIR || info.Mode&0777 != 0700 || int(info.Uid) != os.Geteuid() {
		return domain.Fail(domain.PolicyDenied)
	}
	return nil
}

// Socket uses a private short directory when the canonical home exceeds sun_path.
func Socket(home string) (string, error) { return socket(home, "/tmp") }

func socket(home, root string) (string, error) {
	if err := private(home); err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(home)
	if err != nil {
		return "", domain.Fail(domain.ServiceUnavailable)
	}
	path := filepath.Join(real, "service.sock")
	if len(path) <= domain.SocketBytes {
		return path, nil
	}
	hash := sha256.Sum256([]byte(real))
	dir := filepath.Join(root, fmt.Sprintf("bs-%d-%x", os.Geteuid(), hash[:12]))
	if err := private(dir); err != nil {
		return "", err
	}
	return filepath.Join(dir, "s"), nil
}

// Lock holds a persistent inode so a stale name never implies ownership.
func Lock(home, name string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(home, name), os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if unix.Fstat(int(f.Fd()), &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || int(st.Uid) != os.Geteuid() || st.Nlink != 1 {
		f.Close()
		return nil, domain.Fail(domain.PolicyDenied)
	}
	if err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// SameUser verifies the connected user independently of pathname permissions.
func SameUser(conn *net.UnixConn) bool {
	raw, err := conn.SyscallConn()
	if err != nil {
		return false
	}
	ok := false
	err = raw.Control(func(fd uintptr) { ok = peer(int(fd), os.Geteuid()) })
	return err == nil && ok
}
