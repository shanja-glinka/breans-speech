package instance

import "golang.org/x/sys/unix"

func peer(fd, uid int) bool {
	c, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	return err == nil && int(c.Uid) == uid
}
