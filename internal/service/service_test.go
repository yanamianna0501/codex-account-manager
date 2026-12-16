package service

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	tk "github.com/yanamianna0501/codex-account-manager/internal/testkit"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

func TestMain(m *testing.M) { tk.TestHelperProcess(); os.Exit(m.Run()) }
func fixture(t *testing.T) *Service {
	t.Helper()
	s := New(tk.Home(t))
	t.Cleanup(s.Close)
	return s
}

func live(five, week int) M {
	return M{"loggedIn": true, "source": "rpc", "rateLimits": M{"fiveHour": M{"usedPercent": five}, "weekly": M{"usedPercent": week}}}
}

func TestLastGoodRecoveryAndTimestamps(t *testing.T) {
	h := &ProbeHistory{}
	data := live(70, 60)
	data["refreshedAt"] = 100
	data["accountId"] = "a"
	data["usage"] = M{"tokens": 99}
	tk.Equal(t, h.Observe(data)["stale"], false)
	for _, bad := range []M{
		{"warning": "retry"},
		{"warning": "offline", "source": "rollout_cache", "snapshotTimestamp": wire.Now(), "refreshedAt": 150},
		{"loggedIn": true, "warning": "slow", "refreshedAt": 200},
	} {
		result := h.Observe(bad)
		tk.Equal(t, result["stale"], true)
		tk.Equal(t, result["lastGoodAt"], 100)
		tk.Equal(t, result["probeError"], bad["warning"])
		tk.Equal(t, result["quotaSource"], "rpc")
		tk.Equal(t, result["usage"], data["usage"])
		tk.Equal(t, result["rateLimits"], data["rateLimits"])
		if bad["refreshedAt"] != nil {
			tk.Equal(t, result["lastAttemptAt"], bad["refreshedAt"])
		}
	}
	data["refreshedAt"] = 250
	good := h.Observe(data)
	tk.Equal(t, good["lastGoodAt"], 250)
	tk.Equal(t, good["probeError"], nil)
	tk.Equal(t, h.failures, 0)
}

func TestIdentityChangeInvalidates(t *testing.T) {
	for _, pair := range [][2]M{
		{{"accountId": "a"}, {"accountId": "b"}},
		{{"account": M{"accountId": "a"}}, {"account": M{"accountId": "b"}}},
		{{"workspaceRouting": M{"chatgptAccountId": "a"}}, {"accountId": "b"}},
		{{"account": M{"email": "one"}}, {"account": M{"email": "two"}}},
		{{"account": M{"workspaceName": "a"}}, {"account": M{"workspaceName": "b"}}},
		{{"account": M{"id": "1"}}, {"account": M{"id": "2"}}},
		{{"userId": "old"}, {"userId": "new"}}, {{}, {"loggedIn": false}},
	} {
		h := &ProbeHistory{}
		old := live(10, 20)
		maps.Copy(old, pair[0])
		h.Observe(old)
		next := M{"loggedIn": true, "warning": "offline"}
		maps.Copy(next, pair[1])
		for _, data := range []M{next, {"warning": "retry"}} {
			d := h.Observe(data)
			tk.Equal(t, d["lastGoodAt"], nil)
			tk.Equal(t, d["rateLimits"], nil)
			tk.Equal(t, h.minimum() > 0, true)
		}
	}
}

func TestBackoffCapAndManualBypass(t *testing.T) {
	h := &ProbeHistory{}
	for _, want := range []int{10, 20, 40, 80, 160, 300, 300} {
		h.Observe(M{"warning": "again"})
		tk.Equal(t, int(time.Until(h.retry).Round(time.Second).Seconds()), want)
	}
	s := fixture(t)
	var calls atomic.Int32
	s.probe = func(string, float64) M {
		if calls.Add(1) > 3 {
			return live(1, 2)
		}
		return M{"warning": "again"}
	}
	refresh := func(slot string, automatic bool) { _, e := s.Overview(true, slot, automatic); tk.Must(t, e) }
	refresh("acc2", false)
	refresh("acc2", true)
	tk.Equal(t, calls.Load(), int32(1))
	refresh("acc1", true)
	refresh("acc2", false)
	tk.Equal(t, calls.Load(), int32(3))
	s.cache["acc2"].history.retry = time.Time{}
	refresh("acc2", true)
	refresh("acc2", true)
	tk.Equal(t, calls.Load(), int32(5))
}

