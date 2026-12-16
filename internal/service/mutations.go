package service

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/dispatch"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/rpc"
	"github.com/yanamianna0501/codex-account-manager/internal/tomlcfg"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

func (s *Service) ConfigOp(slot, action string, body M) (M, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, e := s.State.Lock()
	if e != nil {
		return nil, e
	}
	defer l.Close()
	if action == "get" {
		return s.Config.Get(slot, true)
	}
	if action == "preview" {
		return s.Config.Preview(slot, wire.Obj(body["changes"]), wire.Keys(body["changes"], nil)...)
	}
	if _, e = s.P.Require(slot); e != nil {
		return nil, e
	}
	if revs := wire.Obj(body["revisions"]); revs != nil {
		rev, ok := revs[slot].(string)
		if !ok {
			return nil, wire.Conflict("缺少有效配置版本，请重新预览")
		}
		body = M{"changes": body["changes"], "revision": rev}
	}
	result, e := s.Config.Save(slot, action, body)
	if e == nil {
		s.invalidate(slot)
	}
	return result, e
}

func (s *Service) Batch(body M, preview bool) (M, error) {
	if _, ok := body["revisions"]; !preview && ok && wire.Obj(body["revisions"]) == nil {
		return nil, wire.Bad("配置版本应为槽位与 SHA-256 的映射")
	}
	if values, _ := body["slots"].([]any); len(values) == 0 {
		return nil, wire.Bad("请至少选择一个槽位")
	}
	names, e := dispatch.Names(body["slots"])
	if e != nil {
		return nil, e
	}
	changes := wire.Obj(body["changes"])
	if e = tomlcfg.Validate(changes); e != nil {
		return nil, e
	}
	if len(changes) == 0 {
		return nil, wire.Bad("请至少选择一个快捷配置字段")
	}
	items, updated, failed := []M{}, []M{}, []M{}
	action := "quick"
	if preview {
		action = "preview"
	}
	for _, name := range names {
		data, e := s.ConfigOp(name, action, M{"changes": body["changes"], "revisions": body["revisions"]})
		if e == nil {
			if preview {
				items = append(items, data)
			} else {
				updated = append(updated, M{"slot": name, "backup": data["backup"]})
			}
			continue
		}
		code, msg := wire.Public(e)
		if errors.Is(e, os.ErrNotExist) {
			msg = "槽位或配置目录不存在"
		} else if code >= 500 {
			msg = "无法处理配置，请检查文件权限和 TOML 格式"
		}
		if preview {
			items = append(items, M{"slot": name, "ok": false, "changed": false, "revision": nil, "diffs": []M{}, "error": msg})
		} else {
			failed = append(failed, M{"slot": name, "error": msg})
		}
	}
	if preview {
		return M{"ok": true, "items": items}, nil
	}
	return M{"ok": len(failed) == 0, "updated": updated, "failed": failed}, nil
}

func (s *Service) Login(slot, mode string) (M, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Logins.Start(s.ctx, slot, mode)
}

func (s *Service) checkLogin(homes map[string]string) error {
	if s.Logins.Active(homes) {
		return wire.Conflict("该槽位正在登录，请先取消登录")
	}
	return nil
}

func (s *Service) Logout(slot string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.checkLogin(map[string]string{slot: ""}); e != nil {
		return e
	}
	if e := rpc.Logout(s.ctx, s.P, slot); e != nil {
		return e
	}
	s.invalidate(slot)
	return nil
}

