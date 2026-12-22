package service

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	tk "github.com/yanamianna0501/codex-account-manager/internal/testkit"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

func migration(t *testing.T) (*Service, string) {
	t.Helper()
	p := tk.Home(t)
	p.Priority = "acc20, acc2"
	p.Disabled = "acc2\tacc3"
	s := New(p)
	t.Cleanup(s.Close)
	st := s.State
	_, e := st.Inventory()
	tk.Must(t, e)
	tk.Write(t, st.Priority, "# order\nacc3\n acc2  # first\nacc2 # duplicate\nacc20\nacc1\n")
	tk.Write(t, st.Disabled, "# disabled\nacc2 # manual\n\nacc3 # untouched\nacc2\n")
	tk.Write(t, st.Pref, "acc2\n")
	tk.Write(t, filepath.Join(st.Cooldowns, "acc2"), "9999999999\n100\n")
	for _, n := range []string{"acc2", "acc20"} {
		tk.Write(t, filepath.Join(st.Leases, n+"@99999999.old.lease"), "")
	}
	tk.Write(t, filepath.Join(p.Slot("acc2"), "config.toml"), `model="old"`)
	d, e := s.ConfigOp("acc2", "quick", M{"changes": M{"model": "new"}})
	tk.Must(t, e)
	_, e = s.Overview(false, "", false)
	tk.Must(t, e)
	return s, filepath.Join(p.Manager, "config-backups", "acc2", wire.Str(d["backup"]))
}

func assertChanged(t *testing.T, s *Service, result M) {
	t.Helper()
	tk.Equal(t, result["ok"], true)
	tk.Equal(t, len(result["warnings"].([]string)), 2)
	tk.Equal(t, paths.Exists(s.P.Slot("acc2")), false)
	tk.Equal(t, s.cache["acc2"] == nil, true)
	tk.Equal(t, paths.Exists(filepath.Join(s.State.Cooldowns, "acc2")), false)
	files, e := os.ReadDir(s.State.Leases)
	tk.Must(t, e)
	tk.Equal(t, len(files), 1)
	tk.Equal(t, files[0].Name(), "acc20@99999999.old.lease")
	tk.Mode(t, s.State.Priority, 0600)
	tk.Mode(t, s.State.Disabled, 0600)
}

func TestRenameStateAndCache(t *testing.T) {
	s, backup := migration(t)
	st := s.State
	tk.Link(t, s.P.Slot("acc2"), s.P.Slot("work"))
	name := "team.A_2-x"
	tk.Write(t, st.Priority, tk.Text(t, st.Priority)+"work # alias\n"+name+"\n")
	id := paths.Key(s.P.Slot("acc2"))
	result, e := s.Rename("acc2", name)
	tk.Must(t, e)
	assertChanged(t, s, result)
	dest := s.P.Slot(name)
	tk.Equal(t, paths.Key(dest), id)
	tk.Equal(t, tk.Text(t, st.Priority), "# order\nacc3\n team.A_2-x  # first\n# duplicate\nacc20\nacc1\n# alias\n")
	tk.Equal(t, tk.Text(t, st.Disabled), "# disabled\nteam.A_2-x # manual\n\nacc3 # untouched\n")
	tk.Equal(t, tk.Text(t, st.Pref), name+"\n")
	tk.Equal(t, tk.Text(t, filepath.Join(st.Cooldowns, name)), "9999999999\n100\n")
	tk.Equal(t, tk.Text(t, filepath.Join(s.P.Manager, "config-backups", name, filepath.Base(backup))), `model="old"`)
	item, e := s.Overview(false, name, false)
	tk.Must(t, e)
	tk.Equal(t, item["canonical"], name)
	tk.Equal(t, item["home"], dest)
	tk.Equal(t, strings.Contains(wire.Str(item["command"]), dest), true)
	tk.Equal(t, strings.Count(tk.Text(t, filepath.Join(dest, "calls")), "account/read"), 1)
	s.probe = func(string, float64) M { return M{"warning": "no quota"} }
	item, e = s.Overview(true, name, false)
	tk.Must(t, e)
	tk.Equal(t, item["lastGoodAt"], nil)
}