func TestExpiryDuringBackoff(t *testing.T) {
	s := fixture(t)
	calls := 0
	s.probe = func(string, float64) M {
		calls++
		return M{"source": "rollout_cache", "snapshotTimestamp": wire.Now(), "warning": "offline"}
	}
	d, e := s.Overview(true, "acc2", false)
	tk.Must(t, e)
	tk.Equal(t, d["stale"], true)
	s.cache["acc2"].data["snapshotTimestamp"] = wire.Now() - 86401
	_, e = s.Overview(false, "acc2", false)
	tk.Must(t, e)
	tk.Equal(t, calls, 2)
}

func TestDuplicateBoundaries(t *testing.T) {
	slots := []M{
		{"slot": "acc3", "workspaceRouting": M{"chatgptAccountId": "primary"}, "disabled": true},
		{"slot": "acc1", "accountId": "primary", "loggedIn": true},
		{"slot": "acc2", "loggedIn": true, "account": M{"email": "A", "workspaceName": "team"}},
		{"slot": "email", "loggedIn": true, "account": M{"email": "a", "workspaceName": "team"}},
		{"slot": "unknown", "account": M{"email": "a", "workspaceName": "team"}},
		{"slot": "out", "loggedIn": false, "accountId": "primary"},
		{"slot": "other", "loggedIn": true, "account": M{"email": "a", "workspaceName": "other"}},
	}
	groups := duplicates(slots)
	tk.Equal(t, len(groups), 2)
	tk.Equal(t, groups[0]["slots"], []string{"acc3", "acc1"})
	tk.Equal(t, groups[0]["groupId"], wire.Hash("primary")[:16])
	tk.Equal(t, groups[0]["activeConflict"], false)
	tk.Equal(t, slots[1]["duplicateEnabledPeers"], []string{})
	tk.Equal(t, slots[1]["duplicatePeers"], []string{"acc3"})
	tk.Equal(t, groups[1]["activeConflict"], true)
	tk.Equal(t, groups[1]["slots"], []string{"acc2", "email"})
}

func TestParallelSharedInflight(t *testing.T) {
	s := fixture(t)
	tk.Equal(t, cap(s.workers), 4)
	ready := make(chan struct{}, 4)
	release := make(chan struct{})
	var calls atomic.Int32
	s.probe = func(string, float64) M { calls.Add(1); ready <- struct{}{}; <-release; return live(10, 30) }
	done := make(chan error, 1)
	go func() { _, e := s.Overview(true, "", false); done <- e }()
	for range 3 {
		select {
		case <-ready:
		case <-time.After(5 * time.Second):
			close(release)
			t.Fatal("probes serialized")
		}
	}
	_, jobs, e := s.plan(true, "acc1", false)
	close(release)
	tk.Must(t, e)
	tk.Must(t, <-done)
	tk.Equal(t, jobs[0] == s.cache["acc1"], true)
	_, e = s.Overview(false, "", false)
	tk.Must(t, e)
	tk.Equal(t, calls.Load(), int32(3))
}

func TestTTLAndDirectoryIdentity(t *testing.T) {
	s := fixture(t)
	s.ttl = 20 * time.Millisecond
	calls := 0
	s.probe = func(string, float64) M { calls++; return M{"loggedIn": false} }
	run := func() { _, e := s.Overview(false, "acc2", false); tk.Must(t, e) }
	run()
	time.Sleep(30 * time.Millisecond)
	run()
	b := s.P.Slot("acc2")
	tk.Must(t, os.Rename(b, filepath.Join(s.P.Home, "old")))
	tk.Must(t, os.Mkdir(b, 0700))
	run()
	tk.Equal(t, calls, 3)
}

