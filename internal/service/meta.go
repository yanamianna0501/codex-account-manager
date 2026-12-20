package service

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yanamianna0501/codex-account-manager/internal/lock"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

type accountMeta struct {
	Tags      []string `json:"tags,omitempty"`
	Note      string   `json:"note,omitempty"`
	UpdatedAt int64    `json:"updatedAt"`
}

func cleanMeta(tags []string, note string) (accountMeta, error) {
	seen := map[string]bool{}
	result := accountMeta{}
	for _, raw := range tags {
		t := strings.TrimSpace(raw)
		if t == "" || seen[t] {
			continue
		}
		if utf8.RuneCountInString(t) > 32 || strings.IndexFunc(t, unicode.IsControl) >= 0 {
			return result, wire.Bad("标签须为 1 至 32 个字符，不能包含控制字符")
		}
		seen[t] = true
		result.Tags = append(result.Tags, t)
		if len(result.Tags) > 16 {
			return result, wire.Bad("最多保存 16 个标签")
		}
	}
	note = strings.ReplaceAll(note, "\r\n", "\n")
	if strings.ContainsRune(note, '\r') {
		return result, wire.Bad("备注不能包含回车控制字符")
	}
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > 1000 || strings.IndexFunc(note, func(r rune) bool { return unicode.IsControl(r) && r != '\n' }) >= 0 {
		return result, wire.Bad("备注最多 1000 个字符，不能包含控制字符")
	}
	result.Note = note
	return result, nil
}

func (s *Service) loadMeta() (map[string]accountMeta, error) {
	dir := s.P.ManagerConfig()
	if err := paths.Private(dir); err != nil {
		return nil, err
	}
	l, err := lock.Acquire(filepath.Join(dir, "account_meta.flock"), true)
	if err != nil {
		return nil, err
	}
	defer l.Close()
	return loadMetaFile(filepath.Join(dir, "account_meta.json"))
}

func loadMetaFile(path string) (map[string]accountMeta, error) {
	values := map[string]accountMeta{}
	if !paths.Exists(path) {
		return values, nil
	}
	raw, err := paths.Read(path)
	if err != nil {
		return nil, err
	}
	if wire.Decode(strings.NewReader(raw), &values) != nil || values == nil {
		return nil, wire.Conflict("账号备注文件格式无效")
	}
	for key, item := range values {
		if !accountDigestRE.MatchString(key) {
			return nil, wire.Conflict("账号备注文件标识无效")
		}
		if _, err := cleanMeta(item.Tags, item.Note); err != nil {
			return nil, wire.Conflict("账号备注文件包含无效记录")
		}
	}
	return values, nil
}

func (s *Service) updateAccountMeta(key string, tags []string, note string) (accountMeta, error) {
	item, err := cleanMeta(tags, note)
	if err != nil {
		return item, err
	}
	dir := s.P.ManagerConfig()
	if err = paths.Private(dir); err != nil {
		return item, err
	}
	l, err := lock.Acquire(filepath.Join(dir, "account_meta.flock"), true)
	if err != nil {
		return item, err
	}
	defer l.Close()
	path := filepath.Join(dir, "account_meta.json")
	values, err := loadMetaFile(path)
	if err != nil {
		return item, err
	}
	old, exists := values[key]
	unchanged := exists && reflect.DeepEqual(old.Tags, item.Tags) && old.Note == item.Note
	if item.Tags == nil && item.Note == "" {
		delete(values, key)
	} else {
		item.UpdatedAt = time.Now().Unix()
		values[key] = item
	}
	if !exists && item.Tags == nil && item.Note == "" || unchanged {
		return item, nil
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return item, err
	}
	if err = paths.Write(path, string(raw)+"\n"); err != nil {
		return item, err
	}
	return item, nil
}

func (s *Service) attachAccountMeta(slots []M, jobs []*job) error {
	values, err := s.loadMeta()
	if err != nil {
		return err
	}
	for i, j := range jobs {
		if j.age.key == "" || j.data["loggedIn"] != true {
			continue
		}
		if item, ok := values[j.age.key]; ok {
			slots[i]["accountMeta"] = M{"tags": item.Tags, "note": item.Note, "updatedAt": item.UpdatedAt}
		}
	}
	return nil
}

func (s *Service) SetAccountMeta(slot, ref string, tags []string, note string) (M, error) {
	if ref == "" {
		return nil, wire.Conflict("请刷新后确认账号标识")
	}
	item, err := cleanMeta(tags, note)
	if err != nil {
		return nil, err
	}
	return s.editAccount(slot, ref, func(j *job) (M, error) {
		item, err = s.updateAccountMeta(j.age.key, item.Tags, item.Note)
		if err != nil {
			return nil, err
		}
		return M{"accountMeta": M{"tags": item.Tags, "note": item.Note, "updatedAt": item.UpdatedAt}}, nil
	})
}
