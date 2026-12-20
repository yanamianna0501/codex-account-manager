package service

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/dispatch"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

func defaults() M {
	return M{
		"enabled":          false,
		"mode":             "fiveHour",
		"intervalSec":      300,
		"respectPreferred": true,
		"demoteDuplicates": true,
		"lastRunAt":        nil,
		"lastOrder":        []string{},
		"lastChanged":      false,
		"lastReason":       nil,
		"lastError":        nil,
		"history":          []M{},
	}
}

func integer(v any) (int, bool) {
	switch x := v.(type) {
	case int:
		return x, true
	case int64:
		return int(x), true
	case json.Number:
		n, e := x.Int64()
		return int(n), e == nil
	}
	return 0, false
}

func settings(input M, saved bool) (M, error) {
	out := M{}
	for k, v := range input {
		valid := false
		switch k {
		case "enabled", "respectPreferred", "demoteDuplicates":
			_, valid = v.(bool)
		case "mode":
			_, valid = v.(string)
			if valid && !slices.Contains([]string{"fiveHour", "weekly", "combined", "weeklyReset"}, wire.Str(v)) {
				return nil, wire.Bad("请选择有效的均衡策略")
			}
		case "intervalSec":
			n, ok := integer(v)
			valid = ok
			if ok && (n < 60 || n > 3600) {
				return nil, wire.Bad("均衡间隔应为 60 至 3600 秒")
			}
			v = n
		default:
			if !saved {
				return nil, wire.Bad("自动均衡设置字段无效")
			}
			switch k {
			case "lastRunAt":
				_, ok := integer(v)
				valid = v == nil || ok
			case "lastChanged":
				_, valid = v.(bool)
			case "lastReason", "lastError":
				_, ok := v.(string)
				valid = v == nil || ok
			case "lastOrder":
				values, ok := v.([]any)
				valid = ok
				list := []string{}
				for _, item := range values {
					n := wire.Str(item)
					valid = valid && paths.Valid(n)
					list = append(list, n)
				}
				v = list
			case "history":
				items, ok := v.([]any)
				valid = ok && len(items) <= 50
				list := []M{}
				if ok {
					for _, item := range items {
						m := wire.Obj(item)
						if m == nil {
							valid = false
							break
						}
						list = append(list, m)
					}
				}
				v = list
			}
		}
		if !valid {
			return nil, wire.Bad(k + " 参数类型无效")
		}
		out[k] = v
	}
	return out, nil
}

func loadBalance(p paths.Paths) M {
	status := defaults()
	path := filepath.Join(p.Manager, "auto_balance.json")
	if !paths.Exists(p.Manager) {
		return status
	}
	if paths.Private(p.Manager) == nil {
		if !paths.Exists(path) {
			return status
		}
		raw, e := paths.Read(path)
		var saved M
		if e == nil && wire.Decode(strings.NewReader(raw), &saved) == nil && saved != nil {
			if changes, e := settings(saved, true); e == nil {
				maps.Copy(status, changes)
				return status
			}
		}
	}
	status["lastError"] = "自动均衡设置无法读取，已暂停，请检查后重新保存"
	return status
}

func (s *Service) Balance() M {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := maps.Clone(s.balance)
	result["lastOrder"] = slices.Clone(s.balance["lastOrder"].([]string))
	// Keep the compact status response backward compatible. The maintenance
	// endpoint exposes the complete ring through BalanceHistory.
	result["history"] = []M{}
	return result
}

func (s *Service) BalanceHistory() M {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := maps.Clone(s.balance)
	result["lastOrder"] = slices.Clone(s.balance["lastOrder"].([]string))
	if history, ok := s.balance["history"].([]M); ok {
		result["history"] = slices.Clone(history)
	}
	return result
}

func (s *Service) saveBalance(changes M, expected string) (M, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, e := s.State.Lock(expected)
	if e != nil {
		return nil, e
	}
	defer l.Close()
	data := maps.Clone(s.balance)
	maps.Copy(data, changes)
	if e = paths.Private(s.P.Manager); e != nil {
		return nil, e
	}
	raw, e := json.MarshalIndent(data, "", "  ")
	if e != nil {
		return nil, e
	}
	if e = paths.Write(filepath.Join(s.P.Manager, "auto_balance.json"), string(raw)+"\n"); e != nil {
		return nil, e
	}
	s.balance = data
	return maps.Clone(data), nil
}

