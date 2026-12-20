package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/lock"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

func (s *Service) Orphans() (M, error) {
	view, err := s.Overview(false, "", false)
	if err != nil {
		return nil, err
	}
	linked := map[string]bool{}
	unknown := []string{}
	for _, raw := range view["slots"].([]M) {
		if raw["loggedIn"] == true && wire.Str(raw["accountRef"]) != "" {
			linked[wire.Str(raw["accountRef"])] = true
		}
		if raw["loggedIn"] == nil || raw["stale"] == true || raw["probeError"] != nil || raw["warning"] != nil {
			unknown = append(unknown, wire.Str(raw["slot"]))
		}
	}
	dir := s.P.ManagerConfig()
	if err := paths.Private(dir); err != nil {
		return nil, err
	}
	values := map[string]M{}
	sources := map[string]map[string]bool{}
	add := func(key, source string, item M) {
		if values[key] == nil {
			values[key] = M{"accountRef": key[:16], "name": "", "age": nil, "tags": []string{}, "note": "", "sources": []string{}, "updatedAt": int64(0)}
			sources[key] = map[string]bool{}
		}
		for k, v := range item {
			if v == nil {
				continue
			}
			old, exists := values[key][k]
			if !exists || old == nil || old == "" || old == int64(0) {
				values[key][k] = v
			}
			if k == "updatedAt" && wire.Num(v) > wire.Num(old) {
				values[key][k] = v
			}
		}
		sources[key][source] = true
	}
	readNames := func() error {
		raw, e := paths.Read(filepath.Join(dir, "account_names.json"))
		if e != nil {
			return e
		}
		data := map[string]string{}
		if wire.Decode(strings.NewReader(raw), &data) != nil {
			return wire.Conflict("账号显示名文件格式无效")
		}
		for k, v := range data {
			if !accountDigestRE.MatchString(k) || !validAccountName(v) {
				return wire.Conflict("账号显示名文件包含无效记录")
			}
			add(k, "names", M{"name": v})
		}
		return nil
	}
	readAges := func() error {
		raw, e := paths.Read(filepath.Join(dir, "account_ages.json"))
		if e != nil {
			return e
		}
		data := map[string]ageRecord{}
		if wire.Decode(strings.NewReader(raw), &data) != nil {
			return wire.Conflict("账号存活日期文件格式无效")
		}
		for k, v := range data {
			if !accountDigestRE.MatchString(k) {
				return wire.Conflict("账号存活日期文件标识无效")
			}
			add(k, "ages", M{"age": v.view(time.Now()), "updatedAt": v.UpdatedAt})
		}
		return nil
	}
	readMeta := func() error {
		data, e := loadMetaFile(filepath.Join(dir, "account_meta.json"))
		if e != nil {
			return e
		}
		for k, v := range data {
			add(k, "meta", M{"tags": v.Tags, "note": v.Note, "updatedAt": v.UpdatedAt})
		}
		return nil
	}
	for _, pair := range []struct {
		name, source string
		fn           func() error
	}{{"account_names.json", "names", readNames}, {"account_ages.json", "ages", readAges}, {"account_meta.json", "meta", readMeta}} {
		if paths.Exists(filepath.Join(dir, pair.name)) {
			if err := pair.fn(); err != nil {
				return nil, err
			}
		}
	}
	result := []M{}
	for key, item := range values {
		if linked[key[:16]] {
			continue
		}
		src := []string{}
		for _, n := range []string{"names", "ages", "meta"} {
			if sources[key][n] {
				src = append(src, n)
			}
		}
		sort.Strings(src)
		item["sources"] = src
		result = append(result, item)
	}
	sort.Slice(result, func(i, j int) bool { return wire.Str(result[i]["accountRef"]) < wire.Str(result[j]["accountRef"]) })
	out := M{"entries": result, "guarded": len(unknown) > 0}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		out["warning"] = "以下槽位登录状态无法确认，删除操作已禁用：" + strings.Join(unknown, "、")
	}
	return out, nil
}

