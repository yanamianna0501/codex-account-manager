package paths

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func isLink(i os.FileInfo) bool {
	a, ok := i.Sys().(*syscall.Win32FileAttributeData)
	return i.Mode()&os.ModeSymlink != 0 || ok && a.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

func details(f *os.File) (windows.ByHandleFileInformation, error) {
	var i windows.ByHandleFileInformation
	e := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &i)
	return i, e
}

func identity(f *os.File) (string, uint64, error) {
	i, e := details(f)
	return fmt.Sprintf("%d:%d", i.VolumeSerialNumber, uint64(i.FileIndexHigh)<<32|uint64(i.FileIndexLow)), uint64(i.VolumeSerialNumber), e
}

func owned(f *os.File, regular bool) bool {
	i, e := details(f)
	if e != nil || i.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || regular && (i.NumberOfLinks != 1 || i.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) {
		return false
	}
	sd, e := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if e != nil {
		return false
	}
	owner, _, e := sd.Owner()
	if e != nil {
		return false
	}
	user, e := windows.GetCurrentProcessToken().GetTokenUser()
	return e == nil && owner.Equals(user.User.Sid)
}

func restrict(f *os.File, mode os.FileMode) error {
	u, e := windows.GetCurrentProcessToken().GetTokenUser()
	if e != nil {
		return e
	}
	inherit := ""
	if mode == 0700 {
		inherit = "OICI"
	}
	sd, e := windows.SecurityDescriptorFromString("D:P(A;" + inherit + ";FA;;;" + u.User.Sid.String() + ")")
	if e != nil {
		return e
	}
	acl, _, e := sd.DACL()
	if e != nil {
		return e
	}
	return windows.SetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
}

func openNative(path string, flags int, secure, dir bool) (*os.File, error) {
	ptr, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return nil, e
	}
	access := uint32(windows.GENERIC_READ)
	attr := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if dir {
		attr |= windows.FILE_FLAG_BACKUP_SEMANTICS
	}
	if secure {
		access |= windows.WRITE_DAC
	}
	if flags&(os.O_RDWR|os.O_WRONLY) != 0 {
		access |= windows.GENERIC_WRITE
	}
	if flags&os.O_APPEND != 0 {
		access &^= windows.GENERIC_WRITE
		access |= windows.FILE_APPEND_DATA | windows.SYNCHRONIZE
	}
	disp := uint32(windows.OPEN_EXISTING)
	if flags&os.O_CREATE != 0 {
		disp = windows.OPEN_ALWAYS
		if flags&os.O_EXCL != 0 {
			disp = windows.CREATE_NEW
		}
	}
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE)
	if !dir {
		share |= windows.FILE_SHARE_DELETE
	}
	h, e := windows.CreateFile(ptr, access, share, nil, disp, attr, 0)
	if e != nil {
		return nil, e
	}
	return os.NewFile(uintptr(h), path), nil
}

func openDir(path string, secure bool) (*os.File, error) { return openNative(path, 0, secure, true) }
func childDir(d *os.File, name string) (*os.File, error) {
	return openDir(filepath.Join(d.Name(), name), false)
}

func statAt(d *os.File, name string) (os.FileInfo, error) {
	path := filepath.Join(d.Name(), name)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if isLink(info) || !info.Mode().IsRegular() {
		return nil, unsafeFile(name)
	}
	// Materialize the file index now, before the subsequent open.
	f, err := openNative(path, 0, false, false)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if !owned(f, true) {
		return nil, unsafeFile(name)
	}
	return f.Stat()
}

func openAt(d *os.File, name string, flags int, secure bool) (*os.File, error) {
	return openNative(filepath.Join(d.Name(), name), flags, secure, false)
}

func removeAt(d *os.File, name string, dir bool) error {
	// os.Remove may chmod a read-only leaf and affect another hard link.
	path := filepath.Join(d.Name(), name)
	ptr, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return e
	}
	attrs, e := windows.GetFileAttributes(ptr)
	if e != nil {
		return e
	}
	if dir || attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return windows.RemoveDirectory(ptr)
	}
	return windows.DeleteFile(ptr)
}

func replaceAt(d *os.File, from, to string) error {
	a, e := windows.UTF16PtrFromString(filepath.Join(d.Name(), from))
	if e != nil {
		return e
	}
	b, e := windows.UTF16PtrFromString(filepath.Join(d.Name(), to))
	if e != nil {
		return e
	}
	return windows.MoveFileEx(a, b, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

func publish(d *os.File, from, to string) error {
	return os.Link(filepath.Join(d.Name(), from), filepath.Join(d.Name(), to))
}

var copyFile = windows.NewLazySystemDLL("kernel32.dll").NewProc("CopyFileW")

func transfer(d *os.File, name string, src *os.File) error {
	from, e := windows.UTF16PtrFromString(src.Name())
	if e != nil {
		return e
	}
	to, e := windows.UTF16PtrFromString(filepath.Join(d.Name(), name))
	if e != nil {
		return e
	}
	// Deny replacement/writes while the native path-based copy is in progress.
	h, e := windows.CreateFile(from, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if e != nil {
		return e
	}
	pin := os.NewFile(uintptr(h), src.Name())
	defer pin.Close()
	info, e := src.Stat()
	if e != nil || !same(pin, info) || !owned(pin, true) {
		return unsafeFile(auth)
	}
	ok, _, e := copyFile.Call(uintptr(unsafe.Pointer(from)), uintptr(unsafe.Pointer(to)), 1)
	if ok == 0 {
		return e
	}
	return nil
}
