package service

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/lock"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

type slotIndexEntry struct {
	AccountName string `json:"accountName"`
	AccountRef  string `json:"accountRef"`
}
type slotIndexFile struct {
	SchemaVersion int                       `json:"schemaVersion"`
	UpdatedAt     int64                     `json:"updatedAt"`
	Slots         map[string]slotIndexEntry `json:"slots"`
}

func (s *Service) updateSlotAccountIndex(slots []M, jobs []*job, only string) error {
	if err := paths.Private(s.P.Manager); err != nil {
		return err
	}
	entries := map[string]slotIndexEntry{}
	for i, item := range slots {
		if i >= len(jobs) || item["symlink"] == true && item["slot"] == item["canonical"] || jobs[i].data["loggedIn"] != true || jobs[i].age.key == "" {
			continue
		}
		entries[wire.Str(item["canonical"])] = slotIndexEntry{AccountName: wire.Str(item["accountName"]), AccountRef: jobs[i].age.key[:16]}
	}
	path := filepath.Join(s.P.Manager, "slot_account_names.json")
	l, err := lock.Acquire(filepath.Join(s.P.Manager, "slot_account_names.flock"), true)
	if err != nil {
		return err
	}
	defer l.Close()
	old := slotIndexFile{}
	if paths.Exists(path) {
		raw, e := paths.Read(path)
		if e != nil {
			return e
		}
		if wire.Decode(strings.NewReader(raw), &old) != nil || old.Slots == nil {
			old.Slots = map[string]slotIndexEntry{}
		}
	}
	// A single-account refresh cannot invalidate other names. Dispatch and
	// the sessions drawer both need the full index to detect ambiguities.
	if only != "" && old.SchemaVersion == 1 {
		for slot, entry := range old.Slots {
			if slot != only {
				entries[slot] = entry
			}
		}
	}
	if reflect.DeepEqual(old.Slots, entries) && old.SchemaVersion == 1 {
		return nil
	}
	next := slotIndexFile{SchemaVersion: 1, UpdatedAt: time.Now().Unix(), Slots: entries}
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	return paths.Write(path, string(raw)+"\n")
}

func (s *Service) updateSlotIndexName(slot, ref, name string) error {
	if err := paths.Private(s.P.Manager); err != nil {
		return err
	}
	path := filepath.Join(s.P.Manager, "slot_account_names.json")
	l, err := lock.Acquire(filepath.Join(s.P.Manager, "slot_account_names.flock"), true)
	if err != nil {
		return err
	}
	defer l.Close()
	data := slotIndexFile{SchemaVersion: 1, Slots: map[string]slotIndexEntry{}}
	if paths.Exists(path) {
		raw, e := paths.Read(path)
		if e != nil {
			return e
		}
		if wire.Decode(strings.NewReader(raw), &data) != nil || data.Slots == nil {
			data.Slots = map[string]slotIndexEntry{}
		}
	}
	entry := data.Slots[slot]
	entry.AccountRef = ref[:16]
	entry.AccountName = name
	if name == "" {
		entry.AccountName = ""
	}
	data.Slots[slot] = entry
	data.UpdatedAt = time.Now().Unix()
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return paths.Write(path, string(raw)+"\n")
}