func TestRenameBackupMergeAndLongestCooldown(t *testing.T) {
	s, backup := migration(t)
	folder := filepath.Join(s.P.Manager, "config-backups", "next")
	tk.Must(t, paths.Private(folder))
	collision := filepath.Join(folder, filepath.Base(backup))
	tk.Write(t, collision, "existing")
	tk.Write(t, filepath.Join(folder, ".lock"), "")
	later := filepath.Join(s.State.Cooldowns, "next")
	tk.Write(t, later, "10000000000\n200\n")
	_, e := s.Rename("acc2", "next")
	tk.Must(t, e)
	tk.Equal(t, tk.Text(t, later), "10000000000\n200\n")
	tk.Equal(t, paths.Exists(filepath.Dir(backup)), false)
	tk.Equal(t, tk.Text(t, collision), "existing")
	files, e := os.ReadDir(folder)
	tk.Must(t, e)
	tk.Equal(t, len(files), 3)
	earlier := filepath.Join(s.State.Cooldowns, "last")
	tk.Write(t, earlier, "9999999999\n")
	result, e := s.Rename("next", "last")
	tk.Must(t, e)
	tk.Equal(t, tk.Text(t, earlier), "10000000000\n200\n")
	tk.Equal(t, result["warnings"], []string{})
}

func TestDeletePreservesHistoryAndLinkTargets(t *testing.T) {
	s, backup := migration(t)
	a, b := s.P.Slot("acc1"), s.P.Slot("acc2")
	tk.Link(t, a, filepath.Join(b, "rules"))
	outside := filepath.Join(a, "keep")
	tk.Write(t, outside, "safe")
	tk.Link(t, outside, filepath.Join(b, "link"))
	result, e := s.Delete("acc2", "acc2", false, false)
	tk.Must(t, e)
	assertChanged(t, s, result)
	tk.Equal(t, tk.Text(t, outside), "safe")
	tk.Equal(t, tk.Text(t, backup), `model="old"`)
	tk.Equal(t, paths.Exists(s.State.Pref), false)
	tk.Equal(t, tk.Text(t, s.State.Priority), "# order\nacc3\n # first\n# duplicate\nacc20\nacc1\n")
	tk.Equal(t, tk.Text(t, s.State.Disabled), "# disabled\n# manual\n\nacc3 # untouched\n")
}

func TestDeleteBackupsOptIn(t *testing.T) {
	s, backup := migration(t)
	tk.Link(t, s.P.Slot("acc3"), filepath.Join(filepath.Dir(backup), "link"))
	_, e := s.Delete("acc2", "acc2", true, false)
	tk.Must(t, e)
	tk.Equal(t, paths.Exists(filepath.Dir(backup)), false)
	tk.Equal(t, paths.Exists(s.P.Slot("acc3")), true)
}

func TestUnsafeStateAbortsMutation(t *testing.T) {
	s := fixture(t)
	b := s.P.Slot("acc2")
	folder := filepath.Join(s.P.Manager, "config-backups")
	tk.Must(t, paths.Private(folder))
	bad := filepath.Join(folder, "acc2")
	tk.Link(t, s.P.Slot("acc3"), bad)
	check := func() {
		_, e := s.Delete("acc2", "acc2", true, false)
		tk.Code(t, e, 403)
		_, e = s.Rename("acc2", "test")
		tk.Code(t, e, 403)
		tk.Equal(t, paths.Exists(b), true)
	}
	check()
	tk.Must(t, os.Remove(bad))
	tk.Link(t, s.State.Pref, s.State.Priority)
	check()
}

