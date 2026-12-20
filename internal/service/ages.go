package service

import (
	"encoding/json"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/lock"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

type ageRecord struct {
	FirstSeenAt         int64  `json:"firstSeenAt"`
	LoggedInAt          int64  `json:"loggedInAt,omitempty"`
	EarliestUsageDate   string `json:"earliestUsageDate,omitempty"`
	EarliestSessionDate string `json:"earliestSessionDate,omitempty"`
	ManualStartDate     string `json:"manualStartDate,omitempty"`
	UpdatedAt           int64  `json:"updatedAt"`
}

func validDate(date, today string) bool {
	_, e := time.Parse(time.DateOnly, date)
	return e == nil && date >= "2020-01-01" && date <= today
}

func earlier(date, current string) bool {
	return date != "" && (current == "" || date < current)
}

func (r ageRecord) view(now time.Time) M {
	today := now.Format(time.DateOnly)
	start, source := "", ""
	consider := func(date, origin string) {
		if earlier(date, start) && validDate(date, today) {
			start, source = date, origin
		}
	}
	local := func(at int64) string { return time.Unix(at, 0).In(now.Location()).Format(time.DateOnly) }
	consider(r.EarliestUsageDate, "usage")
	consider(r.EarliestSessionDate, "session")
	consider(local(r.LoggedInAt), "login")
	consider(local(r.FirstSeenAt), "firstSeen")
	if validDate(r.ManualStartDate, today) {
		start, source = r.ManualStartDate, "manual"
	}
	if start == "" {
		return nil
	}
	// Subtract the local calendar labels at UTC midnight to avoid DST offsets.
	a, _ := time.Parse(time.DateOnly, start)
	b, _ := time.Parse(time.DateOnly, today)
	return M{
		"startDate": start, "days": max(0, int(b.Sub(a)/(24*time.Hour))),
		"source": source, "estimated": source != "manual" && source != "login",
		"manualStartDate": r.ManualStartDate, "firstSeenAt": r.FirstSeenAt, "canEdit": true,
	}
}

func usageDate(usage M, today string) string {
	first := ""
	check := func(bucket M) {
		date := wire.Str(bucket["startDate"])
		if wire.Num(bucket["tokens"]) > 0 && earlier(date, first) && validDate(date, today) {
			first = date
		}
	}
	switch buckets := usage["dailyUsageBuckets"].(type) {
	case []any:
		for _, b := range buckets {
			check(wire.Obj(b))
		}
	case []M:
		for _, b := range buckets {
			check(b)
		}
	}
	return first
}

// DirNames sorts names, so the first nonempty calendar leaf is sufficient.
// Only inspect directory entries, never open any session files.
func sessionDate(home string, switched float64, now time.Time) string {
	today, after := now.Format(time.DateOnly), ""
	if math.IsInf(switched, 1) || paths.Link(home) {
		return ""
	}
	if switched > 0 {
		after = time.Unix(int64(switched), 0).In(now.Location()).Format(time.DateOnly)
	}
	if after >= today {
		return ""
	}
	var visit func(string, string) string
	visit = func(dir, prefix string) string {
		width := 2
		if prefix == "" {
			width = 4
		}
		names, _ := paths.DirNames(dir, -1)
		for _, name := range names {
			if len(name) != width || strings.Trim(name, "0123456789") != "" {
				continue
			}
			date, path := prefix+name, filepath.Join(dir, name)
			if len(date) < len(time.DateOnly) {
				if first := visit(path, date+"-"); first != "" {
					return first
				}
			} else if date > after && validDate(date, today) {
				if files, _ := paths.DirNames(path, 1); len(files) > 0 {
					return date
				}
			}
		}
		return ""
	}
	return visit(filepath.Join(home, "sessions"), "")
}

type ageObservation struct {
	key              string
	firstSeen, login int64
	usage, session   string
	manual           *string
}

func (h *ProbeHistory) observeAge(raw, data M, home string) ageObservation {
	o := ageObservation{key: accountDigest(data)}
	// A failed probe can reuse a good identity for display, never for dating.
	source := data["quotaSource"]
	if o.key == "" || raw["loggedIn"] != true || raw["stale"] == true || data["stale"] == true ||
		raw["probeError"] != nil || raw["warning"] != nil ||
		(source != "rpc" && source != "live" && data["lastGoodAt"] == nil) {
		return o
	}
	now := time.Now()
	o.firstSeen = now.Unix()
	o.usage = usageDate(wire.Obj(raw["usage"]), now.Format(time.DateOnly))
	if home != "" {
		if h.sessionKey != o.key {
			h.sessionKey = o.key
			h.sessionDate = sessionDate(home, h.minimum(), now)
		}
		o.session = h.sessionDate
	}
	return o
}

// Lock the whole read/merge/replace transaction, including across manager
// processes sharing the same config root. Never rewrite a malformed store.
func (s *Service) updateAges(observations ...ageObservation) (map[string]ageRecord, error) {
	if len(observations) == 0 {
		return nil, nil
	}
	dir := s.P.ManagerConfig()
	if e := paths.Private(dir); e != nil {
		return nil, e
	}
	l, e := lock.Acquire(filepath.Join(dir, "account_ages.flock"), true)
	if e != nil {
		return nil, e
	}
	defer l.Close()
	path := filepath.Join(dir, "account_ages.json")
	records := map[string]ageRecord{}
	if paths.Exists(path) {
		raw, e := paths.Read(path)
		if e != nil {
			return nil, e
		}
		if wire.Decode(strings.NewReader(raw), &records) != nil || records == nil {
			return nil, wire.Conflict("账号存活日期文件格式无效")
		}
		for key, r := range records {
			if !accountDigestRE.MatchString(key) {
				return nil, wire.Conflict("账号存活日期文件标识无效")
			}
			for _, date := range []string{r.ManualStartDate, r.EarliestUsageDate, r.EarliestSessionDate} {
				if date != "" && !validDate(date, "9999-12-31") {
					return nil, wire.Conflict("账号存活日期文件包含无效日期")
				}
			}
		}
	}
	dirty := false
	for _, o := range observations {
		if o.key == "" {
			continue
		}
		r := records[o.key]
		if o.firstSeen > 0 && (r.FirstSeenAt == 0 || o.firstSeen < r.FirstSeenAt) {
			r.FirstSeenAt = o.firstSeen
		}
		if o.login > 0 && (r.LoggedInAt == 0 || o.login < r.LoggedInAt) {
			r.LoggedInAt = o.login
		}
		if earlier(o.usage, r.EarliestUsageDate) {
			r.EarliestUsageDate = o.usage
		}
		if earlier(o.session, r.EarliestSessionDate) {
			r.EarliestSessionDate = o.session
		}
		if o.manual != nil {
			r.ManualStartDate = *o.manual
		}
		if r != records[o.key] {
			r.UpdatedAt = time.Now().Unix()
			records[o.key] = r
			dirty = true
		}
	}
	if dirty {
		data, e := json.Marshal(records)
		if e != nil {
			return nil, e
		}
		if e = paths.Write(path, string(data)+"\n"); e != nil {
			return nil, e
		}
	}
	return records, nil
}

func (s *Service) recordLogin(account M, at int64) error {
	key := accountDigest(account)
	if key == "" {
		return wire.Conflict("无法确认登录账号")
	}
	_, e := s.updateAges(ageObservation{key: key, login: at})
	return e
}
