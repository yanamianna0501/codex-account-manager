package paths

import (
	"os"
	"path/filepath"

	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

// Preflight every entry before any deletion. Recheck on the destructive pass.
// Never follow or chmod a leaf link.
func scan(d *os.File, device uint64, protected string, remove bool) error {
	id, dev, e := identity(d)
	if e != nil {
		return e
	}
	if !owned(d, false) || dev != device || wire.Hash(id)[:16] == protected {
		return wire.Deny("拒绝删除挂载目录或主账号目录")
	}
	entries, e := d.ReadDir(-1)
	if e != nil {
		return e
	}
	if remove {
		info, e := d.Stat()
		if e != nil {
			return e
		}
		if info.Mode()&0200 == 0 {
			if e = d.Chmod(info.Mode().Perm() | 0200); e != nil {
				return e
			}
		}
	}
	for _, entry := range entries {
		name := entry.Name()
		if CredentialName(name) {
			return wire.Deny("目录中有受保护的凭据文件，无法删除。请先通过 Codex 登出并确认凭据已移除")
		}
		dir := entry.IsDir() && entry.Type()&os.ModeSymlink == 0
		if dir {
			child, e := childDir(d, name)
			if e != nil {
				return e
			}
			e = scan(child, device, protected, remove)
			child.Close()
			if e != nil {
				return e
			}
		}
		if remove {
			if e = removeAt(d, name, dir); e != nil {
				return e
			}
		}
	}
	return nil
}

func Tree(path, primary, expected string, remove bool) error {
	id, e := Real(path, primary)
	if e != nil {
		return e
	}
	if id != expected {
		return wire.Deny("目录已变化，请刷新后重试")
	}
	parent, e := directory(filepath.Dir(path), false)
	if e != nil {
		return e
	}
	defer parent.Close()
	d, e := childDir(parent, filepath.Base(path))
	if e != nil {
		return e
	}
	current, dev, e := identity(d)
	if e == nil && current != id {
		e = wire.Deny("目录已变化，请刷新后重试")
	}
	if e == nil {
		e = scan(d, dev, Key(primary), remove)
	}
	d.Close()
	if e != nil || !remove {
		return e
	}
	if now, e := ID(path); e != nil || now != id {
		return wire.Deny("目录已变化，请刷新后重试")
	}
	return removeAt(parent, filepath.Base(path), true)
}