func TestDeleteCredentialsAndAutoLogout(t *testing.T) {
	s := fixture(t)
	b := s.P.Slot("acc2")
	auth := filepath.Join(b, "auth.json")
	tk.Empty(t, auth, 0)
	_, e := s.Delete("acc2", "acc2", false, false)
	tk.Code(t, e, 403)
	fail := filepath.Join(b, "logout-error")
	tk.Write(t, fail, "")
	_, e = s.Delete("acc2", "acc2", false, true)
	tk.Code(t, e, 502)
	tk.Must(t, os.Remove(fail))
	_, e = s.Delete("acc2", "acc2", false, true)
	tk.Code(t, e, 403)
	tk.Write(t, filepath.Join(b, "remove-placeholder"), "")
	_, e = s.Delete("acc2", "acc2", false, true)
	tk.Must(t, e)
	tk.Equal(t, paths.Exists(b), false)
}

func TestSwitchOpaqueCopySwapRetention(t *testing.T) {
	s := fixture(t)
	a, b := s.P.Slot("acc1"), s.P.Slot("acc2")
	dst, src := filepath.Join(a, "auth.json"), filepath.Join(b, "auth.json")
	tk.Empty(t, dst, 256)
	tk.Empty(t, src, 3)
	other := map[string]os.FileInfo{}
	for _, home := range []string{a, b} {
		for _, name := range []string{"config.toml", "plugins", "mcp_servers", "projects", "sessions", ".codex-global-state.json"} {
			path := filepath.Join(home, name)
			tk.Write(t, path, "# keep")
			info, e := os.Stat(path)
			tk.Must(t, e)
			other[path] = info
		}
	}
	_, e := s.Activate("acc2", "swap", false)
	tk.Must(t, e)
	size := func(path string) int64 { f, e := os.Stat(path); tk.Must(t, e); tk.Mode(t, path, 0600); return f.Size() }
	tk.Equal(t, size(dst), int64(3))
	tk.Equal(t, size(src), int64(256))
	folder := filepath.Join(s.P.Manager, "auth-backups")
	entries, e := os.ReadDir(folder)
	tk.Must(t, e)
	tk.Equal(t, len(entries), 1)
	backup := filepath.Join(folder, entries[0].Name())
	tk.Equal(t, size(backup), int64(256))
	before, e := os.Stat(src)
	tk.Must(t, e)
	for range 11 {
		_, e = s.Activate("acc2", "copy", false)
		tk.Must(t, e)
	}
	after, e := os.Stat(src)
	tk.Must(t, e)
	tk.Equal(t, os.SameFile(before, after), true)
	tk.Equal(t, after.ModTime(), before.ModTime())
	tk.Equal(t, size(dst), int64(256))
	entries, e = os.ReadDir(folder)
	tk.Must(t, e)
	tk.Equal(t, len(entries), 10)
	tk.Equal(t, paths.Exists(backup), false)
	for path, info := range other {
		current, e := os.Stat(path)
		tk.Must(t, e)
		tk.Equal(t, os.SameFile(info, current), true)
	}
}

func TestSwitchFirstLoginAndKeyring(t *testing.T) {
	s := fixture(t)
	a, b := s.P.Slot("acc1"), s.P.Slot("acc2")
	config := func(home string, raw string) { tk.Write(t, filepath.Join(home, "config.toml"), raw) }
	const keyring = `cli_auth_credentials_store="keyring"`
	config(b, keyring)
	check := func(mode, want string) {
		_, e := s.Activate("acc2", mode, false)
		tk.Code(t, e, 400)
		tk.Equal(t, strings.Contains(e.Error(), want), true)
	}
	check("swap", "来源")
	check("copy", "来源")
	config(b, "[profile]\n"+keyring)
	config(a, keyring)
	check("swap", "acc1")
	check("copy", "acc1")
	dst, src := filepath.Join(a, "auth.json"), filepath.Join(b, "auth.json")
	tk.Empty(t, src, 0)
	config(a, "")
	_, e := s.Activate("acc2", "swap", false)
	tk.Must(t, e)
	tk.Equal(t, paths.Exists(dst), true)
	tk.Equal(t, paths.Exists(src), false)
	tk.Equal(t, paths.Exists(filepath.Join(s.P.Manager, "auth-backups")), false)
	tk.Empty(t, src, 0)
	config(a, keyring)
	check("swap", "keyring")
	_, e = s.Activate("acc2", "copy", false)
	tk.Must(t, e)
}

