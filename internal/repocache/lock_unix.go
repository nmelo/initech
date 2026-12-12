//go:build !windows

package repocache

import (
	"os"
	"syscall"
)

const errBusy = syscall.EWOULDBLOCK

func exclusive(f *os.File, wait bool) error {
	flags := syscall.LOCK_EX
	if !wait {
		flags |= syscall.LOCK_NB
	}
	return syscall.Flock(int(f.Fd()), flags)
}
