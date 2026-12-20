package paths

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

const auth = "auth.json"

var backupName = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}\.[0-9]{6}Z_acc1\.auth\.bak$`)

func credential(d *os.File, name string) (*os.File, error) {
	f, e := checked(d, name, os.O_RDONLY, true)
	if errors.Is(e, os.ErrNotExist) {
		return nil, nil
	}
	return f, e
}

func CheckCLI(home string) error {
	d, e := directory(home, true)
	if e != nil {
		return e
	}
	defer d.Close()
	f, e := credential(d, auth)
	if e != nil {
		return e
	}
	if f != nil {
		f.Close()
	}
	_, e = Regular(filepath.Join(home, "config.toml"))
	return e
}

func (p Paths) AuthHome(slot string) (string, error) {
	path, e := p.Require(slot)
	if e != nil {
		return "", e
	}
	if slot != "acc1" && p.Protected(slot) {
		return "", wire.Deny("请使用真实槽位目录，默认槽位请使用 acc1")
	}
	return path, CheckCLI(path)
}

func unchanged(d, f *os.File) bool {
	info, e := os.Lstat(d.Name())
	if e != nil || !same(d, info) || isLink(info) {
		return false
	}
	info, e = statAt(d, auth)
	if f == nil {
		return errors.Is(e, os.ErrNotExist)
	}
	return e == nil && same(f, info) && owned(f, true)
}

// Stage only by native transfer. No credential ever passes through an io.Reader.
func stage(d, src *os.File) (string, error) {
	name := ".auth-" + Random()
	info, e := src.Stat()
	if e != nil {
		return "", e
	}
	if e = transfer(d, name, src); e != nil {
		if !errors.Is(e, os.ErrExist) {
			removeAt(d, name, false)
		}
		return "", e
	}
	f, e := checked(d, name, os.O_RDWR, true)
	if e == nil {
		var out os.FileInfo
		out, e = f.Stat()
		if e == nil && out.Size() != info.Size() {
			e = wire.Deny("凭据文件已变化，请重试")
		}
		if e == nil {
			e = f.Sync()
		}
		if err := f.Close(); e == nil {
			e = err
		}
	}
	if e != nil {
		removeAt(d, name, false)
		return "", e
	}
	return name, nil
}

func backup(manager string, src *os.File) (string, error) {
	path := filepath.Join(manager, "auth-backups")
	if e := Private(manager); e != nil {
		return "", e
	}
	if e := Private(path); e != nil {
		return "", e
	}
	d, e := directory(path, true)
	if e != nil {
		return "", e
	}
	defer d.Close()
	names, e := d.Readdirnames(-1)
	if e != nil {
		return "", e
	}
	names = slices.DeleteFunc(names, func(n string) bool { return !backupName.MatchString(n) })
	slices.Sort(names)
	for _, n := range names {
		f, e := credential(d, n)
		if e != nil {
			return "", e
		}
		if f != nil {
			f.Close()
		}
	}
	tmp, e := stage(d, src)
	if e != nil {
		return "", e
	}
	defer removeAt(d, tmp, false)
	stamp := Stamp() + "_acc1.auth.bak"
	if e = publish(d, tmp, stamp); e != nil {
		return "", e
	}
	for _, n := range names[:max(0, len(names)-9)] {
		if e = removeAt(d, n, false); e != nil {
			return "", e
		}
	}
	return stamp, nil
}

func pinned(path, id string) (*os.File, error) {
	d, e := directory(path, true)
	if e != nil {
		return nil, e
	}
	if now, _, e := identity(d); e != nil || now != id {
		d.Close()
		return nil, wire.Deny("目录已变化或所有者不匹配")
	}
	return d, nil
}

type Record func(stage, backup string) error

func (p Paths) Switch(slot, primaryID, sourceID, mode string, record Record) error {
	if primaryID == sourceID || slot == "acc1" {
		return wire.Deny("默认槽位 acc1 受保护")
	}
	dst, e := pinned(p.Slot("acc1"), primaryID)
	if e != nil {
		return e
	}
	defer dst.Close()
	src, e := pinned(p.Slot(slot), sourceID)
	if e != nil {
		return e
	}
	defer src.Close()
	incoming, e := credential(src, auth)
	if e != nil {
		return e
	}
	if incoming == nil {
		return wire.Bad("该槽位尚未保存本地登录凭据（auth.json），请先登录")
	}
	defer incoming.Close()
	orig, e := credential(dst, auth)
	if e != nil {
		return e
	}
	if orig != nil {
		defer orig.Close()
	}
	if e = record("started", ""); e != nil {
		return e
	}
	if orig != nil {
		name, e := backup(p.Manager, orig)
		if e != nil {
			return e
		}
		if e = record("started", name); e != nil {
			return e
		}
	}
	next, e := stage(dst, incoming)
	if e != nil {
		return e
	}
	defer removeAt(dst, next, false)
	var old, undo string
	if orig != nil {
		if mode == "swap" {
			old, e = stage(src, orig)
			if e != nil {
				return e
			}
			defer removeAt(src, old, false)
		}
		undo, e = stage(dst, orig)
		if e != nil {
			return e
		}
		defer removeAt(dst, undo, false)
	}
	if !unchanged(dst, orig) || !unchanged(src, incoming) {
		return wire.Deny("槽位或凭据文件已变化，请重试")
	}
	// Keep an open handle through rollback. Windows path-based Stat can
	// defer looking up the file ID until after the staged name is gone.
	staged, e := checked(dst, next, os.O_RDONLY, false)
	if e != nil {
		return e
	}
	defer staged.Close()
	if e = replaceAt(dst, next, auth); e != nil {
		return e
	}
	if e = record("primary_replaced", ""); e == nil && mode == "swap" {
		switch {
		case !unchanged(src, incoming):
			e = wire.Deny("来源槽位或凭据文件已变化，请重试")
		case orig != nil:
			e = replaceAt(src, old, auth)
		default:
			e = removeAt(src, auth, false)
		}
	}
	if e != nil {
		current, err := statAt(dst, auth)
		if err != nil || !same(staged, current) {
			return wire.Deny("凭据文件已变化，请重试")
		}
		if orig != nil {
			err = replaceAt(dst, undo, auth)
		} else {
			err = removeAt(dst, auth, false)
		}
		if err != nil {
			return err
		}
		if err = record("rolled_back", ""); err != nil {
			return err
		}
	}
	return e
}

func CredentialName(n string) bool { return strings.EqualFold(n, auth) }
