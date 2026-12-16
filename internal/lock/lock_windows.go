package lock

import (
	"os"

	"golang.org/x/sys/windows"
)

func acquire(f *os.File, wait bool) error {
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK)
	if !wait {
		flags |= windows.LOCKFILE_FAIL_IMMEDIATELY
	}
	// Lock beyond the PID text so status can still read it.
	return windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &windows.Overlapped{Offset: 4096})
}

func busy(e error) bool { return e == windows.ERROR_LOCK_VIOLATION }
