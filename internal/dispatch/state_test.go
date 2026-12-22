package dispatch_test

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/dispatch"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/proc"
	. "github.com/yanamianna0501/codex-account-manager/internal/testkit"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

func setup(t *testing.T) dispatch.State {
	t.Helper()
	s := dispatch.New(Home(t))
	_, e := s.Inventory()
	Must(t, e)
	return s
}

func TestDiscoveryAndAlias(t *testing.T) {
	s := setup(t)
	for _, n := range []string{"x", "A.1", "a_-2"} {
		Must(t, os.Mkdir(s.P.Slot(n), 0700))
	}
	d, e := s.Inventory()
	Must(t, e)
	Equal(t, d["order"], strings.Fields("acc3 acc1 acc2 A.1 a_-2 x"))
	Must(t, s.SavePriority([]string{"acc2", "acc1", "acc2"}, nil))
	Equal(t, Text(t, s.Priority), "acc2\nacc1\n")
	Mode(t, s.Priority, 0600)
	Code(t, s.SavePriority([]string{"x"}, d), 409)
	Link(t, s.P.Slot("acc1"), s.P.Slot("alias"))
	Write(t, s.Priority, "# priority\n alias # first\nacc1\n a cc2")
	d, e = s.Inventory()
	Must(t, e)
	Equal(t, d["order"].([]string)[:3], strings.Fields("acc1 acc2 acc3"))
	item := d["slots"].([]M)[0]
	Equal(t, item["protected"], true)
	Equal(t, item["canonical"], "acc1")
	Equal(t, item["symlink"], false)
	Equal(t, item["aliases"], []string{"alias"})
}

func TestOverrides(t *testing.T) {
	s := setup(t)
	Link(t, s.P.Slot("acc1"), s.P.Slot("alias"))
	Write(t, s.Priority, "invalid/path")
	_, e := s.Inventory()
	Code(t, e, 400)
	s.P.Priority = "acc2, acc3\tacc1"
	s.P.Disabled = "alias,acc3"
	data, e := s.Inventory()
	Must(t, e)
	Equal(t, data["order"], []string{"acc2"})
	Equal(t, len(data["slots"].([]M)), 3)
	Equal(t, wire.Obj(data["overrides"])["CODEX_DISABLED"], s.P.Disabled)
	result, e := s.SetDisabled("acc1", false)
	Must(t, e)
	Equal(t, result["disabledByEnv"], true)
	Code(t, s.Pin("acc1"), 400)
}

func TestDisablePinAndComments(t *testing.T) {
	s := setup(t)
	Link(t, s.P.Slot("acc1"), s.P.Slot("alias"))
	Must(t, s.Pin("alias"))
	Equal(t, Text(t, s.Pref), "acc1\n")
	Write(t, s.Disabled, "# keep\nacc2 # existing\n alias # old\n\n# last")
	_, e := s.SetDisabled("alias", true)
	Must(t, e)
	Equal(t, Text(t, s.Disabled), "# keep\nacc2 # existing\n\n# last\nacc1\n")
	Equal(t, Text(t, s.Pref), "acc1\n")
	data, e := s.Inventory()
	Must(t, e)
	Equal(t, data["order"], []string{"acc3"})
	for _, n := range []string{"acc1", "alias", "acc2"} {
		Write(t, filepath.Join(s.Cooldowns, n), "9999999999\n42\n")
	}
	_, e = s.SetDisabled("acc1", false)
	Must(t, e)
	files, e := os.ReadDir(s.Cooldowns)
	Must(t, e)
	Equal(t, len(files), 1)
	Equal(t, files[0].Name(), "acc2")
	Mode(t, s.Disabled, 0600)
	Equal(t, Text(t, s.Disabled), "# keep\nacc2 # existing\n\n# last\n")
	Code(t, s.Pin("missing"), 404)
}