func TestBalanceScoresPinAndDuplicates(t *testing.T) {
	s := fixture(t)
	s.probe = func(name string, _ float64) M {
		return map[string]M{"acc1": live(10, 90), "acc2": live(25, 25), "acc3": live(80, 5)}[name]
	}
	for _, test := range [][2]string{{"fiveHour", "acc1 acc2 acc3"}, {"weekly", "acc3 acc2 acc1"}, {"combined", "acc2 acc1 acc3"}} {
		status, e := s.UpdateBalance(M{"mode": test[0]}, true)
		tk.Must(t, e)
		tk.Equal(t, status["lastChanged"], true)
		tk.Equal(t, status["lastOrder"], strings.Fields(test[1]))
		now, e := s.RunBalance()
		tk.Must(t, e)
		tk.Equal(t, now["lastChanged"], false)
		tk.Equal(t, now["lastReason"], "当前顺序已最优")
	}
	tk.Must(t, s.State.Pin("acc3"))
	check := func(cfg M, want string) {
		data, e := s.UpdateBalance(cfg, true)
		tk.Must(t, e)
		tk.Equal(t, data["lastOrder"], strings.Fields(want))
	}
	check(M{"mode": "fiveHour"}, "acc3 acc1 acc2")
	check(M{"respectPreferred": false}, "acc1 acc2 acc3")
	orig := s.probe
	s.probe = func(k string, m float64) M {
		d := orig(k, m)
		if k != "acc3" {
			d["accountId"] = "pair"
		}
		return d
	}
	check(M{}, "acc1 acc3 acc2")
	check(M{"demoteDuplicates": false}, "acc1 acc2 acc3")
	tk.Must(t, s.State.Pin("acc2"))
	check(M{"respectPreferred": true, "demoteDuplicates": true}, "acc2 acc3 acc1")
}

func TestBalanceValidationPersistence(t *testing.T) {
	s := fixture(t)
	for _, bad := range []M{
		{"enabled": 1},
		{"mode": "bad"},
		{"mode": []any{}},
		{"respectPreferred": nil},
		{"demoteDuplicates": "true"},
		{"intervalSec": 59},
		{"intervalSec": 3601},
		{"intervalSec": 60.0},
		{"intervalSec": true},
		{"lastOrder": []string{}},
	} {
		_, e := s.UpdateBalance(bad, false)
		tk.Code(t, e, 400)
	}
	status, e := s.UpdateBalance(M{"enabled": true, "mode": "weekly", "intervalSec": 3600, "respectPreferred": false, "demoteDuplicates": false}, false)
	tk.Must(t, e)
	file := filepath.Join(s.P.Manager, "auto_balance.json")
	tk.Mode(t, file, 0600)
	tk.Mode(t, s.P.Manager, 0700)
	s.Close()
	again := New(s.P)
	tk.Equal(t, again.Balance(), status)
	_, e = again.UpdateBalance(M{"enabled": false}, false)
	tk.Must(t, e)
	again.Close()
	tk.Write(t, file, `{"enabled":true,"intervalSec":60.0}`)
	broken := New(s.P)
	defer broken.Close()
	tk.Equal(t, broken.Balance()["enabled"], false)
	tk.Equal(t, broken.Balance()["lastError"] != nil, true)
}