func (s *Service) startWorker() {
	s.worker.Do(func() { s.bg.Add(1); go s.loop() })
}

func (s *Service) loop() {
	defer s.bg.Done()
	for {
		cfg := s.Balance()
		var tick <-chan time.Time
		if cfg["enabled"] == true {
			tick = time.After(time.Duration(cfg["intervalSec"].(int)) * s.intervalUnit)
		}
		select {
		case <-s.ctx.Done():
			return
		case <-s.wake:
			continue
		case <-tick:
		}
		s.runMu.Lock()
		select {
		case <-s.ctx.Done():
			s.runMu.Unlock()
			return
		case <-s.wake:
		default:
			if _, e := s.run(true, ""); e != nil {
				s.mu.Lock()
				s.balance["lastError"] = "无法保存均衡状态，请检查文件权限"
				s.mu.Unlock()
			}
		}
		s.runMu.Unlock()
	}
}

func (s *Service) UpdateBalance(input M, now bool, version ...string) (M, error) {
	changes, e := settings(input, false)
	if e != nil {
		return nil, e
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()
	expected := first(version)
	status, e := s.saveBalance(changes, expected)
	if e != nil {
		return nil, e
	}
	if status["enabled"] == true {
		s.startWorker()
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	if now {
		return s.run(false, expected)
	}
	return status, nil
}

func (s *Service) RunBalance(version ...string) (M, error) {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	return s.run(false, first(version))
}

func (s *Service) run(automatic bool, expected string) (M, error) {
	status := M{"lastRunAt": time.Now().Unix(), "lastChanged": false, "lastReason": nil, "lastError": nil}
	if s.P.Priority != "" || os.Getenv("CODEX_PRIORITY") != "" {
		status["lastError"] = "环境变量 CODEX_PRIORITY 已生效，自动均衡跳过写入"
		return s.saveBalance(status, expected)
	}
	if expected != "" {
		l, e := s.State.Lock(expected)
		if e != nil {
			return nil, e
		}
		l.Close()
	}
	data, e := s.Overview(true, "", automatic)
	if e == nil && expected != "" && data["routingVersion"] != expected {
		return nil, wire.Conflict("调度状态已变化，请刷新后重试")
	}
	if s.ctx.Err() != nil {
		return s.Balance(), nil
	}
	if e == nil {
		cfg := s.Balance()
		pref := ""
		if cfg["respectPreferred"] == true {
			pref = wire.Str(data["effectivePreferred"])
		}
		order := dispatch.QuotaOrder(data["slots"].([]M), wire.Str(cfg["mode"]), pref, cfg["demoteDuplicates"] == true)
		changed := !slices.Equal(order, data["priority"].([]string))
		if changed {
			e = s.State.SavePriority(order, data)
		}
		if e == nil {
			status["lastOrder"] = order
			status["lastChanged"] = changed
			status["lastReason"] = "当前顺序已最优"
			if changed {
				status["lastReason"] = "已更新优先级"
			}
		}
	}
	if e != nil {
		status["lastError"] = "均衡失败，请检查槽位、调度文件及权限"
		if code, msg := wire.Public(e); code == 409 {
			if expected != "" {
				return nil, e
			}
			status["lastError"] = msg
		}
	}
	result, saveErr := s.saveBalance(status, "")
	if saveErr == nil {
		s.mu.Lock()
		entry := M{"at": status["lastRunAt"], "mode": s.balance["mode"], "changed": status["lastChanged"], "order": status["lastOrder"], "reason": status["lastReason"], "error": status["lastError"]}
		history, _ := s.balance["history"].([]M)
		history = append([]M{entry}, history...)
		if len(history) > 50 {
			history = history[:50]
		}
		s.balance["history"] = history
		s.mu.Unlock()
		// Persist the ring while keeping all legacy last* fields intact.
		_, _ = s.saveBalance(M{"history": history}, "")
	}
	return result, saveErr
}
