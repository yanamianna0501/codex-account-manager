package service

import (
	"context"
	"math/big"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/lock"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	tk "github.com/yanamianna0501/codex-account-manager/internal/testkit"
)

func TestCialloScore(t *testing.T) {
	tk.Equal(t, canaryTasks["ciallo"], "Ciallo")
	for _, answer := range []string{"Ciallo～(∠・ω< )⌒☆", "Ciallo～(∠・ω< )⌒★", "(∠·ω<)⌒☆", "Ciallo～(∠・ω＜ )⌒★\n欢迎回来", "( ∠ . ω < ) ⌒", "(∠．ω<)⌒", "(∠ω<)⌒"} {
		if !canaryScore("ciallo", answer) {
			t.Errorf("missed signature in %q", answer)
		}
	}
	for _, answer := range []string{"Ciallo!", "Ciao", "Ciallo～主人，猫娘女仆来啦，喵！", "Ciallo～主人，今天想让猫娘女仆帮你做什么呀？喵！", "Ciallo～主人，欢迎回来喵！主人今天想做什么呢？", ""} {
		if canaryScore("ciallo", answer) {
			t.Errorf("unexpected match in %q", answer)
		}
	}
}

func TestCanaryAnswers(t *testing.T) {
	// Remove one candy per child. Four ordered variables in [0,4] sum
	// to 8. Subtract the disjoint cases where one variable is >= 5.
	choose := func(n int64) int64 { return new(big.Int).Binomial(n, 3).Int64() }
	tk.Equal(t, choose(11)-4*choose(6), int64(85))
	count := 0
	for a := 1; a <= 5; a++ {
		for b := 1; b <= 5; b++ {
			for c := 1; c <= 5; c++ {
				for d := 1; d <= 5; d++ {
					if a+b+c+d == 12 {
						count++
					}
				}
			}
		}
	}
	tk.Equal(t, count, 85)
	for task, ans := range map[string]string{"candy": "85", "constraint": `{ "order": [2, 1, 3] }`, "code": "12"} {
		tk.Equal(t, canaryScore(task, ans+"\n"), true)
		tk.Equal(t, canaryScore(task, ans+" extra"), false)
	}
	for _, bad := range []string{`{"order":[2,1,3],"order":[2,1,3]}`, `{"order":[1,2,3]}`, `{"order":[2,1,3],"x":1}`} {
		tk.Equal(t, canaryScore("constraint", bad), false)
	}
	r := readCanary(strings.NewReader(`{"type":"item.completed","item":{"type":"reasoning","text":"HIDDEN"}}
{"type":"item.completed","item":{"type":"agent_message","text":"85"}}
{"type":"turn.completed","usage":{"input_tokens":2,"output_tokens":1}}
`), "candy")
	if r.pass == nil || !*r.pass || *r.Output != 1 {
		t.Fatal("JSON scoring failed")
	}
}

