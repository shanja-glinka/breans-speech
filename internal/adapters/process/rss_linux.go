package process

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// ResidentBytes reads the current resident set, including mapped pages.
func ResidentBytes(pid int) (int64, error) {
	if pid <= 0 {
		return 0, syscall.EINVAL
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/statm")
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(string(data))
	if len(fields) < 2 {
		return 0, syscall.EIO
	}
	pages, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		return 0, err
	}
	return pages * int64(os.Getpagesize()), nil
}
