package paths

import (
	"os"

	"golang.org/x/sys/unix"
)

// Fail closed on filesystems without native clone support.
func transfer(d *os.File, name string, src *os.File) error {
	return unix.Fclonefileat(int(src.Fd()), int(d.Fd()), name, 0)
}