func TestSwitchCutoffSurvivesRestartRenameDelete(t *testing.T) {
	s := fixture(t)
	rollout := func(home string, stamp float64) {
		dir := filepath.Join(home, "sessions", "2026", "12", "01")
		tk.Must(t, os.MkdirAll(dir, 0700))
		tk.Write(t, filepath.Join(dir, "rollout-demo.jsonl"), fmt.Sprintf(`{"type":"event_msg","timestamp":%f,"payload":{"type":"token_count","rate_limits":{"primary":{"window_minutes":300,"used_percent":20}}}}`, stamp))
	}
	for _, name := range []string{"acc1", "acc2", "acc3"} {
		home := s.P.Slot(name)
		tk.Empty(t, filepath.Join(home, "auth.json"), 0)
		rollout(home, wire.Now()-10)
		tk.Write(t, filepath.Join(home, "no-limits"), "")
	}
	tk.Must(t, paths.Private(s.P.Manager))
	journal := filepath.Join(s.P.Manager, "switch_journal.json")
	tk.Write(t, journal, `[{"stage":"started","mode":"swap","slot":"acc2"}]`)
	check := func(svc *Service) {
		d, e := svc.Overview(true, "", false)
		tk.Must(t, e)
		for _, item := range d["slots"].([]M) {
			if item["slot"] == "acc3" {
				tk.Equal(t, item["quotaSource"], "rollout_cache")
			} else {
				tk.Equal(t, strings.Contains(wire.Str(item["probeError"]), "切换前"), true)
				tk.Equal(t, item["rateLimits"], nil)
			}
		}
	}
	check(s)
	_, e := s.Activate("acc2", "swap", false)
	tk.Must(t, e)
	tk.Equal(t, len(s.cache), 1)
	tk.Mode(t, filepath.Join(s.P.Manager, "slot_meta.json"), 0600)
	again := New(s.P)
	defer again.Close()
	check(again)
	rollout(s.P.Slot("acc2"), wire.Now())
	item, e := again.Overview(true, "acc2", false)
	tk.Must(t, e)
	tk.Equal(t, item["source"], "rollout_cache")
	m, e := s.records.Metadata()
	tk.Must(t, e)
	_, e = again.Rename("acc2", "work")
	tk.Must(t, e)
	moved, e := s.records.Metadata()
	tk.Must(t, e)
	tk.Equal(t, moved, M{"work": m["acc2"], "acc1": m["acc1"]})
	tk.Must(t, os.Remove(filepath.Join(s.P.Slot("work"), "auth.json")))
	_, e = again.Delete("work", "work", false, false)
	tk.Must(t, e)
	moved, e = s.records.Metadata()
	tk.Must(t, e)
	tk.Equal(t, moved, M{"acc1": m["acc1"]})
}

func TestUnsafeBackupAndFailedJournal(t *testing.T) {
	s := fixture(t)
	for _, slot := range []string{"acc1", "acc2"} {
		tk.Empty(t, filepath.Join(s.P.Slot(slot), "auth.json"), 0)
	}
	folder := filepath.Join(s.P.Manager, "auth-backups")
	tk.Must(t, paths.Private(folder))
	tk.Link(t, s.P.Slot("acc3"), filepath.Join(folder, "20261201T030000.000000Z_acc1.auth.bak"))
	_, e := s.Activate("acc2", "swap", false)
	tk.Code(t, e, 403)
	var entries []M
	tk.Must(t, json.Unmarshal([]byte(tk.Text(t, filepath.Join(s.P.Manager, "switch_journal.json"))), &entries))
	tk.Equal(t, entries[0]["stage"], "failed")
	tk.Equal(t, entries[0]["error"], "账号切换未完成")
}

