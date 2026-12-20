package rpc_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/proc"
	"github.com/yanamianna0501/codex-account-manager/internal/rpc"
	. "github.com/yanamianna0501/codex-account-manager/internal/testkit"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

func TestMain(m *testing.M) { TestHelperProcess(); os.Exit(m.Run()) }
func dead(t *testing.T, path string) {
	t.Helper()
	pid, e := strconv.Atoi(Text(t, path))
	Must(t, e)
	for range 100 {
		if !proc.Alive(pid) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("helper is still alive")
}

func TestProbe(t *testing.T) {
	p := Home(t)
	a := p.Slot("acc1")
	probe := func() M { return rpc.Probe(t.Context(), a, p.Bin, rpc.Timeout, 0) }
	d := probe()
	Equal(t, d["loggedIn"], true)
	Equal(t, d["source"], "rpc")
	Equal(t, wire.Obj(d["account"])["workspaceName"], "示例团队")
	l := wire.Obj(d["rateLimits"])
	Equal(t, wire.Obj(l["weekly"])["usedPercent"], 88.0)
	Equal(t, wire.Obj(l["fiveHour"])["usedPercent"], 30.0)
	Equal(t, wire.Obj(l["credits"])["balance"], "25")
	Equal(t, d["ordinaryUsageAllowed"], nil)
	Equal(t, wire.Obj(d["rateLimitResetCredits"])["availableCount"], 2.0)
	Equal(t, wire.Obj(wire.Obj(d["rateLimitsByLimitId"])["extra"])["otherWindows"].([]M)[0]["usedPercent"], 70.0)
	u := wire.Obj(d["usage"])
	Equal(t, wire.Obj(u["summary"])["lifetimeTokens"], 75300000.0)
	Equal(t, wire.Obj(u["dailyUsageBuckets"].([]any)[0])["tokens"], 12345.0)
	var methods []string
	for _, line := range strings.Split(strings.TrimSpace(Text(t, filepath.Join(a, "calls"))), "\n") {
		var m M
		Must(t, json.Unmarshal([]byte(line), &m))
		methods = append(methods, wire.Str(m["method"]))
	}
	Equal(t, methods, strings.Fields("initialize initialized account/read account/rateLimits/read account/usage/read"))
	Write(t, filepath.Join(a, "usage-error"), "")
	again := probe()
	Equal(t, again["source"], "rpc")
	Equal(t, again["usage"], nil)
	dead(t, filepath.Join(a, "pid"))
}

func TestNormalizePools(t *testing.T) {
	pool := M{"primary": M{"windowDurationMins": 300, "usedPercent": 4}, "spendControlReached": true}
	for _, id := range []string{"codex", "other"} {
		d := rpc.Normalize(M{
			"rateLimits":          M{"limitId": id, "spendControlReached": nil, "primary": M{"windowDurationMins": 10080}},
			"rateLimitsByLimitId": M{"codex": pool},
		}, "rpc", nil)
		l := wire.Obj(d["rateLimits"])
		Equal(t, l["fiveHour"] != nil, id == "codex")
		Equal(t, l["spendControlReached"], nil)
	}
	only := rpc.Normalize(M{"rateLimitsByLimitId": M{"codex": pool}}, "rpc", nil)
	Equal(t, wire.Obj(wire.Obj(only["rateLimits"])["fiveHour"])["usedPercent"], 4)
}

func TestTimeoutProcessGroup(t *testing.T) {
	p := Home(t)
	b := p.Slot("acc2")
	Write(t, filepath.Join(b, "timeout"), "")
	start := time.Now()
	d := rpc.Probe(t.Context(), b, p.Bin, 1200*time.Millisecond, 0)
	if time.Since(start) > 3*time.Second {
		t.Fatal("timeout exceeded")
	}
	Equal(t, strings.Contains(wire.Str(d["warning"]), "超时"), true)
	dead(t, filepath.Join(b, "pid"))
	dead(t, filepath.Join(b, "child"))
}

func event(stamp any, n float64) string {
	raw, _ := json.Marshal(M{
		"type":      "event_msg",
		"timestamp": stamp,
		"payload":   M{"type": "token_count", "rate_limits": M{"primary": M{"window_minutes": 10080, "used_percent": n}, "credits": M{"has_credits": true}}},
	})
	return string(raw)
}

func TestRolloutBoundariesAndNotes(t *testing.T) {
	p := Home(t)
	b := p.Slot("acc2")
	dir := filepath.Join(b, "sessions", "2026", "01", "01")
	Must(t, os.MkdirAll(dir, 0700))
	path := filepath.Join(dir, "rollout-a.jsonl")
	now := int64(1800000000)
	iso := time.Unix(now-86400, 0).UTC().Format(time.RFC3339)
	Write(t, path, strings.Join([]string{event(iso, 10), event(now-86401, 2), event(nil, 0), event("bad", 8), "{broken"}, "\n"))
	data, notes := rpc.Rollout(b, float64(now-86400), float64(now-86400))
	Equal(t, data["snapshotTimestamp"], iso)
	Equal(t, len(notes), 2)
	Equal(t, wire.Obj(wire.Obj(data["rateLimits"])["credits"])["hasCredits"], true)
	data, _ = rpc.Rollout(b, 0, float64(now-86399))
	Equal(t, data, M(nil))
	Write(t, path, event(now, 5)+"\n"+strings.Repeat(" ", 4<<20))
	data, _ = rpc.Rollout(b, 0, 0)
	Equal(t, data, M(nil))
	Write(t, path, event(now-1, 5)+"\n"+event(now-4, 8))
	data, _ = rpc.Rollout(b, float64(now-1), 0)
	Equal(t, data["snapshotTimestamp"], float64(now-1))
}

func TestRolloutStatusFallback(t *testing.T) {
	p := Home(t)
	a := p.Slot("acc1")
	dir := filepath.Join(a, "sessions", "2026", "01", "01")
	Must(t, os.MkdirAll(dir, 0700))
	file := filepath.Join(dir, "rollout-a.jsonl")
	Write(t, file, event(wire.Now()-5, 20.25)+"\n{broken")
	fail := filepath.Join(a, "fail")
	Write(t, fail, "")
	probe := func(min float64) M { return rpc.Probe(t.Context(), a, p.Bin, rpc.Timeout, min) }
	data := probe(0)
	Equal(t, data["loggedIn"], true)
	Equal(t, data["quotaSource"], "rollout_cache")
	Equal(t, wire.Obj(wire.Obj(data["rateLimits"])["weekly"])["usedPercent"], 20.25)
	data = probe(wire.Now())
	Equal(t, strings.Contains(wire.Str(data["snapshotNote"]), "切换前"), true)
	Must(t, os.Remove(fail))
	Write(t, filepath.Join(a, "no-limits"), "")
	Write(t, file, event(wire.Now()-90000, 20))
	data = probe(0)
	Equal(t, wire.Obj(data["account"])["type"], "chatgpt")
	Equal(t, data["rateLimits"], nil)
	Equal(t, strings.Contains(wire.Str(data["warning"]), "过期"), true)
	Write(t, filepath.Join(a, "logged-out"), "")
	Equal(t, probe(0)["loggedIn"], false)
}

func await(t *testing.T, m *rpc.LoginSessionManager, start M) M {
	t.Helper()
	for range 200 {
		data, e := m.Get(wire.Str(start["sessionId"]))
		Must(t, e)
		if data["status"] != "pending" {
			return data
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("login did not complete")
	return nil
}

func TestLoginLogoutBothModes(t *testing.T) {
	p := Home(t)
	a := p.Slot("acc1")
	finished := make(chan string, 3)
	sessions := rpc.NewLogins(p, func(slot string) { finished <- slot })
	defer sessions.Shutdown()
	for _, mode := range []string{"chatgpt", "chatgptDeviceCode"} {
		Must(t, rpc.Logout(t.Context(), p, "acc1"))
		Equal(t, rpc.Probe(t.Context(), a, p.Bin, rpc.Timeout, 0)["loggedIn"], false)
		start, e := sessions.Start(t.Context(), "acc1", mode)
		Must(t, e)
		if mode == "chatgpt" {
			Equal(t, start["authUrl"], "https://example.invalid/authorize")
		} else {
			Equal(t, start["userCode"], "EXAMPLE")
		}
		data := await(t, sessions, start)
		Equal(t, data["status"], "completed")
		Equal(t, data["authMode"], "chatgpt")
		Equal(t, data["userCode"], nil)
		Equal(t, data["authUrl"], nil)
		Equal(t, <-finished, "acc1")
		dead(t, filepath.Join(a, "pid"))
		Equal(t, rpc.Probe(t.Context(), a, p.Bin, rpc.Timeout, 0)["loggedIn"], true)
	}
	Write(t, filepath.Join(a, "login-error"), "")
	start, e := sessions.Start(t.Context(), "acc1", "chatgpt")
	Must(t, e)
	Equal(t, await(t, sessions, start)["status"], "failed")
}

func TestSessionCancelExpiryShutdown(t *testing.T) {
	p := Home(t)
	b := p.Slot("acc2")
	Write(t, filepath.Join(b, "pending"), "")
	m := rpc.NewLogins(p, nil)
	defer m.Shutdown()
	start := func() M { data, e := m.Start(t.Context(), "acc2", "chatgpt"); Must(t, e); return data }
	first := start()
	_, e := m.Start(t.Context(), "acc2", "chatgpt")
	Code(t, e, 502)
	cancel, e := m.Cancel(wire.Str(first["sessionId"]))
	Must(t, e)
	Equal(t, cancel["status"], "canceled")
	Equal(t, strings.Contains(Text(t, filepath.Join(b, "calls")), "account/login/cancel"), true)
	dead(t, filepath.Join(b, "pid"))
	m.TTL = 80 * time.Millisecond
	expired := await(t, m, start())
	Equal(t, expired["error"], "登录已超时")
	m.TTL = time.Minute
	last := start()
	m.Shutdown()
	Equal(t, await(t, m, last)["status"], "canceled")
	_, e = m.Start(t.Context(), "acc2", "chatgpt")
	Code(t, e, 502)
}

func TestLoginValidation(t *testing.T) {
	p := Home(t)
	m := rpc.NewLogins(p, nil)
	defer m.Shutdown()
	_, e := m.Start(t.Context(), "acc2", "bad")
	Code(t, e, 400)
	Write(t, filepath.Join(p.Slot("acc2"), "invalid"), "")
	_, e = m.Start(t.Context(), "acc2", "chatgpt")
	Code(t, e, 502)
	Write(t, filepath.Join(p.Slot("acc3"), "wrong-home"), "")
	Code(t, rpc.Logout(t.Context(), p, "acc3"), 403)
	Link(t, p.Slot("acc1"), p.Slot("alias"))
	_, e = m.Start(t.Context(), "alias", "chatgpt")
	Code(t, e, 403)
	Code(t, rpc.Logout(t.Context(), p, "alias"), 403)
}

func TestRestartEnvironment(t *testing.T) {
	p := Home(t)
	a := p.Slot("acc1")
	Write(t, filepath.Join(a, "test-daemon"), "")
	t.Setenv("OPENAI_API_KEY", "fixture")
	Equal(t, rpc.Restart(t.Context(), a, p.Bin), true)
	Equal(t, paths.Exists(filepath.Join(a, "daemon-restarted")), true)
	Write(t, filepath.Join(a, "daemon-error"), "")
	Equal(t, rpc.Restart(t.Context(), a, p.Bin), false)
}

func TestPoolFallbackFollowsWireOrder(t *testing.T) {
	raw := []byte(`{"rateLimitsByLimitId":{"z":{"limitId":"z"},"a":{"limitId":"a"}}}`)
	var data M
	Must(t, json.Unmarshal(raw, &data))
	wire.OrderField(data, "rateLimitsByLimitId", raw)
	result := rpc.Normalize(data, "rpc", nil)
	Equal(t, wire.Obj(result["rateLimits"])["limitId"], "z")
}

func TestLoginStatusConfigErrorIsUnknown(t *testing.T) {
	p := Home(t)
	home := p.Slot("acc1")
	Write(t, filepath.Join(home, "fail"), "")
	configError := filepath.Join(home, "config-error")
	Write(t, configError, "")
	probe := func() any { return rpc.Probe(t.Context(), home, p.Bin, rpc.Timeout, 0)["loggedIn"] }
	Equal(t, probe(), nil)
	Must(t, os.Remove(configError))
	Write(t, filepath.Join(home, "logged-out"), "")
	Equal(t, probe(), false)
}
