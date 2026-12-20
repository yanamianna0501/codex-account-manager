// Package switchstate stores only transaction metadata, never login material.
package switchstate

import (
	"encoding/json"
	"maps"
	"math"
	"path/filepath"
	"strings"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

type M = wire.Object
type Store struct{ P paths.Paths }

const meta = "slot_meta.json"
const journal = "switch_journal.json"

func (s Store) load(name string, v any) error {
	if !paths.Exists(s.P.Manager) {
		return nil
	}
	if e := paths.Private(s.P.Manager); e != nil {
		return e
	}
	path := filepath.Join(s.P.Manager, name)
	if !paths.Exists(path) {
		return nil
	}
	raw, e := paths.Read(path)
	if e != nil {
		return e
	}
	return wire.Decode(strings.NewReader(raw), v)
}

func (s Store) save(name string, v any) error {
	if e := paths.Private(s.P.Manager); e != nil {
		return e
	}
	data, e := json.Marshal(v)
	if e != nil {
		return e
	}
	return paths.Write(filepath.Join(s.P.Manager, name), string(data)+"\n")
}

func (s Store) Metadata() (M, error) {
	data := M{}
	if e := s.load(meta, &data); e != nil {
		return nil, e
	}
	if data == nil {
		return nil, wire.Bad("槽位切换记录格式无效")
	}
	for k, v := range data {
		if !paths.Valid(k) || math.IsNaN(wire.Num(wire.Obj(v)["authSwitchedAt"])) {
			return nil, wire.Bad("槽位切换时间无效")
		}
	}
	return data, nil
}

// RecordAuth advances the cutoff independently of account/read succeeding.
func (s Store) RecordAuth(slot string) error {
	data, e := s.Metadata()
	if e != nil {
		return e
	}
	data[slot] = M{"authSwitchedAt": wire.Now()}
	return s.save(meta, data)
}

func (s Store) Move(data M, slot, target string) error {
	if data[slot] == nil && data[target] == nil {
		return nil
	}
	next := maps.Clone(data)
	delete(next, slot)
	delete(next, target)
	if target != "" && data[slot] != nil {
		next[target] = data[slot]
	}
	return s.save(meta, next)
}

func (s Store) Restore(data M) error { return s.save(meta, data) }
func (s Store) entries(n int) ([]M, error) {
	items := []M{}
	if e := s.load(journal, &items); e != nil {
		return nil, e
	}
	if items == nil {
		return nil, wire.Bad("切换日志格式无效")
	}
	for _, item := range items {
		if item == nil {
			return nil, wire.Bad("切换日志格式无效")
		}
	}
	return items[max(0, len(items)-n):], nil
}

// Journal returns the newest transaction records first for maintenance views.
func (s Store) Journal(limit int) ([]M, error) {
	if limit < 1 {
		limit = 1
	}
	if limit > 20 {
		limit = 20
	}
	items, err := s.entries(limit)
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}
	return items, nil
}

func (s Store) Snapshot() (map[string]float64, any, error) {
	m, e := s.Metadata()
	if e != nil {
		return nil, nil, e
	}
	entries, e := s.entries(20)
	if e != nil {
		return nil, nil, e
	}
	cutoff := map[string]float64{}
	for k, v := range m {
		cutoff[k] = wire.Num(wire.Obj(v)["authSwitchedAt"])
	}
	pending := map[string]bool{}
	last := ""
	for _, entry := range entries {
		names := []string{"acc1"}
		if k := wire.Str(entry["slot"]); entry["mode"] == "swap" && paths.Valid(k) {
			names = append(names, k)
		}
		last = wire.Str(entry["stage"])
		for _, k := range names {
			switch last {
			case "completed":
				delete(pending, k)
			case "rolled_back":
				// Restored the prior state, including any earlier uncertainty.
			default:
				// A failed or unrecognized stage cannot authorize an offline read.
				pending[k] = true
			}
		}
	}
	for k := range pending {
		cutoff[k] = math.Inf(1)
	}
	var warning any
	if len(pending) > 0 || last == "failed" {
		warning = "有账号切换未完成，请核对 acc1 和来源槽位的登录状态。"
	} else if last == "rolled_back" {
		warning = "最近一次账号切换已回滚，原登录状态已恢复。"
	}
	return cutoff, warning, nil
}

type SwitchRecord struct {
	store           Store
	entries         []M
	original, entry M
	Stage           string
}

func (s Store) Begin(slot, mode string) (*SwitchRecord, error) {
	entries, e := s.entries(19)
	if e != nil {
		return nil, e
	}
	m, e := s.Metadata()
	if e != nil {
		return nil, e
	}
	item := M{"id": paths.Random(), "startedAt": wire.Now(), "slot": slot, "mode": mode, "backupName": nil, "error": nil}
	return &SwitchRecord{store: s, entries: append(entries, item), original: m, entry: item}, nil
}

func (t *SwitchRecord) Record(stage, backup string) error {
	if backup != "" {
		t.entry["backupName"] = backup
	}
	now := wire.Now()
	switch stage {
	case "primary_replaced", "completed":
		updated := maps.Clone(t.original)
		updated["acc1"] = M{"authSwitchedAt": now}
		if t.entry["mode"] == "swap" {
			updated[wire.Str(t.entry["slot"])] = updated["acc1"]
		}
		if e := t.store.save(meta, updated); e != nil {
			return e
		}
	case "rolled_back":
		if e := t.store.Restore(t.original); e != nil {
			return e
		}
		t.entry["error"] = "账号切换失败，已回滚"
	case "failed":
		t.entry["error"] = "账号切换未完成"
	}
	t.Stage = stage
	t.entry["stage"] = stage
	t.entry["updatedAt"] = now
	return t.store.save(journal, t.entries)
}