func TestCooldownAuto(t *testing.T) {
	s := setup(t)
	expired := filepath.Join(s.Cooldowns, "acc3")
	cd := filepath.Join(s.Cooldowns, "acc1")
	Write(t, expired, "100\n")
	Write(t, cd, fmt.Sprintf("%d\n123\n", time.Now().Unix()+90))
	data, e := s.Inventory()
	Must(t, e)
	Equal(t, paths.Exists(expired), false)
	item := wire.Obj(data["slots"].([]M)[1]["cooldown"])
	Equal(t, item["recordedAt"], int64(123))
	if v := wire.Num(item["remainingSec"]); v < 88 || v > 90 {
		t.Fatal(v)
	}
	Must(t, s.Pin("acc1"))
	Equal(t, paths.Exists(cd), true)
	Write(t, cd, "9999999999\n")
	Must(t, s.Reset(false))
	Equal(t, paths.Exists(cd), true)
	Equal(t, paths.Exists(s.Pref), false)
	Must(t, s.Reset(true))
	Equal(t, paths.Exists(cd), false)
}

func TestLeases(t *testing.T) {
	s := setup(t)
	pid := os.Getpid()
	for id, value := range map[string]string{"good": proc.Signature(pid), "old": "invalid", "empty": ""} {
		Write(t, filepath.Join(s.Leases, fmt.Sprintf("acc3@%d.%s.lease", pid, id)), value+"\n")
	}
	Write(t, filepath.Join(s.Leases, "acc3@99999999.x.lease"), "")
	d, e := s.Inventory()
	Must(t, e)
	item := d["slots"].([]M)[0]
	if proc.Signature(pid) == "" {
		Equal(t, item["unknownLeaseCount"], 3)
		return
	}
	Equal(t, item["unknownLeaseCount"], 1)
	Equal(t, item["activeLeaseCount"], 2)
	Equal(t, item["leases"].([]M)[0]["pid"], pid)
}

func TestInitExclusive(t *testing.T) {
	s := setup(t)
	a := s.P.Slot("acc1")
	_, e := s.Init("plain", "demo", "high", false, false)
	Must(t, e)
	for k, status := range map[string]int{"plain": 409, "acc1": 403, "auto": 400, "acc3": 409} {
		_, e = s.Init(k, "demo", "high", false, false)
		Code(t, e, status)
	}
	_, e = s.Init("bad", "a\nb", "max", false, false)
	Code(t, e, 400)
	Write(t, filepath.Join(a, "AGENTS.md"), "")
	Must(t, os.Mkdir(filepath.Join(a, "rules"), 0700))
	Link(t, a, s.P.Slot("alias"))
	_, e = s.Init("alias", "demo", "max", true, true)
	Code(t, e, 403)
	_, e = s.Init("dev", "gpt-6.3-astra", "max", true, true)
	Must(t, e)
	home := s.P.Slot("dev")
	cfg := filepath.Join(home, "config.toml")
	Mode(t, home, 0700)
	Mode(t, cfg, 0600)
	for _, k := range []string{"AGENTS.md", "rules"} {
		Equal(t, paths.Link(filepath.Join(home, k)), true)
	}
	Equal(t, Text(t, cfg), `cli_auth_credentials_store = "file"
model = "gpt-6.3-astra"
service_tier = "priority"
model_reasoning_effort = "max"
model_provider = "chatgpt-http"

[model_providers.chatgpt-http]
name = "ChatGPT HTTP"
base_url = "https://chatgpt.com/backend-api/codex"
wire_api = "responses"
requires_openai_auth = true
supports_websockets = false
`)
}

func TestInitAutoNumbersPastSlotsAliasesAndDisabled(t *testing.T) {
	s := setup(t)
	Link(t, s.P.Slot("acc1"), s.P.Slot("acc4"))
	Must(t, os.Mkdir(s.P.Slot("acc5"), 0700))
	Write(t, s.Disabled, "acc5\n")
	created, e := s.Init("", "demo", "max", false, false)
	Must(t, e)
	Equal(t, created["slot"], "acc6")
	created, e = s.Init("  ", "demo", "max", false, false)
	Must(t, e)
	Equal(t, created["slot"], "acc7")
}

