// Package lock uses the same advisory locks as cli-worker-dispatch.
package lock

import (
	"os"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
)

func Acquire(path string, wait bool) (*os.File, error) {
	f, e := paths.Open(path, os.O_CREATE|os.O_RDWR)
	if e != nil {
		return nil, e
	}
	if e = acquire(f, wait); e != nil {
		f.Close()
		return nil, e
	}
	return f, nil
}

func Busy(f *os.File) bool { return busy(acquire(f, false)) }
