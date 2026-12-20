package service

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/lock"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

func alertDefaults() M {
	return M{"enabled": true, "fiveHourWarn": 20, "fiveHourCrit": 5, "weeklyWarn": 25, "weeklyCrit": 10,
		"etaWarnMinutes": 120, "browserNotify": false, "backgroundPollSec": 0}
}

func applyAlertSettings(cfg, input M) error {
	for k, v := range input {
		switch k {
		case "enabled", "browserNotify":
			if _, ok := v.(bool); !ok {
				return wire.Bad("告警开关应为布尔值")
			}
		case "fiveHourWarn", "fiveHourCrit", "weeklyWarn", "weeklyCrit", "etaWarnMinutes", "backgroundPollSec":
			n, ok := integer(v)
			if !ok {
				return wire.Bad("告警设置须为整数")
			}
			switch k {
			case "backgroundPollSec":
				if n != 0 && (n < 300 || n > 1800) {
					return wire.Bad("后台轮询应为 0 或 300 至 1800 秒")
				}
			case "etaWarnMinutes":
				if n < 0 || n > 10080 {
					return wire.Bad("预计耗尽提醒应为 0 至 10080 分钟")
				}
			default:
				if n < 0 || n > 100 {
					return wire.Bad("剩余额度阈值应为 0 至 100")
				}
			}
			v = n
		default:
			return wire.Bad("未知告警设置")
		}
		cfg[k] = v
	}
	if cfg["fiveHourCrit"].(int) > cfg["fiveHourWarn"].(int) || cfg["weeklyCrit"].(int) > cfg["weeklyWarn"].(int) {
		return wire.Bad("严重阈值不能高于预警阈值")
	}
	return nil
}

const alertsWarning = "告警设置无法读取，已暂停告警并保留原文件。请检查 alerts.json 和配置目录权限。"

func (s *Service) alertStore(changes M) (M, error) {
	dir := s.P.ManagerConfig()
	if err := paths.Private(dir); err != nil {
		return nil, err
	}
	l, err := lock.Acquire(filepath.Join(dir, "alerts.flock"), true)
	if err != nil {
		return nil, err
	}
	defer l.Close()
	path := filepath.Join(dir, "alerts.json")
	cfg := alertDefaults()
	raw, err := paths.ReadRequired(path)
	if err == nil {
		var saved M
		if wire.Decode(strings.NewReader(raw), &saved) != nil || saved == nil || applyAlertSettings(cfg, saved) != nil {
			return nil, wire.Conflict(alertsWarning)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if changes != nil {
		if err := applyAlertSettings(cfg, changes); err != nil {
			return nil, err
		}
		b, err := json.Marshal(cfg)
		if err != nil {
			return nil, err
		}
		if err = paths.Write(path, string(b)+"\n"); err != nil {
			return nil, err
		}
	}
	return cfg, nil
}

func (s *Service) Alerts() M {
	cfg, err := s.alertStore(nil)
	if err != nil {
		cfg = alertDefaults()
		cfg["enabled"] = false
		cfg["warning"] = alertsWarning
	}
	return cfg
}

func (s *Service) UpdateAlerts(input M) (M, error) {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	cfg, err := s.alertStore(input)
	if err != nil {
		return nil, err
	}
	s.configurePoll(cfg["backgroundPollSec"].(int))
	return cfg, nil
}

// Called at startup or under runMu. A stopped timer may already be waiting
// behind auto-balance, so re-check the generation after acquiring runMu.
func (s *Service) configurePoll(seconds int) {
	if s.pollSeconds == seconds || s.ctx.Err() != nil {
		return
	}
	if s.pollStop != nil {
		close(s.pollStop)
		s.pollStop = nil
	}
	s.pollSeconds = seconds
	if seconds == 0 {
		return
	}
	stop := make(chan struct{})
	s.pollStop = stop
	delay := time.Duration(seconds) * s.intervalUnit
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-stop:
				return
			case <-time.After(delay):
			}
			s.runMu.Lock()
			if s.ctx.Err() != nil || s.pollStop != stop {
				s.runMu.Unlock()
				return
			}
			if current := s.Alerts()["backgroundPollSec"].(int); current != seconds {
				s.configurePoll(current)
			} else if _, err := s.Overview(true, "", true); err == nil {
				s.mu.Lock()
				s.pollRevision++
				s.mu.Unlock()
			}
			s.runMu.Unlock()
		}
	}()
}