func (s *Service) Activate(slot, mode string, restart bool) (M, error) {
	if mode != "swap" && mode != "copy" {
		return nil, wire.Bad("切换模式应为 swap 或 copy，重启开关应为布尔值")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wait("acc1")
	s.wait(slot)
	if e := s.switchLocked(slot, mode); e != nil {
		return nil, e
	}
	result := M{"ok": true, "slot": slot, "mode": mode, "primary": "acc1", "daemonRestarted": false, "daemonNote": nil}
	if restart {
		if rpc.Restart(s.ctx, s.P.Slot("acc1"), s.P.Bin) {
			result["daemonRestarted"] = true
		} else {
			result["daemonNote"] = "守护进程重启失败，请手动重启或重开 Codex 窗口"
		}
	}
	return result, nil
}

func (s *Service) switchLocked(slot, mode string) error {
	l, e := s.State.Lock()
	if e != nil {
		return e
	}
	defer l.Close()
	_, src, e := s.P.Mutable(slot)
	if e != nil {
		return e
	}
	primary, e := s.P.Require("acc1")
	if e != nil {
		return e
	}
	dst, e := paths.ID(primary)
	if e != nil {
		return e
	}
	homes := map[string]string{slot: src, "acc1": dst}
	if e = s.checkLogin(homes); e != nil {
		return e
	}
	if e = s.State.CheckLeases(homes); e != nil {
		return e
	}
	sourceStore, e := s.Config.CredentialsStore(slot)
	if e != nil {
		return e
	}
	primaryStore, e := s.Config.CredentialsStore("acc1")
	if e != nil {
		return e
	}
	if sourceStore == "keyring" {
		return wire.Bad("来源槽位使用系统钥匙串（keyring），请改为 file 并重新登录后再切换")
	}
	if primaryStore == "keyring" && (mode == "swap" || !paths.Exists(filepath.Join(primary, "auth.json"))) {
		return wire.Bad("acc1 使用系统钥匙串（keyring），无法互换或接收首次登录，请改为 file 后重试")
	}
	tx, e := s.records.Begin(slot, mode)
	if e != nil {
		return e
	}
	e = s.P.Switch(slot, dst, src, mode, tx.Record)
	if e == nil {
		e = tx.Record("completed", "")
	}
	if tx.Stage != "" {
		if e != nil && tx.Stage != "rolled_back" {
			tx.Record("failed", "")
		}
		s.invalidate("acc1")
		s.invalidate(slot)
	}
	return e
}

func (s *Service) Rename(slot, target string) (M, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wait(slot)
	l, e := s.State.Lock()
	if e != nil {
		return nil, e
	}
	defer l.Close()
	src, id, e := s.P.Mutable(slot)
	if e != nil {
		return nil, e
	}
	if e = s.checkLogin(map[string]string{slot: id}); e != nil {
		return nil, e
	}
	if e = paths.Validate(target); e != nil {
		return nil, e
	}
	if target == "acc1" || target == slot || len(target) > 248 {
		return nil, wire.Bad("新名称不能为 acc1、原名称或超过 248 个字符")
	}
	dest := s.P.Slot(target)
	if paths.Exists(dest) || s.P.Protected(target) {
		return nil, wire.Bad("目标槽位或目录已存在或被主账号占用")
	}
	commit, e := s.State.PrepareChange(slot, target, id)
	if e != nil {
		return nil, e
	}
	meta, e := s.records.Metadata()
	if e != nil {
		return nil, e
	}
	migrate, e := s.Config.PrepareMigration(slot, target)
	if e != nil {
		return nil, e
	}
	if _, now, e := s.P.Mutable(slot); e != nil || now != id {
		return nil, wire.Deny("槽位目录已变化")
	}
	if paths.Exists(dest) {
		return nil, wire.Bad("目标槽位或目录已存在")
	}
	if e = os.Rename(src, dest); e != nil {
		return nil, e
	}
	if e = s.records.Move(meta, slot, target); e == nil && migrate != nil {
		e = migrate()
	}
	if e != nil {
		if now, _ := paths.ID(dest); now == id && !paths.Exists(src) && os.Rename(dest, src) == nil {
			s.records.Restore(meta)
		}
		return nil, e
	}
	prev := s.cache[slot]
	s.invalidate(slot)
	s.invalidate(target)
	if prev != nil && prev.id == paths.Key(dest) && prev.data["stale"] != true && prev.expires.After(time.Now()) {
		// Keep the fresh payload but start a new history for the renamed slot.
		prev.history = &ProbeHistory{switched: prev.history.switched}
		s.cache[target] = prev
	}
	warnings, e := commit()
	return M{"ok": true, "oldSlot": slot, "slot": target, "home": dest, "warnings": warnings}, e
}

func (s *Service) Delete(slot, confirm string, backups, logout bool) (M, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wait(slot)
	l, e := s.State.Lock()
	if e != nil {
		return nil, e
	}
	defer l.Close()
	src, id, e := s.P.Mutable(slot)
	if e != nil {
		return nil, e
	}
	if e = s.checkLogin(map[string]string{slot: id}); e != nil {
		return nil, e
	}
	if confirm != slot {
		return nil, wire.Bad("请准确输入要删除的槽位名称")
	}
	commit, e := s.State.PrepareChange(slot, "", id)
	if e != nil {
		return nil, e
	}
	meta, e := s.records.Metadata()
	if e != nil {
		return nil, e
	}
	primary := s.P.Slot("acc1")
	var backup, bid string
	if backups {
		backup, e = s.Config.Existing(slot)
		if e != nil {
			return nil, e
		}
		if backup != "" {
			bid, e = paths.Real(backup, primary)
			if e != nil {
				return nil, e
			}
			if e = paths.Tree(backup, primary, bid, false); e != nil {
				return nil, e
			}
		}
	}
	if logout {
		if now, _ := paths.Real(src, primary); now != id {
			return nil, wire.Deny("槽位目录已变化")
		}
		auth := filepath.Join(src, "auth.json")
		if paths.Exists(auth) && !paths.Link(auth) {
			if e = rpc.Logout(s.ctx, s.P, slot); e != nil {
				return nil, e
			}
			s.invalidate(slot)
		}
	}
	if e = paths.Tree(src, primary, id, false); e != nil {
		return nil, e
	}
	if _, now, e := s.P.Mutable(slot); e != nil || now != id {
		return nil, wire.Deny("槽位目录已变化")
	}
	if e = paths.Tree(src, primary, id, true); e != nil {
		return nil, e
	}
	s.invalidate(slot)
	if e = s.records.Move(meta, slot, ""); e != nil {
		return nil, e
	}
	warnings, e := commit()
	if e != nil {
		return nil, e
	}
	if backup != "" {
		current, e := s.Config.Existing(slot)
		if e != nil {
			return nil, e
		}
		if current == backup {
			if e = paths.Tree(backup, primary, bid, true); e != nil {
				return nil, e
			}
		}
	}
	return M{"ok": true, "slot": slot, "deleted": true, "warnings": warnings}, nil
}
