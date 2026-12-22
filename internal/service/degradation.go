package service

import (
	"cmp"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/lock"
	"github.com/yanamianna0501/codex-account-manager/internal/metrics"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/rpc"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

type diagnosticSlot struct {
	name, id, ref, scope string
	cutoff               int64
	busy, disabled       bool
}

func scopeKey(id, ref string, cutoff int64) string {
	if ref == "" {
		ref = id
	}
	return wire.Hash(strings.Join([]string{id, ref, strconv.FormatInt(cutoff, 10)}, "|"))
}

// Snapshot the same non-secret account references that dispatch uses. Never
// schedule account reads or wait for running quota probes from a detail view.
func (s *Service) diagnosticSlots(items []M, only string) ([]diagnosticSlot, error) {
	l, e := s.State.Lock()
	if e != nil {
		return nil, e
	}
	defer l.Close()
	if items == nil {
		view, e := s.State.Snapshot(true)
		if e != nil {
			return nil, e
		}
		items = view["slots"].([]M)
	}
	cuts, _, e := s.records.Snapshot()
	if e != nil {
		return nil, e
	}
	var idx slotIndexFile
	raw, e := paths.Read(filepath.Join(s.P.Manager, "slot_account_names.json"))
	if e != nil {
		return nil, e
	}
	if raw != "" && (wire.Decode(strings.NewReader(raw), &idx) != nil || idx.SchemaVersion != 1) {
		return nil, wire.Conflict("账号索引不可用")
	}
	var slots []diagnosticSlot
	for _, item := range items {
		name := wire.Str(item["canonical"])
		if only != "" && name != only && item["slot"] != only {
			continue
		}
		id := wire.Str(item["identity"])
		if id == "" || paths.Key(s.P.Slot(name)) != id {
			continue
		}
		ref := idx.Slots[name].AccountRef
		if !indexRef.MatchString(ref) {
			ref = ""
		}
		cut := cuts[name]
		if math.IsInf(cut, 0) || math.IsNaN(cut) || s.Logins.Active(map[string]string{name: ""}) {
			continue
		}
		ms := int64(math.Ceil(cut * 1000))
		slots = append(slots, diagnosticSlot{name: name, id: id, ref: ref, scope: scopeKey(id, ref, ms), cutoff: ms,
			busy: item["leaseStatus"] == "active" || item["leaseStatus"] == "unknown", disabled: item["disabled"] == true})
	}
	if only != "" && len(slots) == 0 {
		return nil, os.ErrNotExist
	}
	return slots, nil
}

func (s *Service) collect(slots []diagnosticSlot) (map[string]M, error) {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	if s.scans == nil || len(s.scans) > 256 {
		s.scans = map[string]*rpc.RolloutMetrics{}
	}
	attempts := s.State.Telemetry()
	incoming := map[string][]degradationRecord{}
	bound := map[string]bool{}
	for _, slot := range slots {
		home, e := s.P.Require(slot.name)
		if e != nil || paths.Key(home) != slot.id {
			continue
		}
		if s.scans[slot.id] == nil {
			s.scans[slot.id] = &rpc.RolloutMetrics{}
		}
		// A temporary probe rollout must never become a second, passive sample.
		var turns []rpc.TurnMetric
		if held, err := lock.Acquire(filepath.Join(s.P.Manager, "canary-"+slot.id+".flock"), false); err == nil {
			turns = s.scans[slot.id].Scan(home)
			held.Close()
		}
		for _, t := range turns {
			incoming[slot.id] = append(incoming[slot.id], degradationRecord{Observation: t.Observation, ID: wire.Hash(slot.id + t.ID), Scope: slot.scope, Source: "rollout", Version: "passive-v1"})
		}
		for _, a := range attempts {
			if a.Identity != "" && a.Identity != slot.id || a.Identity == "" && a.Slot != slot.name || a.AccountRef != "" && a.AccountRef != slot.ref {
				continue
			}
			// Keep a legacy filename tied to its first slot, even if the name
			// is subsequently reused for a different physical directory.
			if a.AccountRef != "" && a.Identity != "" {
				bound[a.ID] = true
			}
			incoming[slot.id] = append(incoming[slot.id], degradationRecord{Observation: a.Observation, ID: a.ID, Scope: slot.scope, Source: a.Source, Version: "dispatch-v1"})
		}
	}
	out := map[string]M{}
	err := s.diagnostics(func(h *degradationHistory, cfg degradationSettings) (bool, error) {
		var rows []degradationRecord
		changed := false
		now := time.Now().UnixMilli()
		for _, slot := range slots {
			b := h.Bindings[slot.id]
			// A changed account without a switch journal timestamp is an unknown
			// boundary. Do not replay older unbound files into the new account.
			if b.Scope != "" && b.Scope != slot.scope {
				b.Since = slot.cutoff
				if b.Since <= b.Seen {
					b.Since = now
				}
			}
			b.Since = max(b.Since, slot.cutoff)
			if b.Scope != slot.scope || now-b.Seen > 86400000 {
				b.Scope = slot.scope
				b.Seen = now
				h.Bindings[slot.id] = b
				changed = true
			}
			for _, r := range incoming[slot.id] {
				if r.At >= b.Since || bound[r.ID] && r.At >= slot.cutoff {
					rows = append(rows, r)
				}
			}
		}
		changed = h.add(rows) || changed
		byScope := map[string][]degradationRecord{}
		for _, r := range h.Records {
			byScope[r.Scope] = append(byScope[r.Scope], r)
		}
		for _, slot := range slots {
			detail := diagnose(byScope[slot.scope], cfg, slot.busy)
			detail["slot"] = slot.name
			detail["settings"] = cfg
			detail["budget_remaining"] = max(0, cfg.Budget-h.Used)
			detail["next_probe_at"] = int64(0)
			if last := h.Last[slot.id]; last > 0 && wire.Obj(detail["summary"])["last_probe_at"] != int64(0) {
				detail["next_probe_at"] = last + int64(cfg.Cooldown)*1000
			}
			out[slot.name] = detail
		}
		return changed, nil
	})
	if err != nil {
		s.scans = nil
	}
	return out, err
}

func (s *Service) attachDegradation(items []M) {
	slots, e := s.diagnosticSlots(items, "")
	var details map[string]M
	if e == nil {
		details, e = s.collect(slots)
	}
	for _, item := range items {
		d := details[wire.Str(item["canonical"])]
		if e != nil || d == nil {
			summary := wire.Obj(diagnose(nil, defaultDegradation(), item["leaseStatus"] == "active" || item["leaseStatus"] == "unknown")["summary"])
			summary["reason_summary"] = "诊断数据暂不可用"
			item["degradation"] = summary
			continue
		}
		item["degradation"] = d["summary"]
	}
}

func (s *Service) Degradation(slot string) (M, error) {
	slots, e := s.diagnosticSlots(nil, slot)
	if e != nil {
		return nil, e
	}
	details, e := s.collect(slots)
	if e != nil {
		return nil, e
	}
	if slot != "" {
		return details[slots[0].name], nil
	}
	counts := map[string]int{"normal": 0, "suspect": 0, "high_risk": 0, "insufficient": 0}
	ranking, events := []M{}, []M{}
	batchSlots := make([]M, 0, len(slots))
	budgetRemaining := 0
	for _, slot := range slots {
		detail := details[slot.name]
		summary := wire.Obj(detail["summary"])
		if budgetRemaining == 0 {
			budgetRemaining = int(wire.Num(detail["budget_remaining"]))
		}
		status := wire.Str(summary["status"])
		counts[status]++
		batchSlots = append(batchSlots, M{
			"slot":                 slot.name,
			"status":               status,
			"last_probe_at":        summary["last_probe_at"],
			"next_probe_at":        detail["next_probe_at"],
			"active_lease_warning": summary["active_lease_warning"],
		})
		if status == "suspect" || status == "high_risk" {
			summary["slot"] = slot.name
			ranking = append(ranking, summary)
		}
		for _, r := range detail["recent"].([]degradationRecord) {
			events = append(events, M{"slot": slot.name, "record": r})
		}
	}
	slices.SortStableFunc(ranking, func(a, b M) int { return cmp.Compare(wire.Num(b["score"]), wire.Num(a["score"])) })
	slices.SortStableFunc(events, func(a, b M) int {
		return cmp.Compare(b["record"].(degradationRecord).At, a["record"].(degradationRecord).At)
	})
	return M{"counts": counts, "ranking": ranking, "recent": events[:min(20, len(events))],
		"budget_remaining": budgetRemaining, "slots": batchSlots}, nil
}

func median(v []int64) float64 {
	if len(v) == 0 {
		return 0
	}
	v = slices.Clone(v)
	slices.Sort(v)
	return float64(v[(len(v)-1)/2]+v[len(v)/2]) / 2
}

func comparable(r degradationRecord) string {
	return strings.Join([]string{r.Scope, r.Model, r.Effort, r.Provider, r.Version, r.Task, r.Mode}, "|")
}

func networkSpike(r degradationRecord) bool { return r.HTTP == 429 || r.HTTP >= 500 || r.Retries >= 2 }

// Rows are newest first, already scoped to a physical slot and account.
// Compare a turn only with older usable samples in the same model cohort.
func diagnose(rows []degradationRecord, cfg degradationSettings, busy bool) M {
	reasons := []string{}
	recent := []degradationRecord{}
	baselines := []M{}
	groups := map[string][]degradationRecord{}
	order := []string{}
	var lastProbe, lastPassive int64
	var pelican degradationRecord
	mismatches, observed, passes, scored, failures, network := 0, 0, 0, 0, 0, 0
	modelChanges, effortChanges, fallbacks := 0, 0, 0
	verified := map[string]int{}
	confirmed := false
	passiveN, probeN := 0, 0
	for _, r := range rows {
		key := comparable(r)
		if groups[key] == nil {
			order = append(order, key)
		}
		groups[key] = append(groups[key], r)
		if r.Source == "canary" {
			lastProbe = max(lastProbe, r.At)
			if r.Task == "pelican" && pelican.Task == "" {
				pelican = r
			}
			if probeN >= max(12, cfg.High, cfg.Minimum) {
				continue
			}
			probeN++
			if probeN == 1 && r.Task == "ciallo" && r.Pass != nil && !*r.Pass {
				reasons = append(reasons, "Ciallo 快筛未命中颜文字，仅作辅助参考，建议用鹈鹕测试复核")
			}
			if r.Pass != nil {
				if *r.Pass {
					passes++
				} else if scored == failures {
					failures++
				}
				scored++
			}
		} else {
			lastPassive = max(lastPassive, r.At)
			if passiveN >= max(12, cfg.High, cfg.Minimum) {
				continue
			}
			passiveN++
			if network == passiveN-1 && networkSpike(r) {
				network++
			}
		}
		recent = append(recent, r)
		if r.Observed != "" && r.Model != "" && (r.Completed == nil || *r.Completed) && (r.Outcome == "" || r.Outcome == "ok") {
			k := comparable(r)
			verified[k]++
			observed = max(observed, verified[k])
		}
		if r.Mismatch() {
			mismatches++
			lower := metrics.Rank(r.ObservedEffort) > 0 && metrics.Rank(r.ObservedEffort) < metrics.Rank(r.Effort)
			authoritative := r.Evidence == "response" || r.Evidence == "response_metadata" || r.Evidence == "server"
			modelChange := r.ModelMismatch || r.Model != "" && r.Observed != "" && r.Model != r.Observed
			if modelChange {
				modelChanges++
			}
			if lower || r.EffortMismatch {
				effortChanges++
			}
			if r.Fallback {
				fallbacks++
			}
			confirmed = confirmed || authoritative && lower || (r.Evidence == "server" || r.Evidence == "response_metadata") && modelChange || r.Fallback && (r.ModelMismatch || r.EffortMismatch)
		}
	}
	for _, signal := range []struct {
		name string
		n    int
	}{{"请求与观测模型不符", modelChanges}, {"推理强度不符", effortChanges}, {"检测到回退", fallbacks}} {
		if signal.n > 0 {
			reasons = append(reasons, signal.name+" "+strconv.Itoa(signal.n)+" 次")
		}
	}
	drops := 0
	for _, key := range order[:min(len(order), 12)] {
		group := groups[key]
		var samples []int64
		for _, r := range group {
			if r.Reasoning != nil && (r.Completed == nil || *r.Completed) && (r.Outcome == "" || r.Outcome == "ok") && !r.Mismatch() {
				samples = append(samples, *r.Reasoning)
			}
		}
		if len(samples) == 0 {
			continue
		}
		base := median(samples[1:])
		latest := samples[0]
		ratio := 0.0
		if base > 0 {
			ratio = float64(latest) / base
		}
		r := group[0]
		baselines = append(baselines, M{"model": r.Model, "effort": r.Effort, "provider": r.Provider, "version": r.Version, "task": r.Task, "mode": r.Mode, "sample_count": len(samples) - 1, "median": base, "latest": latest, "ratio": ratio})
		if r.Model != "" && len(samples) > cfg.Minimum && base > 0 && ratio <= cfg.Ratio {
			n := 0
			for _, v := range samples[:len(samples)-cfg.Minimum] {
				if float64(v) > base*cfg.Ratio {
					break
				}
				n++
			}
			drops = max(drops, n)
		}
	}
	signals, streak := 0, max(drops, failures, network)
	if drops > 0 {
		signals++
		reasons = append(reasons, "推理用量显著低于同模型、强度和提供方的历史中位数")
	}
	if failures >= cfg.Suspect {
		signals++
		reasons = append(reasons, "Canary 连续未通过 "+strconv.Itoa(failures)+" 项")
	}
	if network >= cfg.Suspect {
		signals++
		reasons = append(reasons, "连续出现 429、服务端错误或重试激增")
	}
	review := ""
	if pelican.SVGMetrics != nil && pelican.Valid {
		review = pelican.Review
		if review == "pending" {
			reasons = append(reasons, "鹈鹕图待人工判定，自动检测仅检查 SVG 结构")
		} else if label := verdictLabels[review]; label != "" {
			reasons = append(reasons, "鹈鹕图人工判定为"+label)
		}
	}
	status, score := "insufficient", 0
	switch {
	case review == "high_risk" || mismatches >= 2 || confirmed || signals >= 2 && streak >= cfg.High:
		status, score = "high_risk", min(100, 85+5*mismatches+signals)
	case review == "suspect" || mismatches > 0 || signals > 0:
		status, score = "suspect", 45+10*mismatches+5*signals
	case review == "normal":
		status = "normal"
	case observed >= cfg.Minimum || scored >= cfg.Minimum && passes == scored:
		status = "normal"
		reasons = append(reasons, "近期有足够的可验证样本，未发现异常")
	default:
		reasons = append(reasons, "可验证的模型或 Canary 样本不足")
	}
	var rate any
	if scored > 0 {
		rate = float64(passes) / float64(scored)
	}
	summary := M{"status": status, "score": score, "confidence": min(1.0, float64(max(observed, scored, mismatches, streak))/float64(cfg.Minimum)),
		"reason_summary": strings.Join(reasons, "；"), "last_probe_at": lastProbe, "last_passive_at": lastPassive, "mismatch_count": mismatches,
		"sample_count": len(rows), "canary_pass_rate": rate, "active_lease_warning": busy}
	detail := M{"summary": summary, "reasons": reasons, "baseline": baselines, "recent": recent}
	if pelican.Task != "" {
		detail["pelican"] = pelican
	}
	return detail
}

func (s *Service) tagSessionAnomalies(items []M) {
	if len(items) == 0 {
		return
	}
	cuts, _, err := s.records.Snapshot()
	if err != nil {
		return
	}
	scopes := map[string]string{}
	for _, row := range items {
		slot := wire.Str(row["slot"])
		if _, ok := scopes[slot]; !ok {
			id := paths.Key(s.P.Slot(slot))
			scopes[slot] = scopeKey(id, wire.Str(row["accountRef"]), int64(math.Ceil(cuts[slot]*1000)))
		}
	}
	_ = s.diagnostics(func(h *degradationHistory, _ degradationSettings) (bool, error) {
		bad := map[string]bool{}
		for _, r := range h.Records {
			if r.Session != "" && r.Mismatch() {
				bad[r.Scope+r.Session] = true
			}
		}
		for _, row := range items {
			if bad[scopes[wire.Str(row["slot"])]+wire.Str(row["id"])] {
				row["degradation"] = "suspect"
			}
		}
		return false, nil
	})
}