func (q quotaSample) window(weekly bool) (*float64, *int64) {
	if weekly {
		return q.WeekUsed, q.WeekReset
	}
	return q.FiveUsed, q.FiveReset
}

// Use the actual latest observation even if it was deduplicated on disk.
// Stop at the first cycle boundary, never joining separated reset cycles.
func burnETA(points []quotaSample, last quotaSample, weekly bool, now int64) M {
	lookback, minSpan := int64(7200), int64(600)
	if weekly {
		lookback, minSpan = 86400, 7200
	}
	used, reset := last.window(weekly)
	end := resetTime(reset)
	if used == nil || !validUsage(used) || last.At > now || last.At < now-lookback || end != 0 && end <= now {
		return nil
	}
	first, at := *used, last.At
	for i := len(points) - 1; i >= 0; i-- {
		q := points[i]
		if q.At > last.At {
			continue
		}
		if q.At < now-lookback {
			break
		}
		n, r := q.window(weekly)
		if n == nil {
			continue
		}
		if !sameCycle(r, reset) || !validUsage(n) {
			break
		}
		first, at = *n, q.At
	}
	if last.At-at < minSpan || *used <= first {
		return nil
	}
	burn := (*used - first) * 3600 / float64(last.At-at)
	eta := (100 - *used) / burn * 3600
	if math.IsInf(eta, 0) || math.IsNaN(eta) {
		return nil
	}
	return M{"burnPerHour": burn, "etaSec": eta, "willExhaustBeforeReset": end == 0 || eta < float64(end-now)}
}

func quotaAlerts(cfg, item M, points []quotaSample, current quotaSample, now int64) M {
	reasons := []string{}
	out := M{"level": "ok", "reasons": reasons}
	if cfg["enabled"] != true || !liveQuota(item) || item["availability"] == "cooling" || wire.Num(wire.Obj(item["cooldown"])["until"]) > float64(now) {
		return out
	}
	for _, k := range []string{"fiveHour", "weekly"} {
		weekly := k == "weekly"
		label := "5 小时"
		if weekly {
			label = "每周"
		}
		used, _ := quotaWindow(wire.Obj(item["rateLimits"])[k])
		if used == nil {
			continue
		}
		remaining := 100 - *used
		if remaining <= float64(cfg[k+"Warn"].(int)) {
			reasons = append(reasons, label+"剩余额度低")
			if remaining <= float64(cfg[k+"Crit"].(int)) {
				out["level"] = "crit"
			}
		}
		if eta := burnETA(points, current, weekly, now); eta != nil {
			out[k+"Eta"] = eta
			minutes := cfg["etaWarnMinutes"].(int)
			if minutes > 0 && eta["willExhaustBeforeReset"] == true && eta["etaSec"].(float64) <= float64(minutes*60) {
				reasons = append(reasons, label+"额度预计即将耗尽")
			}
		}
	}
	if len(reasons) > 0 && out["level"] == "ok" {
		out["level"] = "warn"
	}
	out["reasons"] = reasons
	return out
}

func (s *Service) attachAlerts(result M, slots []M, jobs []*job, now int64) {
	cfg := s.Alerts()
	result["alerts"] = cfg
	h, err := s.readQuotaHistory()
	if err != nil {
		result["quotaHistoryWarning"] = historyWarning
	}
	for i, j := range jobs {
		if j.historyFailed {
			result["quotaHistoryWarning"] = historyWarning
		}
		if err != nil || j.historyFailed {
			slots[i]["quotaHistoryWarning"] = historyWarning
		}
		slots[i]["quotaAlerts"] = quotaAlerts(cfg, slots[i], h[j.verified], j.sample, now)
	}
}
