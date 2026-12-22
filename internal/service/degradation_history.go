package service

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/lock"
	"github.com/yanamianna0501/codex-account-manager/internal/metrics"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

type degradationSettings struct {
	PelicanEffort string  `json:"pelican_effort"`
	Auto          bool    `json:"auto_probe_enabled"`
	Budget        int     `json:"daily_budget"`
	Concurrency   int     `json:"max_concurrency"`
	Cooldown      int     `json:"per_slot_cooldown_sec"`
	Timeout       int     `json:"timeout_sec"`
	Minimum       int     `json:"min_baseline_samples"`
	Ratio         float64 `json:"reasoning_drop_ratio"`
	Suspect       int     `json:"suspect_streak"`
	High          int     `json:"high_risk_streak"`
}

func defaultDegradation() degradationSettings {
	return degradationSettings{PelicanEffort: "medium", Budget: 12, Concurrency: 1, Cooldown: 600, Timeout: 180, Minimum: 5, Ratio: 0.3, Suspect: 2, High: 3}
}

func validCanaryEffort(effort string) bool {
	switch effort {
	case "", "low", "medium", "high", "xhigh", "max":
		return true
	}
	return false
}

func (c degradationSettings) valid() bool {
	return validCanaryEffort(c.PelicanEffort) && !c.Auto &&
		c.Budget >= 0 && c.Budget <= 100 && c.Concurrency >= 1 && c.Concurrency <= 3 &&
		c.Cooldown >= 0 && c.Cooldown <= 86400 && c.Timeout >= 1 && c.Timeout <= 300 &&
		c.Minimum >= 3 && c.Minimum <= 50 && c.Ratio >= 0.01 && c.Ratio <= 0.9 &&
		c.Suspect >= 1 && c.Suspect <= 10 && c.High >= 2 && c.High >= c.Suspect && c.High <= 20
}

type degradationRecord struct {
	metrics.Observation
	*SVGMetrics
	ID      string `json:"id"`
	Scope   string `json:"scope"`
	Source  string `json:"source"`
	Version string `json:"probe_version"`
	Task    string `json:"task,omitempty"`
	Pass    *bool  `json:"pass,omitempty"`
}

type binding struct {
	Scope string `json:"scope"`
	Since int64  `json:"since"`
	Seen  int64  `json:"seen"`
}

type degradationHistory struct {
	Version  int                 `json:"version"`
	Day      int64               `json:"day"`
	Used     int                 `json:"used"`
	Last     map[string]int64    `json:"last"`
	Bindings map[string]binding  `json:"bindings"`
	Records  []degradationRecord `json:"records"`
}

func decodeStrict(raw []byte, v any) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(v) == nil && d.Decode(new(any)) == io.EOF
}

func readDiagnostic(path string, limit int64, v any) error {
	f, e := paths.Open(path, os.O_RDONLY)
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	if e != nil {
		return e
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, limit+1))
	if e != nil || int64(len(raw)) > limit || !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) || !decodeStrict(raw, v) {
		return wire.Conflict("诊断缓存无效，已保留原文件并暂停检测")
	}
	return nil
}

func saveDiagnostic(path string, v any) error {
	raw, e := json.Marshal(v)
	if e != nil {
		return e
	}
	return paths.Write(path, string(raw)+"\n")
}

func (s *Service) diagnosticLock() (*os.File, error) {
	if e := paths.Private(s.P.Manager); e != nil {
		return nil, e
	}
	return lock.Acquire(filepath.Join(s.P.Manager, "degradation.flock"), true)
}

func (s *Service) settings(changes M) (degradationSettings, error) {
	cfg := defaultDegradation()
	path := filepath.Join(s.P.Manager, "degradation_settings.json")
	if e := readDiagnostic(path, 4096, &cfg); e != nil {
		return cfg, e
	}
	if !cfg.valid() {
		return cfg, wire.Conflict("检测设置无效，请检查缓存")
	}
	if changes == nil {
		return cfg, nil
	}
	raw, _ := json.Marshal(cfg)
	var known M
	json.Unmarshal(raw, &known)
	for k, v := range changes {
		if _, ok := known[k]; !ok || v == nil {
			return cfg, wire.Bad("未知或空的检测设置")
		}
	}
	raw, e := json.Marshal(changes)
	if e != nil || !decodeStrict(raw, &cfg) || !cfg.valid() {
		return cfg, wire.Bad("检测设置超出范围，高风险连续次数须不低于可疑次数，仅支持手动检测")
	}
	return cfg, saveDiagnostic(path, cfg)
}

