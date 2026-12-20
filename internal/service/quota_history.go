package service

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/lock"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

const historyWarning = "无法读取或保存额度历史，已保留原文件。请检查 quota_history.json 和缓存目录权限。"
const historyLifetime = 30 * 86400

type quotaSample struct {
	At        int64    `json:"at"`
	FiveUsed  *float64 `json:"fiveUsed,omitempty"`
	FiveReset *int64   `json:"fiveReset,omitempty"`
	WeekUsed  *float64 `json:"weekUsed,omitempty"`
	WeekReset *int64   `json:"weekReset,omitempty"`
	Source    string   `json:"source,omitempty"`
}

func quotaWindow(v any) (*float64, *int64) {
	w := wire.Obj(v)
	n := wire.Num(w["usedPercent"])
	if !(n >= 0 && n <= 100) {
		return nil, nil
	}
	r := wire.Num(w["resetsAt"])
	if r > 0 && r <= 1<<53-1 && math.Trunc(r) == r {
		reset := int64(r)
		return &n, &reset
	}
	return &n, nil
}

func liveQuota(data M) bool {
	return data["loggedIn"] == true && data["stale"] != true && (data["probeError"] == nil || data["probeError"] == "")
}

func sampleQuota(data M, at int64) quotaSample {
	q := quotaSample{At: at}
	limits := wire.Obj(data["rateLimits"])
	q.FiveUsed, q.FiveReset = quotaWindow(limits["fiveHour"])
	q.WeekUsed, q.WeekReset = quotaWindow(limits["weekly"])
	switch source := wire.Str(data["quotaSource"]); source {
	case "rpc", "live":
		q.Source = source
	}
	return q
}

func resetTime(r *int64) int64 {
	if r == nil {
		return 0
	}
	return *r
}

func sameCycle(a, b *int64) bool {
	delta := resetTime(a) - resetTime(b)
	return delta >= -600 && delta <= 600 && (resetTime(a) == 0) == (resetTime(b) == 0)
}

func similarUsage(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return math.Abs(*a-*b) < 2
}

type quotaHistory map[string][]quotaSample

func (h quotaHistory) record(key string, q quotaSample) bool {
	list := h[key]
	if len(list) > 0 {
		last := list[len(list)-1]
		if q.At < last.At || q.At-last.At < 300 && similarUsage(q.FiveUsed, last.FiveUsed) && similarUsage(q.WeekUsed, last.WeekUsed) &&
			sameCycle(q.FiveReset, last.FiveReset) && sameCycle(q.WeekReset, last.WeekReset) {
			return false
		}
	}
	h[key] = append(list, q)
	for digest, points := range h {
		for len(points) > 0 && points[0].At < q.At-historyLifetime {
			points = points[1:]
		}
		if len(points) == 0 {
			delete(h, digest)
		} else {
			h[digest] = points[max(0, len(points)-1500):]
		}
	}
	return true
}

func validUsage(n *float64) bool { return n == nil || *n >= 0 && *n <= 100 }

func (h quotaHistory) valid() bool {
	for digest, list := range h {
		if !accountDigestRE.MatchString(digest) || list == nil {
			return false
		}
		var prev int64
		for _, q := range list {
			if q.At <= 0 || q.At < prev || q.FiveUsed == nil && q.WeekUsed == nil || !validUsage(q.FiveUsed) || !validUsage(q.WeekUsed) ||
				resetTime(q.FiveReset) < 0 || resetTime(q.WeekReset) < 0 {
				return false
			}
			prev = q.At
		}
	}
	return h != nil
}

// A read and an optional append share one cross-process transaction.
func (s *Service) history(key string, sample quotaSample) (quotaHistory, error) {
	dir := s.P.Manager
	if err := paths.Private(dir); err != nil {
		return nil, err
	}
	l, err := lock.Acquire(filepath.Join(dir, "quota_history.flock"), true)
	if err != nil {
		return nil, err
	}
	defer l.Close()
	path := filepath.Join(dir, "quota_history.json")
	h := quotaHistory{}
	raw, err := paths.ReadRequired(path)
	if err == nil {
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.DisallowUnknownFields()
		if dec.Decode(&h) != nil || dec.Decode(new(any)) != io.EOF || !h.valid() {
			return nil, wire.Conflict(historyWarning)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if accountDigestRE.MatchString(key) && (sample.FiveUsed != nil || sample.WeekUsed != nil) && h.record(key, sample) {
		b, err := json.Marshal(h)
		if err != nil {
			return nil, err
		}
		if err = paths.Write(path, string(b)+"\n"); err != nil {
			return nil, err
		}
	}
	return h, nil
}

func (s *Service) readQuotaHistory() (quotaHistory, error) {
	return s.history("", quotaSample{})
}

func (s *Service) QuotaHistory(slot, rangeKey string) (M, error) {
	if rangeKey == "" {
		rangeKey = "7d"
	}
	span := map[string]int64{"24h": 86400, "7d": 7 * 86400, "30d": historyLifetime}[rangeKey]
	if span == 0 {
		return nil, wire.Bad("额度历史范围应为 24h、7d 或 30d")
	}
	j, err := s.accountJob(slot, "")
	if err != nil {
		return nil, err
	}
	samples := []quotaSample{}
	out := M{"slot": slot, "accountName": "", "range": rangeKey, "samples": samples}
	key := j.age.key
	if !accountDigestRE.MatchString(key) || j.data["loggedIn"] != true {
		return out, nil
	}
	names, _ := s.updateAccountNames(nil, false)
	if name := names[key]; !strings.Contains(name, "@") && !accountDigestRE.MatchString(name) && !strings.Contains(name, key) {
		out["accountName"] = name
	}
	h, err := s.readQuotaHistory()
	if err != nil || j.historyFailed {
		out["quotaHistoryWarning"] = historyWarning
	}
	now := time.Now().Unix()
	for _, q := range h[key] {
		if q.At < now-span || q.At > now {
			continue
		}
		if q.Source != "rpc" && q.Source != "live" {
			q.Source = ""
		}
		samples = append(samples, q)
	}
	out["samples"] = samples
	return out, nil
}
