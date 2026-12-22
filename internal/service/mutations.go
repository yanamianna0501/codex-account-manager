package service

import (
	"errors"
	"log"
	"math"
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
				item := M{"slot": name, "backup": data["backup"], "status": data["status"], "ok": true}
				if data["warning"] != nil {
					item["warning"] = data["warning"]
				}
				items = append(items, item)
				if data["status"] != "unchanged" {
					updated = append(updated, item)
				}
			}
			continue
		}
		code, msg := wire.Public(e)
		if errors.Is(e, os.ErrNotExist) {
			msg = "槽位或配置目录不存在"
		} else if code >= 500 {
			msg = "无法处理配置，请检查文件权限和 TOML 格式"
		}
		item := M{"slot": name, "ok": false, "status": "failed", "error": msg}
		if preview {
			item["changed"], item["revision"], item["diffs"] = false, nil, []M{}
		}
		items = append(items, item)
		failed = append(failed, item)
	}
	if preview {
		return M{"ok": true, "items": items}, nil
	}
	return M{"ok": len(failed) == 0, "items": items, "updated": updated, "failed": failed}, nil
}

func (s *Service) Login(slot, mode string) (M, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wait(slot)
	l, e := s.lockAuth(slot)
	if e != nil {
		return nil, e
	}
	defer l.Close()
	return s.Logins.Start(s.ctx, slot, mode)
}

func (s *Service) lockAuth(slot string) (*os.File, error) {
	l, e := s.State.Lock()
	if e != nil {
		return nil, e
	}
	if e = s.checkAuth(slot); e != nil {
		l.Close()
		return nil, e
	}
	return l, nil
}

func (s *Service) checkAuth(slot string) error {
	home, e := s.P.Require(slot)
	if e != nil {
		return e
	}
	id, e := paths.ID(home)
	if e != nil {
		return e
	}
	homes := map[string]string{slot: id}
	if e = s.checkLogin(homes); e != nil {
		return e
	}
	return s.State.CheckLeases(homes)
}

func (s *Service) loginCompleted(slot string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidate(slot)
	l, e := s.State.Lock()
	if e != nil {
		return e
	}
	defer l.Close()
	return s.records.RecordAuth(slot)
}

func (s *Service) checkLogin(homes map[string]string) error {
	if s.Logins.Active(homes) {
		return wire.Conflict("该槽位正在登录，请先取消登录")
	}
	return nil
}

