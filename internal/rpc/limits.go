package rpc

import (
	"encoding/json"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

const MaxAge = 86400

func pool(data M) M {
	p := M{}
	maps.Copy(p, data)
	windows, other := []M{}, []M{}
	p["fiveHour"] = nil
	p["weekly"] = nil
	for _, key := range []string{"primary", "secondary"} {
		w := wire.Obj(p[key])
		if w == nil {
			continue
		}
		windows = append(windows, w)
		switch wire.Num(w["windowDurationMins"]) {
		case 300:
			if p["fiveHour"] == nil {
				p["fiveHour"] = w
			}
		case 10080:
			if p["weekly"] == nil {
				p["weekly"] = w
			}
		default:
			other = append(other, w)
		}
	}
	p["windows"] = windows
	p["otherWindows"] = other
	return p
}

func Normalize(data M, source string, stamp any) M {
	byID := M{}
	for id, v := range wire.Obj(data["rateLimitsByLimitId"]) {
		if m := wire.Obj(v); m != nil {
			byID[id] = pool(m)
		}
	}
	main := pool(wire.Obj(data["rateLimits"]))
	id := wire.Str(main["limitId"])
	if id == "" {
		id = "codex"
	}
	matching := wire.Obj(byID[id])
	if len(main["windows"].([]M)) == 0 && matching == nil && wire.Str(main["limitId"]) == "" && len(byID) > 0 {
		for _, name := range wire.Keys(data["rateLimitsByLimitId"], slices.Sorted(maps.Keys(byID))) {
			if m := wire.Obj(byID[name]); m != nil {
				matching = m
				break
			}
		}
	}
	for k, v := range matching {
		if old, ok := main[k]; !ok || old == nil && (k == "fiveHour" || k == "weekly") {
			main[k] = v
		}
		if k == "windows" || k == "otherWindows" {
			list := main[k].([]M)
			for _, w := range v.([]M) {
				if !slices.ContainsFunc(list, func(x M) bool { return reflect.DeepEqual(x, w) }) {
					list = append(list, w)
				}
			}
			main[k] = list
		}
	}
	result := M{}
	maps.Copy(result, data)
	result["rateLimits"] = main
	result["rateLimitsByLimitId"] = byID
	result["source"] = source
	result["snapshotTimestamp"] = stamp
	return result
}

func Epoch(v any) float64 {
	if s, ok := v.(string); ok {
		s = strings.Replace(s, " ", "T", 1)
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02T15:04:05Z0700", "2006-01-02"} {
			if t, e := time.Parse(layout, s); e == nil {
				return float64(t.Unix()) + float64(t.Nanosecond())/1e9
			}
		}
	}
	return wire.Num(v)
}

var underscore = regexp.MustCompile(`_[a-z]`)

func camel(v any) any {
	switch x := v.(type) {
	case []any:
		for i, u := range x {
			x[i] = camel(u)
		}
	case M:
		result := M{}
		for k, u := range x {
			if k == "window_minutes" {
				k = "windowDurationMins"
			} else {
				k = underscore.ReplaceAllStringFunc(k, func(s string) string { return strings.ToUpper(s[1:]) })
			}
			result[k] = camel(u)
		}
		return result
	}
	return v
}

func Rollout(home string, cutoff, oldest float64) (M, []string) {
	root := filepath.Join(home, "sessions")
	if paths.Link(root) {
		return nil, nil
	}
	folders := []string{root}
	for range 3 {
		var next []string
		for _, dir := range folders {
			entries, _ := os.ReadDir(dir)
			for _, f := range entries {
				path := filepath.Join(dir, f.Name())
				if f.IsDir() && !paths.Link(path) {
					next = append(next, path)
				}
			}
		}
		folders = next
	}
	type candidate struct {
		path  string
		mtime time.Time
	}
	var files []candidate
	for _, dir := range folders {
		entries, _ := os.ReadDir(dir)
		for _, f := range entries {
			if ok, _ := filepath.Match("rollout-*.jsonl", f.Name()); !ok {
				continue
			}
			path := filepath.Join(dir, f.Name())
			if ok, _ := paths.Regular(path); ok {
				if info, e := f.Info(); e == nil {
					files = append(files, candidate{path, info.ModTime()})
				}
			}
		}
	}
	slices.SortFunc(files, func(a, b candidate) int {
		if a.mtime.Equal(b.mtime) {
			return strings.Compare(b.path, a.path)
		}
		return b.mtime.Compare(a.mtime)
	})
	var notes []string
	for _, file := range files[:min(5, len(files))] {
		raw, e := paths.Tail(file.path, 4<<20)
		if e != nil {
			continue
		}
		lines := strings.Split(raw, "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			line := lines[i]
			if !strings.Contains(line, "token_count") || !strings.Contains(line, "rate_limits") {
				continue
			}
			var event M
			if json.Unmarshal([]byte(line), &event) != nil || event["type"] != "event_msg" {
				continue
			}
			p := wire.Obj(event["payload"])
			limits := wire.Obj(p["rate_limits"])
			if p["type"] != "token_count" || limits == nil {
				continue
			}
			stamp := Epoch(event["timestamp"])
			reason := ""
			switch {
			case math.IsNaN(stamp):
				reason = "离线快照时间无效，已跳过"
			case stamp < cutoff:
				reason = "已跳过账号切换前的离线快照"
			case stamp < oldest:
				reason = "离线快照已过期，已跳过"
			}
			if reason != "" {
				if !slices.Contains(notes, reason) {
					notes = append(notes, reason)
				}
				continue
			}
			return Normalize(M{"rateLimits": camel(limits)}, "rollout_cache", event["timestamp"]), notes
		}
	}
	return nil, notes
}