func (s *Service) DegradationSettings(changes M) (M, error) {
	l, e := s.diagnosticLock()
	if e != nil {
		return nil, e
	}
	defer l.Close()
	cfg, e := s.settings(changes)
	if e != nil {
		return nil, e
	}
	raw, _ := json.Marshal(cfg)
	var out M
	json.Unmarshal(raw, &out)
	return out, nil
}

// Both passive ingestion and paid reservations serialize across processes.
// A failed write never authorizes an execution.
func (s *Service) diagnostics(fn func(*degradationHistory, degradationSettings) (bool, error)) error {
	l, e := s.diagnosticLock()
	if e != nil {
		return e
	}
	defer l.Close()
	cfg, e := s.settings(nil)
	if e != nil {
		return e
	}
	path := filepath.Join(s.P.Manager, "degradation_history.json")
	var h degradationHistory
	if !paths.Exists(path) {
		h = degradationHistory{Version: 1, Last: map[string]int64{}, Bindings: map[string]binding{}}
	}
	if e = readDiagnostic(path, 8<<20, &h); e != nil {
		return e
	}
	if h.Version != 1 || h.Last == nil || h.Bindings == nil || h.Used < 0 || h.Used > 100 || len(h.Records) > 4096 {
		return wire.Conflict("检测历史无效，已暂停检测")
	}
	for i := range h.Records {
		r := &h.Records[i]
		if !accountDigestRE.MatchString(r.ID) || !accountDigestRE.MatchString(r.Scope) || r.At <= 0 || metrics.Label(r.Version) == "" {
			return wire.Conflict("检测记录无效")
		}
		switch r.Source {
		case "rollout", "dispatch", "failure", "canary":
		default:
			return wire.Conflict("检测来源无效")
		}
		if r.Task != "" && !validTask(r.Task) {
			return wire.Conflict("检测任务无效")
		}
		if m := r.SVGMetrics; m != nil && (r.Task != "pelican" || r.Source != "canary" || !m.validRecord()) {
			return wire.Conflict("鹈鹕检测记录无效")
		}
		r.Clean()
	}
	now := time.Now().UnixMilli()
	if day := now / 86400000; day > h.Day {
		h.Day = day
		h.Used = 0
	}
	changed, e := fn(&h, cfg)
	if !changed || e != nil {
		return e
	}
	for id, v := range h.Last {
		if now-v > 86400000 {
			delete(h.Last, id)
		}
	}
	for id, v := range h.Bindings {
		if now-v.Seen > historyLifetime*1000 {
			delete(h.Bindings, id)
		}
	}
	if len(h.Bindings) > 4096 || len(h.Last) > 256 {
		return wire.Conflict("诊断缓存已达上限")
	}
	return saveDiagnostic(path, h)
}

func (h *degradationHistory) add(rows []degradationRecord) bool {
	seen := map[string]int{}
	for i, r := range h.Records {
		seen[r.ID] = i
	}
	changed := false
	now := time.Now().UnixMilli()
	for _, r := range rows {
		if r.At < now-historyLifetime*1000 || r.At > now+60000 {
			continue
		}
		if i, ok := seen[r.ID]; ok {
			if h.Records[i].Source == "failure" && r.Source == "dispatch" && h.Records[i].Scope == r.Scope {
				h.Records[i] = r
				changed = true
			}
			continue
		}
		seen[r.ID] = len(h.Records)
		h.Records = append(h.Records, r)
		changed = true
	}
	if !changed && (len(h.Records) == 0 || h.Records[len(h.Records)-1].At >= now-historyLifetime*1000) {
		return false
	}
	slices.SortStableFunc(h.Records, func(a, b degradationRecord) int { return cmp.Compare(b.At, a.At) })
	counts := map[string]int{}
	kept := h.Records[:0]
	for _, r := range h.Records {
		if len(kept) >= 4096 || r.At < now-historyLifetime*1000 {
			break
		}
		key := r.Scope
		if r.Source == "canary" {
			key += ":canary"
		}
		if counts[key] < 128 {
			kept = append(kept, r)
			counts[key]++
		}
	}
	h.Records = kept
	return true
}