func (s *Service) Logout(slot string, expected ...string) error {
	binding, e := s.bind(slot, first(expected))
	if e != nil {
		return e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wait(slot)
	l, e := s.lockAuth(slot)
	if e != nil {
		return e
	}
	defer l.Close()
	if e = s.verify(slot, binding); e != nil {
		return e
	}
	return s.logoutLocked(slot)
}

func (s *Service) logoutLocked(slot string) error {
	if e := rpc.Logout(s.ctx, s.P, slot); e != nil {
		return e
	}
	s.invalidate(slot)
	if e := s.records.RecordAuth(slot); e != nil {
		return &wire.Error{Status: 500, Message: "已登出，但保存账号切换时间失败，请检查管理器目录。"}
	}
	return nil
}

type AccountRefs struct{ Source, Target string }

func (s *Service) Activate(slot, mode string, restart bool, expected ...AccountRefs) (M, error) {
	if mode != "swap" && mode != "copy" {
		return nil, wire.Bad("切换模式应为 swap 或 copy，重启开关应为布尔值")
	}
	var refs AccountRefs
	if len(expected) > 0 {
		refs = expected[0]
	}
	source, e := s.bind(slot, refs.Source)
	if e != nil {
		return nil, e
	}
	target, e := s.bind("acc1", refs.Target)
	if e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wait("acc1")
	s.wait(slot)
	result := M{"ok": true, "slot": slot, "mode": mode, "primary": "acc1", "daemonRestarted": false, "daemonNote": nil}
	if e := s.switchLocked(slot, mode, source, target, result); e != nil {
		return nil, e
	}
	if restart {
		if rpc.Restart(s.ctx, s.P.Slot("acc1"), s.P.Bin) {
			result["daemonRestarted"] = true
		} else {
			result["daemonNote"] = "守护进程重启失败，请手动重启或重开 Codex 窗口"
		}
	}
	return result, nil
}

func (s *Service) switchLocked(slot, mode string, source, target *job, result M) error {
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
	if e = s.verify(slot, source); e != nil {
		return e
	}
	if e = s.verify("acc1", target); e != nil {
		return e
	}
	tx, e := s.records.Begin(slot, mode)
	if e != nil {
		return e
	}
	e = s.P.Switch(slot, dst, src, mode, tx.Record)
	if tx.Stage != "" {
		s.invalidate("acc1")
		s.invalidate(slot)
	}
	if e != nil {
		if tx.Stage != "" && tx.Stage != "rolled_back" {
			_ = tx.Record("failed", "")
		}
		return e
	}
	if mode == "swap" {
		warnings, err := s.State.SwapSlotStateLocked(slot, "acc1")
		if err != nil {
			journalErr := finalizeSwitch(tx.Record)
			log.Printf("routing state swap failed (%T), journal finalization failed=%t", err, journalErr != nil)
			return &wire.Error{Status: 500, Message: "登录凭据已切换，但禁用/首选状态同步失败。请先核对两个账号，切勿直接重试 swap。",
				Details: M{"committed": true, "phase": "routing_state_swap_failed"}}
		}
		if len(warnings) > 0 {
			result["warnings"] = warnings
		}
	}
	return finalizeSwitch(tx.Record)
}

// Both native file operations have committed. Never present a journal
// failure as an invitation to repeat a swap.
func finalizeSwitch(record paths.Record) error {
	if e := record("completed", ""); e != nil {
		_ = record("failed", "")
		return &wire.Error{Status: 500, Message: "登录凭据文件已切换，但切换日志写入失败。请先核对两个账号，切勿直接重试 swap。",
			Details: M{"committed": true, "phase": "journal_finalize_failed"}}
	}
	return nil
}

func changeError(stage string, rolledBack, pending bool, msg string) error {
	return &wire.Error{Status: 500, Message: msg, Details: M{"stage": stage, "rolledBack": rolledBack, "cleanupPending": pending}}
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
		return nil, wire.Bad("目标槽位或目录已存在或被默认槽位占用")
	}
	change, e := s.State.PrepareChange(slot, target, id)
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
	stage := "metadata"
	e = s.records.Move(meta, slot, target)
	var warnings []string
	if e == nil {
		stage = "routing"
		warnings, e = change.Commit()
	}
	// Merge backup histories last: a completed merge cannot be split safely.
	if e == nil && migrate != nil {
		stage = "backups"
		e = migrate()
	}
	if e != nil {
		s.invalidate(slot)
		s.invalidate(target)
		rolledBack := false
		if now, _ := paths.ID(dest); now == id && !paths.Exists(src) && os.Rename(dest, src) == nil {
			rolledBack = change.Rollback() == nil
			if stage != "metadata" && s.records.Restore(meta) != nil {
				rolledBack = false
			}
		}
		message := "重命名失败，请核对槽位目录、调度文件和备份。"
		if rolledBack {
			message = "重命名失败，槽位目录与调度状态已回滚。"
		}
		if stage == "backups" {
			message += "请核对备份目录。"
		}
		return nil, changeError(stage, rolledBack, !rolledBack || stage == "backups", message)
	}
	prev := s.cache[slot]
	s.invalidate(slot)
	s.invalidate(target)
	if prev != nil && prev.id == paths.Key(dest) && prev.data["stale"] != true && prev.expires.After(time.Now()) {
		// Keep the fresh payload but start a new history for the renamed slot.
		prev.history = &ProbeHistory{switched: prev.history.switched, identitySince: prev.history.identitySince, identity: prev.history.identity}
		s.cache[target] = prev
	}
	return M{"ok": true, "oldSlot": slot, "slot": target, "home": dest, "warnings": warnings}, nil
}

