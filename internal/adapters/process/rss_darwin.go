package process

import (
	"unsafe"

	"golang.org/x/sys/unix"
)

// ResidentBytes reads the current resident set, including mapped pages.
func ResidentBytes(pid int) (int64, error) {
	if pid <= 0 {
		return 0, unix.EINVAL
	}
	// Darwin sys/proc_info.h defines proc_taskinfo as six uint64 fields
	// followed by twelve int32 fields. Only pti_resident_size is needed.
	const pidInfo, taskInfo = 2, 4
	var info struct {
		Virtual, Resident uint64
		Times             [4]uint64
		Counters          [12]int32
	}
	n, _, errno := unix.Syscall6(unix.SYS_PROC_INFO, pidInfo, uintptr(pid), taskInfo, 0, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if errno != 0 {
		return 0, errno
	}
	if n != unsafe.Sizeof(info) {
		return 0, unix.EIO
	}
	return int64(info.Resident), nil
}
