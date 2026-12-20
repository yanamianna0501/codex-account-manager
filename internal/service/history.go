package service

import (
	"maps"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/rpc"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

type M = wire.Object

func accountKey(s M) string {
	if s["loggedIn"] == false {
		return ""
	}
	a := wire.Obj(s["account"])
	for _, id := range []any{s["accountId"], wire.Obj(s["workspaceRouting"])["chatgptAccountId"], a["accountId"]} {
		if key := strings.TrimSpace(wire.Str(id)); key != "" {
			return key
		}
	}
	if email := strings.TrimSpace(wire.Str(a["email"])); s["loggedIn"] == true && email != "" {
		return "email:" + strings.ToLower(email) + "|" + wire.Str(a["workspaceName"])
	}
	return ""
}

// Account metadata follows the login, independent of the physical slot.
var accountDigestRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

func accountDigest(data M) string {
	if key := accountKey(data); key != "" {
		return wire.Hash(key)
	}
	return ""
}

func changed(old, next M) bool {
	if a, b := wire.Str(old["userId"]), wire.Str(next["userId"]); a != "" && b != "" && a != b {
		return true
	}
	a, b := accountKey(old), accountKey(next)
	if a != "" && b != "" && !strings.HasPrefix(a, "email:") && !strings.HasPrefix(b, "email:") {
		return a != b
	}
	for _, k := range []string{"email", "workspaceName", "id"} {
		a := strings.TrimSpace(wire.Str(wire.Obj(old["account"])[k]))
		b := strings.TrimSpace(wire.Str(wire.Obj(next["account"])[k]))
		if a != "" && b != "" && !strings.EqualFold(a, b) {
			return true
		}
	}
	return false
}

func duplicates(slots []M) []M {
	groups := map[string][]M{}
	keys := []string{}
	for _, slot := range slots {
		key := accountKey(slot)
		if key == "" {
			continue
		}
		if groups[key] == nil {
			keys = append(keys, key)
		}
		groups[key] = append(groups[key], slot)
	}
	result := []M{}
	for _, key := range keys {
		list := groups[key]
		if len(list) < 2 {
			continue
		}
		id := wire.Hash(key)[:16]
		peers := func(except any, enabled bool) []string {
			names := []string{}
			for _, s := range list {
				if s["slot"] != except && (!enabled || s["disabled"] != true) {
					names = append(names, wire.Str(s["slot"]))
				}
			}
			return names
		}
		for _, s := range list {
			s["accountGroupKey"] = id
			s["duplicatePeers"] = peers(s["slot"], false)
			s["duplicateEnabledPeers"] = peers(s["slot"], true)
		}
		enabled := peers(nil, true)
		result = append(result, M{"groupId": id, "slots": peers(nil, false), "enabledSlots": enabled, "activeConflict": len(enabled) >= 2})
	}
	return result
}

// ProbeHistory has a single writer. Closing the job's done channel publishes it.
type ProbeHistory struct {
	switched, identitySince float64
	sessionKey, sessionDate string
	identity                string
	good                    M
	failures                int
	retry                   time.Time
}

func (h *ProbeHistory) minimum() float64 { return max(h.switched, h.identitySince) }
func validSnapshot(data M, minimum float64) bool {
	return rpc.Epoch(data["snapshotTimestamp"]) >= max(minimum, wire.Now()-rpc.MaxAge)
}

func (h *ProbeHistory) Observe(input M) M {
	data := maps.Clone(input)
	source := data["source"]
	if source == nil {
		source = data["quotaSource"]
	}
	problem := data["probeError"]
	if problem == nil {
		problem = data["warning"]
	}
	out := data["loggedIn"] == false
	attempt := input["refreshedAt"]
	if attempt == nil {
		attempt = time.Now().Unix()
	}
	digest := accountDigest(input)
	if out || h.good != nil && changed(h.good, data) || digest != "" && h.identity != "" && digest != h.identity {
		h.sessionKey, h.sessionDate = "", ""
		h.good = nil
		h.identitySince = wire.Now()
		h.failures = 0
	}
	if digest != "" || out {
		h.identity = digest
	}
	if source == "rollout_cache" && !validSnapshot(data, h.minimum()) {
		for _, k := range []string{"rateLimits", "rateLimitsByLimitId", "snapshotTimestamp"} {
			delete(data, k)
		}
		source = nil
		data["source"] = nil
		problem = "离线快照已过期或早于账号切换，已跳过"
	}
	valid := false
	for _, k := range []string{"fiveHour", "weekly"} {
		if !math.IsNaN(wire.Num(wire.Obj(wire.Obj(data["rateLimits"])[k])["usedPercent"])) {
			valid = true
		}
	}
	live := valid && !out && input["stale"] != true && (source == "rpc" || source == "live" || source == nil && problem == nil)
	h.retry = time.Time{}
	switch {
	case live:
		h.good = maps.Clone(data)
		h.good["lastGoodAt"] = attempt
		h.failures = 0
	case !out && (problem != nil || h.good != nil || source != nil || data["loggedIn"] == true):
		if problem == nil {
			problem = "实时额度不可用"
		}
		h.failures = min(h.failures+1, 6)
		delay := min(300, 10<<(h.failures-1))
		h.retry = time.Now().Add(time.Duration(delay) * time.Second)
		if h.good != nil {
			data = maps.Clone(h.good)
			if input["snapshotNote"] != nil {
				data["snapshotNote"] = input["snapshotNote"]
			}
			source = data["source"]
			if source == nil {
				source = data["quotaSource"]
			}
			if source == nil {
				source = "rpc"
			}
			data["refreshedAt"] = attempt
		}
		data["warning"] = problem
	default:
		h.failures = 0
	}
	data["stale"] = !live && (h.good != nil || source == "rollout_cache")
	data["probeError"] = problem
	data["quotaSource"] = source
	data["lastGoodAt"] = h.good["lastGoodAt"]
	data["lastAttemptAt"] = attempt
	return data
}