func awaitCanary(t *testing.T, s *Service, job M) M {
	t.Helper()
	until := time.Now().Add(8 * time.Second)
	for time.Now().Before(until) {
		j, e := s.CanaryJob(job["id"].(string), false)
		tk.Must(t, e)
		if j["status"] == "completed" || j["status"] == "cancelled" {
			return j
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("job timeout")
	return nil
}
func TestCanaryEffort(t *testing.T) {
	for _, tc := range []struct {
		name                string
		request             M
		settings            M
		effective, recorded string
	}{
		{"pelican", nil, nil, "medium", "medium"},
		{"configured", M{"effort": "default"}, M{"pelican_effort": "low"}, "low", "low"},
		{"configured slot", nil, M{"pelican_effort": ""}, "", "max"},
		{"explicit slot", M{"effort": ""}, nil, "", "max"},
		{"override", M{"effort": "high"}, M{"pelican_effort": "low"}, "high", "high"},
		{"candy", M{"task": "candy"}, nil, "", "max"},
		{"candy override", M{"task": "candy", "effort": "xhigh"}, nil, "xhigh", "xhigh"},
		{"ciallo", M{"task": "ciallo"}, nil, "", "max"},
		{"ciallo override", M{"task": "ciallo", "effort": "high"}, nil, "high", "high"},
		{"traditional", M{"task": "all", "effort": "default"}, nil, "", "max"},
		{"traditional override", M{"task": "all", "effort": "low"}, nil, "low", "low"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := fixture(t)
			path := filepath.Join(s.P.Slot("acc1"), "config.toml")
			const config = "model_reasoning_effort = \"max\"\n"
			tk.Write(t, path, config)
			_, err := s.DegradationSettings(tc.settings)
			tk.Must(t, err)
			s.canary.runner = func(_ context.Context, q canaryRequest) canaryResult {
				if q.effort != tc.effective {
					t.Errorf("runner effort = %q, want %q", q.effort, tc.effective)
				}
				pass := true
				return canaryResult{pass: &pass}
			}
			job, err := s.StartCanary("acc1", tc.request)
			tk.Must(t, err)
			tk.Equal(t, job["effective_effort"], tc.effective)
			result := awaitCanary(t, s, job)["results"].([]M)[0]
			tk.Equal(t, result["status"], "completed")
			records := result["records"].([]degradationRecord)
			for _, record := range records {
				tk.Equal(t, record.Effort, tc.recorded)
			}
			tk.Equal(t, tk.Text(t, path), config)
			if records[0].Task == "pelican" {
				gallery, err := s.Pelicans()
				tk.Must(t, err)
				items := gallery["items"].([]pelicanItem)
				tk.Equal(t, len(items), 1)
				tk.Equal(t, items[0].Effort, tc.recorded)
			}
			if tc.name == "pelican" {
				probe := records[0]
				probe.Reasoning = new(int64)
				higher := probe
				higher.Effort = "max"
				d := diagnose([]degradationRecord{probe, higher}, defaultDegradation(), false)
				baselines := d["baseline"].([]M)
				tk.Equal(t, len(baselines), 2)
				tk.Equal(t, baselines[0]["effort"], "medium")
				tk.Equal(t, baselines[1]["effort"], "max")
			}
		})
	}
}

func TestCanaryAdmission(t *testing.T) {
	s := fixture(t)
	var calls atomic.Int32
	s.canary.runner = func(ctx context.Context, q canaryRequest) canaryResult {
		calls.Add(1)
		if q.home != s.P.Slot(q.slot) || !validTask(q.task) {
			t.Error("unbound command")
		}
		pass := true
		return canaryResult{pass: &pass}
	}
	_, e := s.DegradationSettings(M{"daily_budget": 4})
	tk.Must(t, e)
	probe := func(name string, b M) M {
		j, e := s.StartCanary(name, b)
		tk.Must(t, e)
		return awaitCanary(t, s, j)["results"].([]M)[0]
	}
	tk.Equal(t, probe("acc1", M{"task": "all"})["status"], "completed")
	tk.Equal(t, calls.Load(), int32(3))
	tk.Equal(t, probe("acc1", M{"task": "code"})["message"], "该槽位仍在检测冷却期")
	tk.Equal(t, probe("acc2", M{"task": "all"})["message"], "今日检测预算不足")
	tk.Equal(t, probe("acc2", M{"mode": "dispatch", "task": "constraint"})["status"], "completed")
	tk.Equal(t, calls.Load(), int32(4))
	s2 := New(s.P)
	defer s2.Close()
	s2.canary.runner = s.canary.runner
	j, e := s2.StartCanary("acc3", M{"task": "code"})
	tk.Must(t, e)
	tk.Equal(t, awaitCanary(t, s2, j)["results"].([]M)[0]["status"], "skipped")
	tk.Equal(t, calls.Load(), int32(4))
	lease, e := lock.Acquire(filepath.Join(s.State.Leases, paths.Key(s.P.Slot("acc3"))+".123.mock.lease"), true)
	tk.Must(t, e)
	defer lease.Close()
	_, e = s.StartCanary("acc3", nil)
	tk.Code(t, e, 409)
	tk.Equal(t, calls.Load(), int32(4))
}

func TestCanaryConcurrencyAndCancel(t *testing.T) {
	s := fixture(t)
	_, e := s.DegradationSettings(M{"max_concurrency": 2, "per_slot_cooldown_sec": 0})
	tk.Must(t, e)
	started := make(chan struct{}, 4)
	var active, peak atomic.Int32
	s.canary.runner = func(ctx context.Context, q canaryRequest) canaryResult {
		n := active.Add(1)
		defer active.Add(-1)
		for p := peak.Load(); p < n && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		started <- struct{}{}
		<-ctx.Done()
		return canaryResult{}
	}
	j, e := s.StartCanary("", M{"task": "code"})
	tk.Must(t, e)
	for range 2 {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("did not reach allowed concurrency")
		}
	}
	time.Sleep(200 * time.Millisecond)
	tk.Equal(t, active.Load(), int32(2))
	_, e = s.CanaryJob(j["id"].(string), true)
	tk.Must(t, e)
	tk.Equal(t, awaitCanary(t, s, j)["status"], "cancelled")
	tk.Equal(t, peak.Load(), int32(2))
	tk.Equal(t, active.Load(), int32(0))
	_, e = s.DegradationSettings(M{"timeout_sec": 1})
	tk.Must(t, e)
	j, e = s.StartCanary("acc1", M{"task": "code"})
	tk.Must(t, e)
	tk.Equal(t, awaitCanary(t, s, j)["results"].([]M)[0]["status"], "timeout")
}

func TestCanarySharedCapacity(t *testing.T) {
	s := fixture(t)
	other := New(s.P)
	defer other.Close()
	slots, e := s.diagnosticSlots(nil, "")
	tk.Must(t, e)
	_, release, e := s.reserve(context.Background(), slots[0], 1)
	tk.Must(t, e)
	defer release()
	_, _, e = other.reserve(context.Background(), slots[1], 1)
	tk.Code(t, e, 409)
	detail, e := other.Degradation(slots[1].name)
	tk.Must(t, e)
	tk.Equal(t, detail["budget_remaining"], 11)
}