func (s *Service) Delete(slot, confirm string, backups, logout bool, expected ...string) (M, error) {
	binding, e := s.bind(slot, first(expected))
	if e != nil {
		return nil, e
	}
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
	change, e := s.State.PrepareChange(slot, "", id)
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
	if e = s.verify(slot, binding); e != nil {
		return nil, e
	}
	if logout {
		if now, _ := paths.Real(src, primary); now != id {
			return nil, wire.Deny("槽位目录已变化")
		}
		auth := filepath.Join(src, "auth.json")
		if paths.Exists(auth) && !paths.Link(auth) {
			if e = s.logoutLocked(slot); e != nil {
				return nil, e
			}
			meta, e = s.records.Metadata()
			if e != nil {
				return nil, e
			}
		}
	}
	if e = paths.Tree(src, primary, id, false); e != nil {
		return nil, e
	}
	if _, now, e := s.P.Mutable(slot); e != nil || now != id {
		return nil, wire.Deny("槽位目录已变化")
	}
	s.invalidate(slot)
	if e = paths.Tree(src, primary, id, true); e != nil {
		return nil, changeError("directory", false, true, "删除过程已中断，目录可能仅部分删除，请核对剩余文件。")
	}
	incomplete := func(stage string) (M, error) {
		return nil, changeError(stage, false, true, "槽位目录已删除，但清理未完成，请检查调度文件、切换记录和备份。")
	}
	if e = s.records.Move(meta, slot, ""); e != nil {
		return incomplete("metadata")
	}
	warnings, e := change.Commit()
	if e != nil {
		return incomplete("routing")
	}
	if backup != "" {
		current, e := s.Config.Existing(slot)
		if e != nil || current != backup || paths.Tree(backup, primary, bid, true) != nil {
			return incomplete("backups")
		}
	}
	return M{"ok": true, "slot": slot, "deleted": true, "warnings": warnings}, nil
}

func (s *Service) SetAccountAge(slot, date string, expected ...string) (M, error) {
	if date != "" && !validDate(date, time.Now().Format(time.DateOnly)) {
		return nil, wire.Bad("起始日期须为 2020-01-01 至今天的有效日期，格式为 YYYY-MM-DD")
	}
	return s.editAccount(slot, first(expected), func(j *job) (M, error) {
		edit := j.age
		edit.manual = &date
		ages, e := s.updateAges(edit)
		if e != nil {
			return nil, e
		}
		age := ages[edit.key].view(time.Now())
		if age == nil {
			// A manual-only record can be cleared while live probes are unavailable.
			return M{"accountAge": nil}, nil
		}
		return age, nil
	})
}

func (s *Service) editAccount(slot, ref string, save func(*job) (M, error)) (M, error) {
	if _, e := s.P.Require(slot); e != nil {
		return nil, wire.Bad("槽位不存在或不可用，请选择真实槽位目录")
	}
	j, e := s.accountJob(slot, ref)
	if e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l, e := s.State.Lock()
	if e != nil {
		return nil, e
	}
	defer l.Close()
	if e = s.verify(slot, j); e != nil {
		return nil, e
	}
	return save(j)
}

func first(values []string) string {
	if len(values) > 0 {
		return values[0]
	}
	return ""
}

func (s *Service) bind(slot, ref string) (*job, error) {
	if ref == "" {
		return nil, nil
	}
	return s.accountJob(slot, ref)
}

// Probe before taking the mutation locks. Only an identity from the current
// account/read can satisfy a client reference, never a last-good fallback.
func (s *Service) accountJob(slot, ref string) (*job, error) {
	_, jobs, e := s.plan(ref != "", slot, false)
	if errors.Is(e, os.ErrNotExist) {
		return nil, wire.Bad("找不到该槽位")
	}
	if e != nil {
		return nil, e
	}
	j := jobs[0]
	<-j.done
	if ref != "" && (j.verified == "" || j.verified[:16] != ref || j.age.key != j.verified) {
		return nil, wire.Conflict("槽位账号已变化或无法确认，请刷新后重试")
	}
	return j, nil
}

// Called under mu and state.flock, immediately before the write.
func (s *Service) verify(slot string, j *job) error {
	if j == nil {
		return nil
	}
	home, e := s.P.Require(slot)
	if e != nil || s.cache[slot] != j || j.id != paths.Key(home) {
		return wire.Conflict("槽位已变化，请刷新后重试")
	}
	auth, e := os.Lstat(filepath.Join(home, "auth.json"))
	missing := errors.Is(e, os.ErrNotExist) && errors.Is(j.authErr, os.ErrNotExist)
	if !missing && (e != nil || j.authErr != nil || !os.SameFile(auth, j.auth) || auth.Size() != j.auth.Size() || !auth.ModTime().Equal(j.auth.ModTime())) {
		return wire.Conflict("登录凭据已变化，请刷新后重试")
	}
	cutoffs, _, e := s.records.Snapshot()
	if e != nil || math.IsInf(cutoffs[slot], 1) || cutoffs[slot] != j.history.switched {
		return wire.Conflict("无法确认槽位账号切换记录，请检查后刷新重试")
	}
	if e = s.checkLogin(map[string]string{slot: ""}); e != nil {
		return e
	}
	if j.age.key == "" || j.verified != j.age.key {
		return wire.Conflict("槽位未登录或无法确认账号，请登录后刷新")
	}
	return nil
}