func TestStateLockAndLinks(t *testing.T) {
	s := setup(t)
	l, e := s.Lock()
	Must(t, e)
	done := make(chan error, 1)
	go func() { _, err := s.Inventory(); done <- err }()
	select {
	case <-done:
		t.Fatal("lock not held")
	case <-time.After(60 * time.Millisecond):
	}
	Must(t, l.Close())
	select {
	case err := <-done:
		Must(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("lock not released")
	}
	Mode(t, l.Name(), 0600)
	Link(t, l.Name(), s.Priority)
	Code(t, s.SavePriority([]string{"acc1"}, nil), 403)
	Must(t, os.Remove(l.Name()))
	Link(t, filepath.Join(s.P.Home, "target"), l.Name())
	_, e = s.Inventory()
	Code(t, e, 403)
}

func quota(n string, f, w, r float64) M {
	limits := M{}
	if !math.IsNaN(f) {
		limits["fiveHour"] = M{"usedPercent": 100 - f}
	}
	if !math.IsNaN(w) {
		limits["weekly"] = M{"usedPercent": 100 - w, "resetsAt": r}
	}
	return M{"slot": n, "loggedIn": true, "rateLimits": limits}
}

func TestExhaustionAndMissing(t *testing.T) {
	nan := math.NaN()
	slots := []M{
		{"slot": "disabled", "disabled": true},
		quota("five", 0, 99, 0),
		quota("week", 99, 0, 0),
		quota("negative", -1, 50, 0),
		quota("none", nan, nan, 0),
		quota("both", 1, 1, 0),
		quota("onlyWeek", nan, 6, 0),
		quota("onlyFive", 7, nan, 0),
		{"slot": "limit", "ordinaryUsageAllowed": false},
		{"slot": "spent", "rateLimits": M{"spendControlReached": true}},
		{"slot": "out", "loggedIn": false},
		{"slot": "null"},
	}
	for _, mode := range []string{"weekly", "weeklyReset", "combined", "fiveHour"} {
		order := dispatch.QuotaOrder(slots, mode, "", false)
		Equal(t, order[len(order)-7:], strings.Fields("five week negative limit spent out disabled"))
		Equal(t, slices.Index(order, "both") < slices.Index(order, "none"), true)
		Equal(t, dispatch.QuotaOrder(slots, mode, "week", false)[0], order[0])
	}
}

func TestWeeklyResetTiesThresholdAndTiers(t *testing.T) {
	nan := math.NaN()
	now := wire.Now()
	a, b, c := now+100, now+200, now+300
	slots := []M{
		{"slot": "off", "disabled": true},
		quota("low", 19, 100, a),
		quota("expired", 100, 100, now),
		quota("invalid", 90, 90, math.Inf(1)),
		quota("missing", 80, 80, 0),
		quota("onlyFive", 50, nan, 0),
		quota("onlyWeek", nan, 50, 0),
		quota("late", 100, 100, c),
		quota("smallWeek", 100, 5, b),
		quota("threshold", 20, 6, b),
		quota("largerFive", 30, 6, b),
		quota("same", 30, 6, b),
		quota("noFive", nan, 6, b),
		quota("early", nan, 1, a),
		quota("dup", 80, 99, b),
		quota("cool", 99, 99, a),
		quota("zero", 100, 0, a),
		{"slot": "unknown"},
		{"slot": "out", "loggedIn": false},
	}
	slots[13]["accountGroupKey"] = "g"
	slots[14]["accountGroupKey"] = "g"
	slots[15]["cooldown"] = M{"until": c}
	Equal(t, dispatch.QuotaOrder(slots, "weeklyReset", "", true), strings.Fields("early largerFive same threshold noFive smallWeek late expired invalid missing onlyWeek onlyFive low dup unknown cool zero out off"))
	pinned := dispatch.QuotaOrder(slots, "weeklyReset", "dup", true)
	Equal(t, pinned[0], "dup")
	Equal(t, pinned[len(pinned)-6], "early")
}

func TestAvailabilityDrivesQuota(t *testing.T) {
	off := quota("off", 100, 100, 0)
	off["disabled"] = true
	out := quota("out", 100, 100, 0)
	out["loggedIn"] = false
	cool := quota("cool", 100, 100, 0)
	cool["cooldown"] = M{"until": wire.Now() + 100}
	stale := quota("stale", 99, 99, 0)
	stale["stale"] = true
	offline := quota("offline", 98, 98, 0)
	offline["quotaSource"] = "rollout_cache"
	unverified := quota("unverified", 100, 100, 0)
	unverified["loggedIn"] = nil
	limited := quota("limited", 100, 100, 0)
	limited["ordinaryUsageAllowed"] = false
	slots := []M{off, out, cool, stale, offline, unverified, limited, quota("exhausted", 95, 0, 0), quota("ready", 2, 1, 0)}
	for i, reason := range []string{"disabled", "logged_out", "cooling", "unknown", "unknown", "unknown", "limited", "exhausted"} {
		name := wire.Str(slots[i]["slot"])
		data := M{"preferred": name, "slots": slots}
		dispatch.Availability(data)
		Equal(t, data["effectivePreferred"], nil)
		Equal(t, data["preferredUnavailableReason"], reason)
		Equal(t, slots[i]["eligible"], false)
		Equal(t, slots[i]["quotaExhausted"], reason == "exhausted")
		Equal(t, dispatch.QuotaOrder(slots, "combined", name, false), strings.Fields("ready stale offline unverified cool limited exhausted out off"))
	}
}

func TestDisableSlotsEnvironment(t *testing.T) {
	s := setup(t)
	s.P.Disabled = "acc2"
	before, e := s.Inventory()
	Must(t, e)
	result, e := s.DisableSlots([]string{"acc1", "acc2"}, wire.Str(before["routingVersion"]))
	Must(t, e)
	Equal(t, result["skipped"], []string{"acc2"})
	Equal(t, Text(t, s.Disabled), "acc1\n")
}

func TestDisableSlots(t *testing.T) {
	s := setup(t)
	Link(t, s.P.Slot("acc1"), s.P.Slot("alias"))
	Must(t, s.Pin("alias"))
	const initial = "# keep\n acc2 # existing"
	Write(t, s.Disabled, initial)
	before, e := s.Inventory()
	Must(t, e)
	version := wire.Str(before["routingVersion"])
	for _, slots := range [][]string{nil, {"acc1", "../bad"}, {"acc1", "missing"}, make([]string, 101)} {
		_, e = s.DisableSlots(slots, version)
		Code(t, e, 400)
		Equal(t, Text(t, s.Disabled), initial)
	}
	result, e := s.DisableSlots([]string{"alias", "acc2", "acc1", "acc3"}, version)
	Must(t, e)
	Equal(t, result["disabled"], []string{"acc1", "acc3"})
	Equal(t, result["skipped"], []string{"acc2", "acc1"})
	Equal(t, result["changed"], true)
	Equal(t, Text(t, s.Disabled), initial+"\nacc1\nacc3\n")
	Equal(t, Text(t, s.Pref), "acc1\n")
	_, e = s.DisableSlots([]string{"acc3"}, version)
	Code(t, e, 409)
	after, e := s.Inventory()
	Must(t, e)
	Equal(t, result["routingVersion"], after["routingVersion"])
	result, e = s.DisableSlots([]string{"alias"}, wire.Str(after["routingVersion"]))
	Must(t, e)
	Equal(t, result["changed"], false)
	Equal(t, result["disabled"], []string{})
	Equal(t, Text(t, s.Disabled), initial+"\nacc1\nacc3\n")
}
