package dispatch

import (
	"cmp"
	"math"
	"slices"

	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

type rank struct {
	name, group          string
	tier                 int
	reset, score, second float64
}

func remaining(v any) float64 { return 100 - wire.Num(wire.Obj(v)["usedPercent"]) }

const (
	pinned = iota
	ready
	duplicate
	cached
	unknown
	blocked
	loggedOut
	disabled
)

type availability struct {
	tier      int
	state     string
	reasons   []string
	exhausted bool
}

func assess(s M, now float64) availability {
	l := wire.Obj(s["rateLimits"])
	five, week := remaining(l["fiveHour"]), remaining(l["weekly"])
	a := availability{tier: ready, state: "ready", reasons: []string{}, exhausted: five <= 0 || week <= 0}
	block := func(reason string, tier int) {
		if len(a.reasons) == 0 {
			a.state, a.tier = reason, tier
		}
		a.reasons = append(a.reasons, reason)
	}
	if s["disabled"] == true {
		block("disabled", disabled)
	}
	if s["loggedIn"] == false {
		block("logged_out", loggedOut)
	}
	if wire.Num(wire.Obj(s["cooldown"])["until"]) > now {
		block("cooling", blocked)
	}
	if a.exhausted {
		block("exhausted", blocked)
	}
	if s["ordinaryUsageAllowed"] == false || l["spendControlReached"] == true {
		block("limited", blocked)
	}
	if a.tier == ready {
		source := wire.Str(s["quotaSource"])
		if source == "" {
			source = wire.Str(s["source"])
		}
		switch {
		case s["loggedIn"] != true || math.IsNaN(five) && math.IsNaN(week):
			block("unknown", unknown)
		case s["stale"] == true || source != "" && source != "rpc" && source != "live" || s["probeError"] != nil:
			block("unknown", cached)
		}
	}
	return a
}

// Availability uses the same evidence as quota sorting. A persisted pin
// remains visible even when we cannot currently verify readiness.
func Availability(data M) {
	pref := wire.Str(data["preferred"])
	data["effectivePreferred"], data["preferredUnavailableReason"] = nil, nil
	if pref != "" {
		data["preferredUnavailableReason"] = "missing"
	}
	now := wire.Now()
	tiers := map[string]int{}
	for _, s := range data["slots"].([]M) {
		a := assess(s, now)
		tiers[wire.Str(s["slot"])] = a.tier
		s["availability"], s["blockingReasons"] = a.state, a.reasons
		s["eligible"], s["quotaExhausted"] = a.tier == ready, a.exhausted
		aliases, _ := s["aliases"].([]string)
		if s["slot"] == pref || slices.Contains(aliases, pref) {
			if a.tier == ready {
				data["effectivePreferred"], data["preferredUnavailableReason"] = s["slot"], nil
			} else {
				data["preferredUnavailableReason"] = a.state
			}
		}
	}
	// Keep configured order within each tier. The raw priority list and card
	// order are still available for manual editing.
	if order, ok := data["order"].([]string); ok {
		slices.SortStableFunc(order, func(a, b string) int { return cmp.Compare(tiers[a], tiers[b]) })
	}
}

func rankSlot(s M, mode, preferred string, now float64) rank {
	l := wire.Obj(s["rateLimits"])
	five, week := remaining(l["fiveHour"]), remaining(l["weekly"])
	r := rank{name: wire.Str(s["slot"]), group: wire.Str(s["accountGroupKey"]), reset: math.Inf(1), score: five, second: week}
	if mode == "weekly" {
		r.score, r.second = week, five
	}
	if mode == "combined" || mode == "weeklyReset" {
		switch {
		case math.IsNaN(five):
			r.score = week
		case !math.IsNaN(week):
			r.score = .65*five + .35*week
		}
	}
	r.tier = assess(s, now).tier
	if r.tier == ready && r.name == preferred {
		r.tier = pinned
	}
	reset := wire.Num(wire.Obj(l["weekly"])["resetsAt"])
	if mode == "weeklyReset" && week > 0 && reset > now && (l["fiveHour"] == nil || five >= 20) {
		r.reset, r.score, r.second = reset, week, five
	}
	return r
}

func QuotaOrder(slots []M, mode, preferred string, demote bool) []string {
	now := wire.Now()
	ranked := make([]rank, len(slots))
	for i, s := range slots {
		ranked[i] = rankSlot(s, mode, preferred, now)
	}
	tiers := func(a, b rank) int { return cmp.Compare(a.tier, b.tier) }
	slices.SortStableFunc(ranked, func(a, b rank) int {
		if a.tier != b.tier || a.tier != ready && a.tier != cached {
			return tiers(a, b)
		}
		return cmp.Or(cmp.Compare(a.reset, b.reset), cmp.Compare(b.score, a.score), cmp.Compare(b.second, a.second))
	})
	if demote {
		seen := map[string]bool{}
		for i, r := range ranked {
			if r.tier <= ready && r.group != "" {
				if seen[r.group] {
					ranked[i].tier = duplicate
				}
				seen[r.group] = true
			}
		}
		slices.SortStableFunc(ranked, tiers)
	}
	order := make([]string, len(slots))
	for i, r := range ranked {
		order[i] = r.name
	}
	return order
}
