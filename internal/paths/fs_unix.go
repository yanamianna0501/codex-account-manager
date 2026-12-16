//go:build unix

package paths

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

func isLink(i os.FileInfo) bool { return i.Mode()&os.ModeSymlink != 0 }
func identity(f *os.File) (string, uint64, error) {
	var s unix.Stat_t
	e := unix.Fstat(int(f.Fd()), &s)
	return fmt.Sprintf("%d:%d", s.Dev, s.Ino), uint64(s.Dev), e
}

func owned(f *os.File, regular bool) bool {
	var s unix.Stat_t
	return unix.Fstat(int(f.Fd()), &s) == nil && s.Uid == uint32(os.Getuid()) && (!regular || s.Nlink == 1 && s.Mode&unix.S_IFMT == unix.S_IFREG)
}

func restrict(f *os.File, mode os.FileMode) error {
	info, e := f.Stat()
	if e != nil {
		return e
	}
	if info.Mode()&(os.ModePerm|os.ModeSetuid|os.ModeSetgid|os.ModeSticky) == mode {
		return nil
	}
	return f.Chmod(mode)
}

func openDir(path string, secure bool) (*os.File, error) {
	fd, e := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if e != nil {
		return nil, e
	}
	return os.NewFile(uintptr(fd), path), nil
}

func openAt(d *os.File, name string, flags int, secure bool) (*os.File, error) {
	fd, e := unix.Openat(int(d.Fd()), name, flags|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0600)
	if e != nil {
		return nil, e
	}
	return os.NewFile(uintptr(fd), filepath.Join(d.Name(), name)), nil
}

func statAt(d *os.File, name string) (os.FileInfo, error) {
	var s unix.Stat_t
	if e := unix.Fstatat(int(d.Fd()), name, &s, unix.AT_SYMLINK_NOFOLLOW); e != nil {
		return nil, e
	}
	if s.Mode&unix.S_IFMT != unix.S_IFREG || s.Nlink != 1 || s.Uid != uint32(os.Getuid()) {
		return nil, unsafeFile(name)
	}
	info, e := os.Lstat(filepath.Join(d.Name(), name))
	if e != nil {
		return nil, e
	}
	sys := info.Sys().(*syscall.Stat_t)
	if sys.Dev != s.Dev || sys.Ino != s.Ino {
		return nil, unsafeFile(name)
	}
	return info, nil
}

func removeAt(d *os.File, name string, dir bool) error {
	flags := 0
	if dir {
		flags = unix.AT_REMOVEDIR
	}
	return unix.Unlinkat(int(d.Fd()), name, flags)
}

func replaceAt(d *os.File, from, to string) error {
	return unix.Renameat(int(d.Fd()), from, int(d.Fd()), to)
}

func childDir(d *os.File, name string) (*os.File, error) {
	return openAt(d, name, unix.O_RDONLY|unix.O_DIRECTORY, false)
}

func publish(d *os.File, from, to string) error {
	return unix.Linkat(int(d.Fd()), from, int(d.Fd()), to, 0)
}
