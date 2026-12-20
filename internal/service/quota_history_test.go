package service

import (
	"encoding/json"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	tk "github.com/yanamianna0501/codex-account-manager/internal/testkit"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

func historyPoint(at int64, used float64, reset int64) quotaSample {
	return quotaSample{At: at, FiveUsed: &used, WeekUsed: &used, FiveReset: &reset, WeekReset: &reset, Source: "rpc"}
}

func TestQuotaHistoryRetention(t *testing.T) {
	now := time.Now().Unix()
	key := wire.Hash("first")
	h := quotaHistory{wire.Hash("expired"): {historyPoint(now-historyLifetime-1, 10, 0)}}
	tk.Equal(t, h.record(key, historyPoint(now, 20, now)), true)
	tk.Equal(t, len(h), 1)
	tk.Equal(t, h.record(key, historyPoint(now+299, 21.99, now+600)), false)
	tk.Equal(t, h.record(key, historyPoint(now+299, 22, now)), true)
	tk.Equal(t, h.record(key, historyPoint(now+300, 22, now+601)), true)
	tk.Equal(t, h.record(key, historyPoint(now+600, 22, now+601)), true)
	for i := range int64(1501) {
		h.record(key, historyPoint(now+1000+i*300, 50, 0))
	}
	tk.Equal(t, len(h[key]), 1500)
	tk.Equal(t, h[key][0].At, now+1300)
	tk.Equal(t, h[key][1499].At, now+1000+1500*300)
}

func TestQuotaHistoryProbeAndRanges(t *testing.T) {
	s := fixture(t)
	key := wire.Hash("shared")
	now := time.Now().Unix()
	for _, days := range []int64{10, 3} {
		_, err := s.history(key, historyPoint(now-days*86400, 10, 0))
		tk.Must(t, err)
	}
	_, err := s.updateAccountNames(map[string]string{key: "display"}, true)
	tk.Must(t, err)
	s.probe = func(slot string, _ float64) M {
		m := live(40, 120)
		m["accountId"] = "shared"
		m["account"] = M{"email": "hidden@example.invalid"}
		if slot == "acc3" {
			m["accountId"] = "other"
		}
		return m
	}
	_, err = s.Overview(true, "", false)
	tk.Must(t, err)
	for r, n := range map[string]int{"": 2, "24h": 1, "7d": 2, "30d": 3} {
		data, e := s.QuotaHistory("acc2", r)
		tk.Must(t, e)
		tk.Equal(t, data["accountName"], "display")
		rows := data["samples"].([]quotaSample)
		tk.Equal(t, len(rows), n)
		tk.Equal(t, rows[n-1].WeekUsed, (*float64)(nil))
		raw, _ := json.Marshal(data)
		for _, needle := range []string{key, "hidden", "email", "accountRef"} {
			tk.Equal(t, strings.Contains(string(raw), needle), false)
		}
	}
	_, err = s.QuotaHistory("acc1", "1y")
	tk.Code(t, err, 400)
	path := filepath.Join(s.P.Manager, "quota_history.json")
	tk.Mode(t, path, 0600)
	var h quotaHistory
	tk.Must(t, json.Unmarshal([]byte(tk.Text(t, path)), &h))
	tk.Equal(t, len(h), 2)
	tk.Equal(t, len(h[key]), 3)
	tk.Equal(t, len(h[wire.Hash("other")]), 1)
}

func TestQuotaHistorySkipsAndCorruption(t *testing.T) {
	s := fixture(t)
	path := filepath.Join(s.P.Manager, "quota_history.json")
	for _, change := range []M{
		{"loggedIn": false}, {"loggedIn": nil}, {"stale": true}, {"probeError": "offline"}, {"accountId": ""},
		{"rateLimits": M{"fiveHour": M{"usedPercent": math.Inf(1)}, "weekly": M{"usedPercent": math.NaN()}}},
		{"rateLimits": M{"fiveHour": M{"usedPercent": -1}, "weekly": M{"usedPercent": 101}}},
	} {
		s.probe = func(string, float64) M {
			m := live(10, 20)
			m["accountId"] = "a"
			for k, v := range change {
				m[k] = v
			}
			return m
		}
		_, err := s.Overview(true, "acc1", false)
		tk.Must(t, err)
		tk.Equal(t, paths.Exists(path), false)
	}
	s.probe = func(string, float64) M { m := live(10, 20); m["accountId"] = "a"; return m }
	for _, broken := range []string{"", "null", "{", "{\"bad\":[]}", "{\"" + wire.Hash("a") + "\":[{\"at\":1,\"fiveUsed\":105}]}"} {
		tk.Write(t, path, broken)
		out, err := s.Overview(true, "", false)
		tk.Must(t, err)
		tk.Equal(t, out["quotaHistoryWarning"], historyWarning)
		tk.Equal(t, tk.Text(t, path), broken)
	}
}

func TestQuotaHistoryFollowsIdentity(t *testing.T) {
	s := fixture(t)
	// Change the directory name, then simulate a different authenticated account
	// occupying that directory after an exchange.
	account := "one"
	s.probe = func(slot string, _ float64) M {
		m := live(10, 30)
		m["accountId"] = account
		if account == "two" {
			m = live(45, 70)
			m["accountId"] = account
		}
		return m
	}
	_, err := s.Overview(true, "acc2", false)
	tk.Must(t, err)
	_, err = s.Rename("acc2", "work")
	tk.Must(t, err)
	check := func(slot string, used float64) {
		t.Helper()
		data, e := s.QuotaHistory(slot, "")
		tk.Must(t, e)
		samples := data["samples"].([]quotaSample)
		tk.Equal(t, len(samples), 1)
		tk.Equal(t, *samples[0].FiveUsed, used)
	}
	check("work", 10)
	account = "two"
	s.Invalidate("work")
	check("work", 45)
	account = "one"
	check("acc1", 10)
}
