//go:build unix

package lock

import (
	"os"

	"golang.org/x/sys/unix"
)

func acquire(f *os.File, wait bool) error {
	flags := unix.LOCK_EX
	if !wait {
		flags |= unix.LOCK_NB
	}
	for {
		e := unix.Flock(int(f.Fd()), flags)
		if e != unix.EINTR {
			return e
		}
	}
}

func busy(e error) bool { return e == unix.EWOULDBLOCK || e == unix.EAGAIN }

// LeaseHeld leaves a successful probe locked until the caller closes f.
func LeaseHeld(f *os.File, _ int) (bool, error) {
	e := acquire(f, false)
	if busy(e) {
		return true, nil
	}
	return false, e
}
