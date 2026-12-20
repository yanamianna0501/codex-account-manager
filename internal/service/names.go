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

// First observation seeds the name once. Only an explicit edit may replace it.
// Keep this store independent from dates so an older manager can still update ages.
func (s *Service) updateAccountNames(values map[string]string, overwrite bool) (map[string]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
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
	defaults := map[string]string{}
	for i, j := range jobs {
		key := j.age.key
		if key == "" || j.data["loggedIn"] != true {
			continue
		}
		// A copy may already exist in acc1. Prefer the source over the
		// default home, regardless of the current scheduling order.
		slot := wire.Str(slots[i]["canonical"])
		slots[i]["accountRef"] = key[:16]
		if defaults[key] == "" || defaults[key] == "acc1" {
			defaults[key] = slot
		}
	}
	names, err := s.updateAccountNames(defaults, false)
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
	if !validAccountName(name) {
		return nil, wire.Bad("账号显示名须为 1 至 248 个字符，不能包含控制字符")
	}
	return s.editAccount(slot, ref, func(j *job) (M, error) {
		if _, err := s.updateAccountNames(map[string]string{j.age.key: name}, true); err != nil {
			return nil, err
		}
		return M{"accountName": name}, nil
	})
}
