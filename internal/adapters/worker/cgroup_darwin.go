package worker

import "syscall"

// Darwin uses the external resident set watchdog alone.
type group struct{}

func configure(*syscall.SysProcAttr, int64) group { return group{} }
func (group) exceeded() bool                      { return false }
func (group) close()                              {}