func (s *Service) DeleteOrphanRecords(refs []string) (M, error) {
	if len(refs) == 0 {
		return nil, wire.Bad("请至少选择一个账号标识")
	}
	view, err := s.Orphans()
	if err != nil {
		return nil, err
	}
	if view["guarded"] == true {
		return nil, wire.Conflict("存在无法确认登录状态的槽位，暂不允许删除历史记录")
	}
	linked := map[string]bool{}
	overview, e := s.Overview(false, "", false)
	if e != nil {
		return nil, e
	}
	for _, raw := range overview["slots"].([]M) {
		if raw["loggedIn"] == true && wire.Str(raw["accountRef"]) != "" {
			linked[wire.Str(raw["accountRef"])] = true
		}
	}
	dir := s.P.ManagerConfig()
	valid, err := collectDigestKeys(dir)
	if err != nil {
		return nil, err
	}
	keys := []string{}
	for _, ref := range refs {
		ref = strings.ToLower(strings.TrimSpace(ref))
		if len(ref) != 16 && len(ref) != 64 || strings.Trim(ref, "0123456789abcdef") != "" {
			return nil, wire.Bad("账号标识须为 16 或 64 位十六进制")
		}
		matches := []string{}
		for key := range valid {
			if len(ref) == 64 && key == ref || len(ref) == 16 && strings.HasPrefix(key, ref) {
				matches = append(matches, key)
			}
		}
		if len(matches) != 1 {
			return nil, wire.Conflict("账号标识无效或存在歧义")
		}
		if linked[matches[0][:16]] {
			return nil, wire.Conflict("账号仍绑定当前登录槽位，拒绝删除")
		}
		keys = append(keys, matches[0])
	}
	locks := []*os.File{}
	for _, name := range []string{"account_names", "account_ages", "account_meta"} {
		l, e := lock.Acquire(filepath.Join(dir, name+".flock"), true)
		if e != nil {
			for _, x := range locks {
				x.Close()
			}
			return nil, e
		}
		locks = append(locks, l)
	}
	defer func() {
		for _, x := range locks {
			x.Close()
		}
	}()
	removed := []string{}
	if err := deleteDigestKeys(filepath.Join(dir, "account_names.json"), keys, "names"); err != nil {
		return nil, err
	}
	if err := deleteDigestKeys(filepath.Join(dir, "account_ages.json"), keys, "ages"); err != nil {
		return nil, err
	}
	if err := deleteDigestKeys(filepath.Join(dir, "account_meta.json"), keys, "meta"); err != nil {
		return nil, err
	}
	for _, k := range keys {
		removed = append(removed, k[:16])
	}
	return M{"deleted": removed}, nil
}

func deleteDigestKeys(path string, keys []string, kind string) error {
	if !paths.Exists(path) {
		return nil
	}
	raw, e := paths.Read(path)
	if e != nil {
		return e
	}
	var out []byte
	if kind == "names" {
		data := map[string]string{}
		if wire.Decode(strings.NewReader(raw), &data) != nil {
			return wire.Conflict("历史记录文件格式无效，拒绝覆盖")
		}
		for _, k := range keys {
			delete(data, k)
		}
		out, e = json.Marshal(data)
	} else if kind == "ages" {
		data := map[string]ageRecord{}
		if wire.Decode(strings.NewReader(raw), &data) != nil {
			return wire.Conflict("历史记录文件格式无效，拒绝覆盖")
		}
		for _, k := range keys {
			delete(data, k)
		}
		out, e = json.Marshal(data)
	} else {
		data := map[string]accountMeta{}
		if wire.Decode(strings.NewReader(raw), &data) != nil {
			return wire.Conflict("历史记录文件格式无效，拒绝覆盖")
		}
		for _, k := range keys {
			delete(data, k)
		}
		out, e = json.Marshal(data)
	}
	if e != nil {
		return e
	}
	return paths.Write(path, string(out)+"\n")
}

func collectDigestKeys(dir string) (map[string]bool, error) {
	result := map[string]bool{}
	read := func(name string, target any) error {
		path := filepath.Join(dir, name)
		if !paths.Exists(path) {
			return nil
		}
		raw, err := paths.Read(path)
		if err != nil {
			return err
		}
		if wire.Decode(strings.NewReader(raw), target) != nil {
			return wire.Conflict("历史记录文件格式无效，拒绝覆盖")
		}
		return nil
	}
	names := map[string]string{}
	if err := read("account_names.json", &names); err != nil {
		return nil, err
	}
	for k := range names {
		if !accountDigestRE.MatchString(k) {
			return nil, wire.Conflict("账号显示名文件标识无效")
		}
		result[k] = true
	}
	ages := map[string]ageRecord{}
	if err := read("account_ages.json", &ages); err != nil {
		return nil, err
	}
	for k := range ages {
		if !accountDigestRE.MatchString(k) {
			return nil, wire.Conflict("账号存活日期文件标识无效")
		}
		result[k] = true
	}
	meta := map[string]accountMeta{}
	if err := read("account_meta.json", &meta); err != nil {
		return nil, err
	}
	for k := range meta {
		if !accountDigestRE.MatchString(k) {
			return nil, wire.Conflict("账号备注文件标识无效")
		}
		result[k] = true
	}
	return result, nil
}
