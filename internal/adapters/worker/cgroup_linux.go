package worker

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// Use a private leaf in the current cgroup v2 delegation. Hosts without a
// writable memory controller still have the independent resident set guard.
type group struct {
	dir *os.File
}

func configure(attr *syscall.SysProcAttr, limit int64) group {
	data, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return group{}
	}
	for line := range strings.Lines(string(data)) {
		if path, ok := strings.CutPrefix(strings.TrimSpace(line), "0::/"); ok {
			parent := filepath.Join("/sys/fs/cgroup", filepath.Clean("/"+path))
			name, err := os.MkdirTemp(parent, "breans-")
			if err != nil {
				return group{}
			}
			dir, err := os.Open(name)
			if err != nil {
				os.Remove(name)
				return group{}
			}
			g := group{dir}
			if err := os.WriteFile(filepath.Join(name, "memory.max"), []byte(strconv.FormatInt(limit, 10)), 0); err != nil {
				g.close()
				return group{}
			}
			// CLONE_INTO_CGROUP applies the cap before the worker loads its model.
			attr.UseCgroupFD = true
			attr.CgroupFD = int(dir.Fd())
			return g
		}
	}
	return group{}
}

func (g group) exceeded() bool {
	if g.dir == nil {
		return false
	}
	data, _ := os.ReadFile(filepath.Join(g.dir.Name(), "memory.events"))
	for line := range strings.Lines(string(data)) {
		if count, ok := strings.CutPrefix(strings.TrimSpace(line), "oom_kill "); ok && count != "0" {
			return true
		}
	}
	return false
}

func (g group) close() {
	if g.dir != nil {
		g.dir.Close()
		os.Remove(g.dir.Name())
	}
}