func TestLoginAndLeaseConflicts(t *testing.T) {
	s := fixture(t)
	_, e := s.State.Inventory()
	tk.Must(t, e)
	tk.Link(t, s.P.Slot("acc2"), s.P.Slot("work"))
	for _, slot := range []string{"acc1", "acc2", "work"} {
		file := filepath.Join(s.State.Leases, fmt.Sprintf("%s@%d.live.lease", slot, os.Getpid()))
		tk.Write(t, file, "")
		_, e = s.Activate("acc2", "copy", false)
		tk.Code(t, e, 409)
		if slot != "acc1" {
			_, e = s.Rename("acc2", "new")
			tk.Code(t, e, 409)
			_, e = s.Delete("acc2", "acc2", false, false)
			tk.Code(t, e, 409)
		}
		tk.Must(t, os.Remove(file))
	}
	for _, slot := range []string{"acc1", "acc2"} {
		tk.Write(t, filepath.Join(s.P.Slot(slot), "pending"), "")
		session, e := s.Login(slot, "chatgpt")
		tk.Must(t, e)
		_, e = s.Activate("acc2", "swap", false)
		tk.Code(t, e, 409)
		tk.Code(t, s.Logout(slot), 409)
		_, e = s.Logins.Cancel(wire.Str(session["sessionId"]))
		tk.Must(t, e)
	}
	tk.Must(t, s.Logout("acc2"))
	tk.Equal(t, s.cache["acc2"] == nil, true)
}

func TestBrokenJournalFailsClosed(t *testing.T) {
	s := fixture(t)
	tk.Must(t, paths.Private(s.P.Manager))
	tk.Write(t, filepath.Join(s.P.Manager, "switch_journal.json"), "{")
	s.probe = func(string, float64) M {
		return M{"source": "rollout_cache", "snapshotTimestamp": time.Now().Unix(), "rateLimits": M{"fiveHour": M{"usedPercent": 1}}}
	}
	d, e := s.Overview(false, "", false)
	tk.Must(t, e)
	tk.Equal(t, d["switchWarning"] != nil, true)
	for _, slot := range d["slots"].([]M) {
		tk.Equal(t, slot["rateLimits"], nil)
	}
}

func TestFinalizeSwitchFailureIsCommitted(t *testing.T) {
	s := fixture(t)
	tx, e := s.records.Begin("acc2", "swap")
	tk.Must(t, e)
	tk.Must(t, tx.Record("primary_replaced", ""))
	err := finalizeSwitch(func(stage, backup string) error {
		if stage == "completed" {
			return os.ErrPermission
		}
		return tx.Record(stage, backup)
	})
	tk.Code(t, err, 500)
	tk.Equal(t, err.(*wire.Error).Details, M{"phase": "journal_finalize_failed", "committed": true})
	cutoffs, _, e := s.records.Snapshot()
	tk.Must(t, e)
	for _, name := range []string{"acc1", "acc2"} {
		tk.Equal(t, math.IsInf(cutoffs[name], 1), true)
	}
}

func TestSaveWarningInvalidatesCache(t *testing.T) {
	s := fixture(t)
	_, e := s.Overview(false, "acc2", false)
	tk.Must(t, e)
	folder := filepath.Join(s.P.Manager, "config-backups", "acc2")
	tk.Must(t, paths.Private(folder))
	// A directory masquerading as a backup makes listing fail after commit.
	tk.Must(t, os.Mkdir(filepath.Join(folder, "20240101T000000.000000Z.toml"), 0700))
	got, e := s.ConfigOp("acc2", "quick", M{"changes": M{"model": "new"}})
	tk.Must(t, e)
	tk.Equal(t, got["status"], "created")
	tk.Equal(t, got["warning"] != nil, true)
	tk.Equal(t, s.cache["acc2"] == nil, true)
	tk.Equal(t, tk.Text(t, filepath.Join(s.P.Slot("acc2"), "config.toml")), got["raw"])
}

