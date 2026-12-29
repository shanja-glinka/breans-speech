package instance

import "golang.org/x/sys/unix"

func peer(fd, uid int) bool {
	c, err := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	return err == nil && int(c.Uid) == uid
}
