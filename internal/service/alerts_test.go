package service

import (
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	tk "github.com/yanamianna0501/codex-account-manager/internal/testkit"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

func TestAlertStore(t *testing.T) {
	s := fixture(t)
	tk.Equal(t, s.Alerts(), alertDefaults())
	for _, bad := range []M{
		{"enabled": 0}, {"browserNotify": 1}, {"weeklyCrit": 26}, {"fiveHourWarn": 4}, {"fiveHourWarn": 101},
		{"weeklyWarn": 25.5}, {"weeklyCrit": -1}, {"etaWarnMinutes": 10081}, {"etaWarnMinutes": -1},
		{"backgroundPollSec": 299}, {"backgroundPollSec": 1801}, {"other": true},
	} {
		_, err := s.UpdateAlerts(bad)
		tk.Code(t, err, 400)
	}
	cfg, err := s.UpdateAlerts(M{"weeklyCrit": 25, "browserNotify": true, "etaWarnMinutes": 10080})
	tk.Must(t, err)
	tk.Equal(t, s.Alerts(), cfg)
	path := filepath.Join(s.P.ManagerConfig(), "alerts.json")
	tk.Mode(t, path, 0600)
	for _, broken := range []string{"", "{", "null", `{"weeklyWarn":1}`, `{"enabled":false,"fiveHourWarn":null}`} {
		tk.Write(t, path, broken)
		safe := s.Alerts()
		tk.Equal(t, safe["enabled"], false)
		tk.Equal(t, safe["browserNotify"], false)
		tk.Equal(t, safe["backgroundPollSec"], 0)
		tk.Equal(t, safe["warning"], alertsWarning)
		_, err = s.UpdateAlerts(M{"enabled": true})
		tk.Code(t, err, 409)
		tk.Equal(t, tk.Text(t, path), broken)
	}
}

func TestBurnETA(t *testing.T) {
	now := int64(200000)
	for _, weekly := range []bool{false, true} {
		span, limit := int64(600), int64(7200)
		if weekly {
			span, limit = 7200, 86400
		}
		last := historyPoint(now, 80, now+20000)
		first := historyPoint(now-span, 60, now+20600)
		eta := burnETA([]quotaSample{first}, last, weekly, now)
		tk.Equal(t, eta["etaSec"], float64(span))
		tk.Equal(t, eta["burnPerHour"], 72000/float64(span))
		tk.Equal(t, eta["willExhaustBeforeReset"], true)
		for _, list := range [][]quotaSample{
			nil, {historyPoint(now-span+1, 30, now+20000)}, {historyPoint(now-limit-1, 30, now+20000)},
			{historyPoint(now-span, 30, now+20601)}, {historyPoint(now-span, 80, now+20000)},
			{historyPoint(now-span, 81, now+20000)}, {first, historyPoint(now-10, 65, now+21000)},
		} {
			tk.Equal(t, burnETA(list, last, weekly, now), M(nil))
		}
		for _, reset := range []int64{0, now + span} {
			eta = burnETA([]quotaSample{historyPoint(now-span, 60, reset)}, historyPoint(now, 80, reset), weekly, now)
			tk.Equal(t, eta["willExhaustBeforeReset"], reset == 0)
		}
	}
}

func TestQuotaAlertEvidenceAndCache(t *testing.T) {
	now := time.Now().Unix()
	cfg := alertDefaults()
	item := live(65, 75)
	q := sampleQuota(item, now)
	points := []quotaSample{historyPoint(now-7200, 5, 0), historyPoint(now-600, 25, 0)}
	out := quotaAlerts(cfg, item, points, q, now)
	tk.Equal(t, out["level"], "warn")
	tk.Equal(t, len(out["reasons"].([]string)), 3)
	for k, v := range (M{"stale": true, "loggedIn": false, "cooldown": M{"until": now + 60}, "probeError": "bad"}) {
		m := live(65, 75)
		m[k] = v
		tk.Equal(t, quotaAlerts(cfg, m, points, q, now), M{"level": "ok", "reasons": []string{}})
	}
	s := fixture(t)
	s.probe = func(string, float64) M {
		m := live(96, 40)
		m["accountId"] = "test"
		m["quotaAlerts"] = M{"level": "fake"}
		return m
	}
	_, err := s.history(wire.Hash("test"), historyPoint(now-7200, 20, 0))
	tk.Must(t, err)
	result, err := s.Overview(true, "acc1", false)
	tk.Must(t, err)
	a := wire.Obj(result["quotaAlerts"])
	tk.Equal(t, a["level"], "crit")
	tk.Equal(t, a["weeklyEta"] != nil, true)
	_, err = s.UpdateAlerts(M{"enabled": false})
	tk.Must(t, err)
	result, err = s.Overview(false, "acc1", false)
	tk.Must(t, err)
	tk.Equal(t, wire.Obj(result["quotaAlerts"])["level"], "ok")
}

func TestAlertPolling(t *testing.T) {
	s := fixture(t)
	tk.Equal(t, s.pollStop == nil, true)
	s.intervalUnit = 100 * time.Microsecond
	var calls atomic.Int32
	s.probe = func(string, float64) M { calls.Add(1); return live(10, 20) }
	_, err := s.UpdateAlerts(M{"backgroundPollSec": 300})
	tk.Must(t, err)
	for i := 0; i < 300 && calls.Load() == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	_, err = s.UpdateAlerts(M{"backgroundPollSec": 0})
	tk.Must(t, err)
	stopped := calls.Load()
	tk.Equal(t, stopped >= 3, true)
	tk.Equal(t, s.pollStop == nil, true)
	time.Sleep(90 * time.Millisecond)
	tk.Equal(t, calls.Load(), stopped)
	_, err = s.UpdateAlerts(M{"backgroundPollSec": 1800})
	tk.Must(t, err)
	s.Close()
}