func TestAuthEpochAndAgeIsolation(t *testing.T) {
	s := fixture(t)
	slot := "acc2"
	home := s.P.Slot(slot)
	dir := filepath.Join(home, "sessions", "2021", "01", "01")
	tk.Must(t, os.MkdirAll(dir, 0700))
	tk.Write(t, filepath.Join(dir, "rollout-test.jsonl"), "")
	id := "A"
	s.probe = func(string, float64) M {
		m := live(1, 2)
		m["accountId"] = id
		return m
	}
	tk.Equal(t, slotAge(t, s, slot)["startDate"], "2021-01-01")
	id = "B"
	tk.Equal(t, slotAge(t, s, slot)["source"], "firstSeen")
	epoch := func() float64 {
		cutoffs, _, e := s.records.Snapshot()
		tk.Must(t, e)
		return cutoffs[slot]
	}
	start := wire.Now()
	tk.Must(t, s.Logout(slot))
	logout := epoch()
	tk.Equal(t, logout >= start, true)
	info, e := s.Login(slot, "chatgpt")
	tk.Must(t, e)
	for range 200 {
		info, e = s.Logins.Get(wire.Str(info["sessionId"]))
		tk.Must(t, e)
		if info["status"] != "pending" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	tk.Equal(t, info["status"], "completed")
	tk.Equal(t, epoch() > logout, true)
	again := New(s.P)
	defer again.Close()
	id = "C"
	again.probe = s.probe
	tk.Equal(t, slotAge(t, again, slot)["source"], "firstSeen")
	again.probe = func(string, float64) M {
		return M{"source": "rollout_cache", "loggedIn": true, "accountId": id, "snapshotTimestamp": logout, "rateLimits": live(99, 99)["rateLimits"]}
	}
	again.Invalidate(slot)
	d, e := again.Overview(true, slot, false)
	tk.Must(t, e)
	tk.Equal(t, d["rateLimits"], nil)
}

func TestExpectedAccountRefFreshProbe(t *testing.T) {
	s := fixture(t)
	id := "A"
	s.probe = func(string, float64) M {
		m := live(1, 2)
		m["accountId"] = id
		return m
	}
	d, e := s.Overview(true, "acc2", false)
	tk.Must(t, e)
	id = "B"
	ref := wire.Str(d["accountRef"])
	tk.Code(t, s.Logout("acc2", ref), 409)
	tk.Equal(t, paths.Exists(filepath.Join(s.P.Slot("acc2"), "logged-out")), false)
}

func TestMalformedConfigRejectsSwitch(t *testing.T) {
	s := fixture(t)
	tk.Empty(t, filepath.Join(s.P.Slot("acc2"), "auth.json"), 9)
	for _, slot := range []string{"acc1", "acc2"} {
		file := filepath.Join(s.P.Slot(slot), "config.toml")
		tk.Write(t, file, "[broken")
		_, e := s.Activate("acc2", "copy", false)
		tk.Code(t, e, 400)
		tk.Equal(t, paths.Exists(filepath.Join(s.P.Slot("acc1"), "auth.json")), false)
		tk.Must(t, os.Remove(file))
	}
}

func TestFailedBackupMergeRollsBackRename(t *testing.T) {
	s, backup := migration(t)
	// Colliding non-TOML files require a timestamp prefix. Make the
	// resulting component too long to create during the final merge.
	name := strings.Repeat("x", 240)
	dest := filepath.Join(filepath.Dir(filepath.Dir(backup)), "next")
	tk.Must(t, paths.Private(dest))
	tk.Write(t, filepath.Join(filepath.Dir(backup), name), "old")
	tk.Write(t, filepath.Join(dest, name), "keep")
	prior := tk.Text(t, s.State.Priority)
	_, e := s.Rename("acc2", "next")
	tk.Code(t, e, 500)
	tk.Equal(t, e.(*wire.Error).Details, M{"stage": "backups", "rolledBack": true, "cleanupPending": true})
	tk.Equal(t, paths.Exists(s.P.Slot("acc2")), true)
	tk.Equal(t, paths.Exists(s.P.Slot("next")), false)
	tk.Equal(t, tk.Text(t, s.State.Priority), prior)
	tk.Equal(t, tk.Text(t, s.State.Pref), "acc2\n")
	tk.Equal(t, tk.Text(t, filepath.Join(s.State.Cooldowns, "acc2")), "9999999999\n100\n")
	tk.Equal(t, paths.Exists(filepath.Join(s.State.Cooldowns, "next")), false)
	tk.Equal(t, tk.Text(t, filepath.Join(dest, name)), "keep")
}

func TestExhaustedPinKeepsIntentAcrossBalance(t *testing.T) {
	s := fixture(t)
	tk.Must(t, s.State.Pin("acc3"))
	s.probe = func(name string, _ float64) M {
		if name == "acc3" {
			return live(0, 100)
		}
		return live(25, 25)
	}
	d, e := s.Overview(true, "", false)
	tk.Must(t, e)
	tk.Equal(t, d["preferred"], "acc3")
	tk.Equal(t, d["effectivePreferred"], nil)
	tk.Equal(t, d["preferredUnavailableReason"], "exhausted")
	tk.Equal(t, d["order"], []string{"acc1", "acc2", "acc3"})
	b, e := s.RunBalance(wire.Str(d["routingVersion"]))
	tk.Must(t, e)
	tk.Equal(t, b["lastOrder"], d["order"])
	tk.Equal(t, tk.Text(t, s.State.Pref), "acc3\n")
}

func routingFixture(t *testing.T) *Service {
	t.Helper()
	s := fixture(t)
	for _, n := range []string{"acc1", "acc2"} {
		tk.Empty(t, filepath.Join(s.P.Slot(n), "auth.json"), 3)
	}
	_, err := s.State.Inventory()
	tk.Must(t, err)
	return s
}

func TestActivateRoutingState(t *testing.T) {
	const keep = "# keep\n acc3 # untouched\n\n"
	for _, tc := range []struct{ mode, disabled, wantDisabled, pref, wantPref string }{
		{"swap", "acc1\n", "acc2\n", "acc1", "acc2"},
		{"swap", "acc2\n", "acc1\n", "acc2", "acc1"},
		{"swap", "acc1\nacc2\n", "acc1\nacc2\n", "acc3", "acc3"},
		{"swap", "", "", "acc3", "acc3"},
		{"copy", "acc2\n", "acc2\n", "acc2", "acc2"},
	} {
		t.Run(tc.mode+"-"+tc.pref, func(t *testing.T) {
			s := routingFixture(t)
			st := s.State
			tk.Write(t, st.Disabled, keep+tc.disabled)
			tk.Write(t, st.Pref, tc.pref+"\n")
			cd := func(name string) string { return filepath.Join(st.Cooldowns, name) }
			id := func(name string) string { return paths.Key(s.P.Slot(name)) }
			record := func(name, category string) string {
				return fmt.Sprintf(`{"category":%q,"identity":%q,"recorded_ns":1782197001123456789,"schema_version":2,"slot":%q,"until":9999999999}`, category, id(name), name)
			}
			a, b := "acc1", "acc2"
			tk.Write(t, cd(a), "9999999999\n123\n")
			tk.Write(t, cd("acc3"), "9999999998\n456\n")
			tk.Write(t, cd(id(a)+".json"), record(a, "hard_auth"))
			tk.Write(t, cd(id(b)+".json"), record(b, "soft_quota"))
			_, err := s.Activate("acc2", tc.mode, false)
			tk.Must(t, err)
			tk.Equal(t, tk.Text(t, st.Disabled), keep+tc.wantDisabled)
			tk.Equal(t, tk.Text(t, st.Pref), tc.wantPref+"\n")
			if tc.mode == "swap" {
				a, b = b, a
			}
			tk.Equal(t, tk.Text(t, cd(a)), "9999999999\n123\n")
			tk.Equal(t, paths.Exists(cd(b)), false)
			tk.Equal(t, tk.Text(t, cd("acc3")), "9999999998\n456\n")
			tk.Equal(t, tk.Text(t, cd(id(a)+".json")), record(a, "hard_auth"))
			tk.Equal(t, tk.Text(t, cd(id(b)+".json")), record(b, "soft_quota"))
		})
	}
}

func TestSwapRoutingAliasesAndEnv(t *testing.T) {
	s := routingFixture(t)
	tk.Link(t, s.P.Slot("acc1"), s.P.Slot("main"))
	tk.Link(t, s.P.Slot("acc2"), s.P.Slot("work"))
	s.State.P.Disabled = "main"
	tk.Write(t, s.State.Disabled, "work # alias\nacc2\nacc3")
	tk.Write(t, s.State.Pref, "main\n")
	cd := func(n string) string { return filepath.Join(s.State.Cooldowns, n) }
	tk.Write(t, cd("work"), "9999999999\n123\n")
	tk.Write(t, cd("acc2"), "9999999999\n100\n")
	tk.Write(t, cd("acc1"), "9999999998\n101\n")
	result, err := s.Activate("acc2", "swap", false)
	tk.Must(t, err)
	tk.Equal(t, strings.Contains(fmt.Sprint(result["warnings"]), "CODEX_DISABLED"), true)
	tk.Equal(t, tk.Text(t, s.State.Disabled), "acc3\nacc1\n")
	tk.Equal(t, tk.Text(t, s.State.Pref), "acc2\n")
	tk.Equal(t, tk.Text(t, cd("acc1")), "9999999999\n123\n")
	tk.Equal(t, tk.Text(t, cd("acc2")), "9999999998\n101\n")
	tk.Equal(t, paths.Exists(cd("work")), false)
}

func TestSwapRoutingFailureIsCommitted(t *testing.T) {
	s := routingFixture(t)
	tk.Write(t, s.State.Disabled, "acc2\n")
	tk.Must(t, os.Mkdir(s.State.Pref, 0700))
	_, err := s.Activate("acc2", "swap", false)
	tk.Code(t, err, 500)
	tk.Equal(t, err.(*wire.Error).Details, M{"committed": true, "phase": "routing_state_swap_failed"})
	tk.Equal(t, err.Error(), "登录凭据已切换，但禁用/首选状态同步失败。请先核对两个账号，切勿直接重试 swap。")
	tk.Equal(t, tk.Text(t, s.State.Disabled), "acc2\n")
	cutoffs, _, err := s.records.Snapshot()
	tk.Must(t, err)
	for _, n := range []string{"acc1", "acc2"} {
		tk.Equal(t, cutoffs[n] > 0 && !math.IsInf(cutoffs[n], 1), true)
	}
}

func TestSwapSingleIdentityCooldown(t *testing.T) {
	s := routingFixture(t)
	id := func(n string) string { return paths.Key(s.P.Slot(n)) }
	cd := func(n string) string { return filepath.Join(s.State.Cooldowns, id(n)+".json") }
	record := func(n string) string {
		return fmt.Sprintf(`{"generation":9007199254740993,"identity":%q,"schema_version":2,"slot":%q,"until":9999999999}`, id(n), n)
	}
	tk.Write(t, cd("acc2"), record("acc2"))
	tk.Write(t, cd("acc3"), record("acc3"))
	_, err := s.Activate("acc2", "swap", false)
	tk.Must(t, err)
	tk.Equal(t, paths.Exists(cd("acc2")), false)
	tk.Equal(t, tk.Text(t, cd("acc1")), record("acc1"))
	tk.Equal(t, tk.Text(t, cd("acc3")), record("acc3"))
}
