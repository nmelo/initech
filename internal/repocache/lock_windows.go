package repocache

import (
	"os"

	"golang.org/x/sys/windows"
)

const errBusy = windows.ERROR_LOCK_VIOLATION

func exclusive(f *os.File, wait bool) error {
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK)
	if !wait {
		flags |= windows.LOCKFILE_FAIL_IMMEDIATELY
	}
	return windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &windows.Overlapped{})
}
