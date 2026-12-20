package service

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yanamianna0501/codex-account-manager/internal/lock"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

func validAccountName(name string) bool {
	return name != "" && utf8.RuneCountInString(name) <= 248 &&
		strings.IndexFunc(name, unicode.IsControl) == -1
}

// Account names are written only by an explicit user edit. Reading the store
// never creates it, so first-seen accounts remain unnamed until the user saves
// a display name. Keep this store independent from dates so older managers can
// still update ages.
func (s *Service) updateAccountNames(values map[string]string, overwrite bool) (map[string]string, error) {
	dir := s.P.ManagerConfig()
	if err := paths.Private(dir); err != nil {
		return nil, err
	}
	l, err := lock.Acquire(filepath.Join(dir, "account_names.flock"), true)
	if err != nil {
		return nil, err
	}
	defer l.Close()
	path := filepath.Join(dir, "account_names.json")
	names := map[string]string{}
	if paths.Exists(path) {
		raw, err := paths.Read(path)
		if err != nil {
			return nil, err
		}
		if wire.Decode(strings.NewReader(raw), &names) != nil || names == nil {
			return nil, wire.Conflict("账号显示名文件格式无效")
		}
		for key, name := range names {
			if !accountDigestRE.MatchString(key) || !validAccountName(name) {
				return nil, wire.Conflict("账号显示名文件包含无效记录")
			}
		}
	}
	dirty := false
	for key, name := range values {
		if name == "" {
			if _, ok := names[key]; ok {
				delete(names, key)
				dirty = true
			}
			continue
		}
		if old := names[key]; old == "" || overwrite && old != name {
			names[key] = name
			dirty = true
		}
	}
	if dirty {
		raw, err := json.Marshal(names)
		if err != nil {
			return nil, err
		}
		if err := paths.Write(path, string(raw)+"\n"); err != nil {
			return nil, err
		}
	}
	return names, nil
}

func (s *Service) attachAccountNames(slots []M, jobs []*job) error {
	for i, j := range jobs {
		key := j.age.key
		if key == "" || j.data["loggedIn"] != true {
			continue
		}
		slots[i]["accountRef"] = key[:16]
	}
	names, err := s.updateAccountNames(nil, false)
	if err != nil {
		return err
	}
	for i, j := range jobs {
		key := j.age.key
		if name := names[key]; name != "" && j.data["loggedIn"] == true {
			slots[i]["accountName"] = name
		}
	}
	return nil
}

func (s *Service) SetAccountName(slot, ref, name string) (M, error) {
	if ref == "" {
		return nil, wire.Conflict("请刷新后确认账号标识")
	}
	name = strings.TrimSpace(name)
	if name != "" && !validAccountName(name) {
		return nil, wire.Bad("账号显示名须为 1 至 248 个字符，不能包含控制字符")
	}
	return s.editAccount(slot, ref, func(j *job) (M, error) {
		if _, err := s.updateAccountNames(map[string]string{j.age.key: name}, true); err != nil {
			return nil, err
		}
		result := M{"accountName": name}
		if err := s.updateSlotIndexName(slot, j.age.key, name); err != nil {
			result["warning"] = "账号显示名已保存，但跨工具索引更新失败"
		}
		return result, nil
	})
}
