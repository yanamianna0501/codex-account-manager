package paths

import (
	"io"
	"os"

	"golang.org/x/sys/unix"
)

func transfer(d *os.File, name string, src *os.File) error {
	dst, e := checked(d, name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, true)
	if e != nil {
		return e
	}
	defer dst.Close()
	info, e := src.Stat()
	if e != nil {
		return e
	}
	for off := int64(0); off < info.Size(); {
		n, e := unix.Sendfile(int(dst.Fd()), int(src.Fd()), &off, int(min(info.Size()-off, 1<<30)))
		if e == unix.EINTR {
			continue
		}
		if e != nil {
			return e
		}
		if n == 0 {
			return io.ErrUnexpectedEOF
		}
	}
	return nil
}
