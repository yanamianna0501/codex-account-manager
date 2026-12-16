package dispatch

import (
	"cmp"
	"math"
	"slices"

	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

type rank struct {
	name, group                string
	tier, reset, score, second float64
}

func remaining(v any) float64 { return 100 - wire.Num(wire.Obj(v)["usedPercent"]) }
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
	switch {
	case r.name == preferred:
		r.tier = -1
	case s["disabled"] == true:
		r.tier = 4
	case s["loggedIn"] == false:
		r.tier = 3
	case five <= 0 || week <= 0 || wire.Num(wire.Obj(s["cooldown"])["until"]) > now || s["ordinaryUsageAllowed"] == false || l["spendControlReached"] == true:
		r.tier = 2
	case math.IsNaN(r.score):
		r.tier = 1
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
		if a.tier != 0 || b.tier != 0 {
			return tiers(a, b)
		}
		return cmp.Or(cmp.Compare(a.reset, b.reset), cmp.Compare(b.score, a.score), cmp.Compare(b.second, a.second))
	})
	if demote {
		seen := map[string]bool{}
		for i, r := range ranked {
			if r.tier <= 0 && r.group != "" {
				if seen[r.group] {
					ranked[i].tier = 1.5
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