func TestScheduledShutdown(t *testing.T) {
	s := fixture(t)
	s.intervalUnit = time.Millisecond
	a := s.P.Slot("acc1")
	tk.Write(t, filepath.Join(a, "timeout"), "")
	_, e := s.UpdateBalance(M{"enabled": true, "intervalSec": 60}, false)
	tk.Must(t, e)
	child := filepath.Join(a, "child")
	for range 300 {
		if paths.Exists(child) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	tk.Equal(t, paths.Exists(child), true)
	now := time.Now()
	s.Close()
	tk.Equal(t, time.Since(now) < 2*time.Second, true)
	tk.Equal(t, paths.Exists(s.State.Priority), false)
}

func TestBalanceOverrideAndConcurrentEdit(t *testing.T) {
	s := fixture(t)
	tk.Must(t, s.State.SavePriority([]string{"acc2"}, nil))
	p := s.P
	p.Priority = "acc1,acc3"
	o := New(p)
	defer o.Close()
	status, e := o.RunBalance()
	tk.Must(t, e)
	tk.Equal(t, strings.Contains(wire.Str(status["lastError"]), "CODEX_PRIORITY"), true)
	var changed atomic.Bool
	s.probe = func(string, float64) M {
		if changed.CompareAndSwap(false, true) {
			s.State.SavePriority([]string{"acc1"}, nil)
		}
		return live(10, 30)
	}
	status, e = s.RunBalance()
	tk.Must(t, e)
	tk.Equal(t, strings.Contains(wire.Str(status["lastError"]), "调度状态"), true)
	tk.Equal(t, tk.Text(t, s.State.Priority), "acc1\n")
}

func TestBalanceSerializesRuns(t *testing.T) {
	s := fixture(t)
	entered := make(chan bool, 6)
	release := make(chan bool)
	s.probe = func(string, float64) M { entered <- true; <-release; return live(0, 0) }
	done := make(chan M, 2)
	run := func() { d, _ := s.RunBalance(); done <- d }
	go run()
	<-entered
	go run()
	select {
	case <-done:
		close(release)
		t.Fatal("overlapping balance")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	a, b := <-done, <-done
	tk.Equal(t, a["lastChanged"] != b["lastChanged"], true)
}

func TestBalanceSymlink(t *testing.T) {
	s := fixture(t)
	tk.Must(t, paths.Private(s.P.Manager))
	target := filepath.Join(s.P.Home, "outside")
	tk.Write(t, target, "unchanged")
	file := filepath.Join(s.P.Manager, "auto_balance.json")
	tk.Link(t, target, file)
	_, e := s.UpdateBalance(M{"enabled": true}, false)
	tk.Code(t, e, 403)
	tk.Equal(t, s.Balance()["enabled"], false)
	tk.Must(t, os.Remove(file))
	_, e = s.State.Inventory()
	tk.Must(t, e)
	tk.Link(t, target, s.State.Priority)
	result, e := s.RunBalance()
	tk.Must(t, e)
	tk.Equal(t, result["lastError"] != nil, true)
	tk.Equal(t, tk.Text(t, target), "unchanged")
}

func TestMutationRechecksLeaseAfterLock(t *testing.T) {
	s := fixture(t)
	for _, change := range []func() (M, error){
		func() (M, error) { return s.Rename("acc2", "next") }, func() (M, error) { return s.Delete("acc2", "acc2", false, false) }, func() (M, error) { return s.Activate("acc2", "swap", false) },
	} {
		l, e := s.State.Lock()
		tk.Must(t, e)
		done := make(chan error, 1)
		go func() { _, e := change(); done <- e }()
		select {
		case <-done:
			l.Close()
			t.Fatal("ignored dispatch lock")
		case <-time.After(50 * time.Millisecond):
		}
		lease := filepath.Join(s.State.Leases, fmt.Sprintf("acc2@%d.live.lease", os.Getpid()))
		tk.Write(t, lease, "")
		l.Close()
		tk.Code(t, <-done, 409)
		tk.Must(t, os.Remove(lease))
	}
}

func TestActivateWaitsForBothProbes(t *testing.T) {
	s := fixture(t)
	tk.Empty(t, filepath.Join(s.P.Slot("acc2"), "auth.json"), 7)
	for _, slot := range []string{"acc1", "acc2"} {
		release := make(chan struct{})
		s.probe = func(string, float64) M { <-release; return live(1, 2) }
		_, _, e := s.plan(true, slot, false)
		tk.Must(t, e)
		done := make(chan error, 1)
		go func() { _, err := s.Activate("acc2", "copy", false); done <- err }()
		select {
		case <-done:
			close(release)
			t.Fatal("did not wait for probe")
		case <-time.After(50 * time.Millisecond):
		}
		close(release)
		tk.Must(t, <-done)
		tk.Equal(t, s.cache[slot] == nil, true)
	}
}
