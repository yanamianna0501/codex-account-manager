package tomlcfg

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/yanamianna0501/codex-account-manager/internal/lock"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

type Store struct{ P paths.Paths }

var filename = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}\.[0-9]{6}Z\.toml$`)

func (s Store) folder(slot string, create bool) (string, error) {
	if e := paths.Validate(slot); e != nil {
		return "", e
	}
	root := filepath.Join(s.P.Manager, "config-backups")
	folder := filepath.Join(root, slot)
	for _, path := range []string{s.P.Manager, root, folder} {
		if create {
			if e := paths.Private(path); e != nil {
				return "", e
			}
		} else if !paths.Exists(path) {
			return "", nil
		}
		if _, e := paths.Real(path, s.P.Slot("acc1")); e != nil {
			return "", e
		}
	}
	return folder, nil
}

func (s Store) Existing(slot string) (string, error) { return s.folder(slot, false) }
func list(dir string) ([]string, error) {
	entries, e := os.ReadDir(dir)
	if e != nil {
		return nil, e
	}
	names := []string{}
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(dir, name)
		if !filename.MatchString(name) || paths.Link(path) {
			continue
		}
		ok, e := paths.Regular(path)
		if e != nil {
			return nil, e
		}
		if ok {
			names = append(names, name)
		}
	}
	slices.Reverse(names)
	return names, nil
}

func (s Store) read(slot string) (string, string, error) {
	home, e := s.P.Require(slot)
	if e != nil {
		return "", "", e
	}
	path := filepath.Join(home, "config.toml")
	raw, e := paths.Read(path)
	return path, raw, e
}

func (s Store) Get(slot string, full bool) (M, error) {
	_, raw, e := s.read(slot)
	if e != nil {
		return nil, e
	}
	result := summary(raw)
	if full {
		folder, e := s.folder(slot, true)
		if e != nil {
			return nil, e
		}
		names, e := list(folder)
		if e != nil {
			return nil, e
		}
		result["raw"] = raw
		result["revision"] = wire.Hash(raw)
		result["backups"] = names
	}
	return result, nil
}

func (s Store) CredentialsStore(slot string) (string, error) {
	_, raw, e := s.read(slot)
	if e != nil {
		return "", e
	}
	doc, e := parse(raw)
	if e != nil {
		return "", wire.Bad(slot + " 的 config.toml 解析失败，无法确认凭据存储方式")
	}
	v, exists := doc["cli_auth_credentials_store"]
	store, ok := v.(string)
	if exists && (!ok || store != "file" && store != "keyring" && store != "auto") {
		return "", wire.Bad(slot + " 的 cli_auth_credentials_store 无效，无法安全切换")
	}
	return store, nil
}

func changeStatus(exists bool, before, after string) string {
	if before == after {
		return "unchanged"
	}
	if !exists {
		return "created"
	}
	return "changed"
}

func (s Store) Preview(slot string, changes M, order ...string) (M, error) {
	path, raw, e := s.read(slot)
	if e != nil {
		return nil, e
	}
	patched, e := Patch(raw, changes, order...)
	if e != nil {
		return nil, e
	}
	before, after := wire.Obj(summary(raw)["quick"]), wire.Obj(summary(patched)["quick"])
	diffs := []M{}
	if len(order) == 0 {
		order = fields
	}
	for _, k := range order {
		if before[k] != after[k] {
			action := "set"
			if after[k] == nil {
				action = "delete"
			}
			diffs = append(diffs, M{"key": k, "before": before[k], "after": after[k], "action": action})
		}
	}
	return M{"slot": slot, "ok": true, "changed": raw != patched, "status": changeStatus(paths.Exists(path), raw, patched), "revision": wire.Hash(raw), "diffs": diffs, "error": nil}, nil
}

func (s Store) Save(slot, action string, body M) (M, error) {
	name := wire.Str(body["filename"])
	if action == "restore" && !filename.MatchString(name) {
		return nil, wire.Bad("备份文件名无效")
	}
	folder, e := s.folder(slot, true)
	if e != nil {
		return nil, e
	}
	l, e := lock.Acquire(filepath.Join(folder, ".lock"), true)
	if e != nil {
		return nil, e
	}
	defer l.Close()
	path, before, e := s.read(slot)
	if e != nil {
		return nil, e
	}
	if rev := body["revision"]; rev != nil && rev != wire.Hash(before) {
		return nil, wire.Conflict("配置已被修改，请重新打开配置后再保存")
	}
	var after string
	switch action {
	case "raw":
		var ok bool
		after, ok = body["raw"].(string)
		if !ok {
			return nil, wire.Bad("请输入 TOML 文本")
		}
	case "quick":
		after, e = Patch(before, wire.Obj(body["changes"]), wire.Keys(body["changes"], nil)...)
	case "restore":
		src := filepath.Join(folder, name)
		after, e = paths.ReadRequired(src)
	default:
		return nil, os.ErrNotExist
	}
	if e != nil {
		return nil, e
	}
	if _, e = parse(after); e != nil {
		return nil, e
	}
	var backup any
	exists := paths.Exists(path)
	status := changeStatus(exists, before, after)
	if !exists && action != "quick" {
		status = "created"
	}
	warning := ""
	if status != "unchanged" {
		if exists {
			name = paths.Stamp() + ".toml"
			backup = name
			if e = paths.Write(filepath.Join(folder, name), before); e != nil {
				return nil, e
			}
		}
		if e = paths.Write(path, after); e != nil {
			return nil, e
		}
		if e = prune(folder); e != nil {
			warning = "配置已保存，旧备份清理失败。"
		}
	}
	result, e := s.Get(slot, true)
	if e != nil || status != "unchanged" && (!paths.Exists(path) || result["raw"] != after) {
		if status == "unchanged" {
			return nil, e
		}
		result = summary(after)
		result["raw"], result["revision"], result["backups"] = after, wire.Hash(after), []string{}
		warning += "配置已保存，重新读取失败，请刷新确认。"
	}
	result["backup"], result["status"] = backup, status
	if warning != "" {
		result["warning"] = warning
	}
	return result, nil
}

func prune(folder string) error {
	names, e := list(folder)
	if e != nil {
		return e
	}
	for _, old := range names[min(20, len(names)):] {
		if e = os.Remove(filepath.Join(folder, old)); e != nil && !errors.Is(e, os.ErrNotExist) {
			return e
		}
	}
	return nil
}

// PrepareMigration validates both folders before the slot moves. Collisions
// retain both histories, even when timestamps are identical.
func (s Store) PrepareMigration(slot, target string) (func() error, error) {
	src, e := s.Existing(slot)
	if e != nil {
		return nil, e
	}
	dst, e := s.Existing(target)
	if e != nil || src == "" {
		return nil, e
	}
	id, e := paths.ID(src)
	if e != nil {
		return nil, e
	}
	var destID string
	var files []os.DirEntry
	if dst != "" {
		destID, e = paths.ID(dst)
		if e != nil {
			return nil, e
		}
		files, e = os.ReadDir(src)
		if e != nil {
			return nil, e
		}
		for _, f := range files {
			if _, e = paths.Regular(filepath.Join(src, f.Name())); e != nil {
				return nil, e
			}
		}
	}
	return func() error {
		dest := filepath.Join(filepath.Dir(src), target)
		current, _ := paths.ID(src)
		other, _ := paths.ID(dest)
		if current != id || other != destID || paths.Exists(dest) != (dst != "") {
			return wire.Deny("备份目录已变化，请刷新后重试")
		}
		if dst == "" {
			return os.Rename(src, dest)
		}
		added := []string{}
		defer func() {
			for _, path := range added {
				os.Remove(path)
			}
		}()
		for _, f := range files {
			name := f.Name()
			out := filepath.Join(dst, name)
			if name == ".lock" {
				ok, e := paths.Regular(out)
				if e != nil {
					return e
				}
				if ok {
					continue
				}
			}
			for {
				e := os.Link(filepath.Join(src, name), out)
				if e == nil {
					added = append(added, out)
					break
				}
				if !errors.Is(e, os.ErrExist) {
					return e
				}
				suffix := "-" + name
				if filename.MatchString(name) {
					suffix = ".toml"
				}
				out = filepath.Join(dst, paths.Stamp()+suffix)
			}
		}
		added = nil
		for _, f := range files {
			if e := os.Remove(filepath.Join(src, f.Name())); e != nil {
				return e
			}
		}
		return os.Remove(src)
	}, nil
}
