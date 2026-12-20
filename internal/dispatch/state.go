package dispatch

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/lock"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

type M = wire.Object
type State struct {
	P                                           paths.Paths
	Priority, Disabled, Pref, Cooldowns, Leases string
}

func New(p paths.Paths) State {
	return State{
		p,
		filepath.Join(p.Config, "priority"),
		filepath.Join(p.Config, "disabled"),
		filepath.Join(p.Cache, "preferred_codex_slot"),
		filepath.Join(p.Cache, "cooldowns"),
		filepath.Join(p.Cache, "leases"),
	}
}

func (s State) Lock(expected ...string) (*os.File, error) {
	if e := paths.Private(s.P.Cache); e != nil {
		return nil, e
	}
	l, e := lock.Acquire(filepath.Join(s.P.Cache, "state.flock"), true)
	if e != nil {
		return nil, e
	}
	for _, dir := range []string{s.P.Config, s.Cooldowns, s.Leases} {
		if e = paths.Private(dir); e != nil {
			l.Close()
			return nil, e
		}
	}
	if len(expected) > 0 {
		if e = s.CheckVersion(expected[0]); e != nil {
			l.Close()
			return nil, e
		}
	}
	return l, nil
}

func (s State) key(name string) string {
	if !paths.Valid(name) {
		return ""
	}
	return paths.Key(s.P.Slot(name))
}

func (s State) canonical(name string) string {
	path := paths.Resolved(s.P.Slot(name))
	if filepath.Dir(path) == paths.Resolved(s.P.Home) && paths.Key(path) != "" {
		b := filepath.Base(path)
		if b == ".codex" {
			return "acc1"
		}
		if n, ok := strings.CutPrefix(b, ".codex-"); ok && n != "acc1" && paths.Valid(n) {
			return n
		}
	}
	return name
}

var space = regexp.MustCompile(`[\s\v]+`)

func compact(s string) string { return space.ReplaceAllString(s, "") }
func tokens(s string) ([]string, error) {
	names := strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(", \r\n\t\f\v", r) })
	if names == nil {
		names = []string{}
	}
	for _, k := range names {
		if e := paths.Validate(k); e != nil {
			return nil, e
		}
	}
	return names, nil
}

type entry struct{ name, line string }

func entries(path string) ([]entry, error) {
	if paths.Link(path) {
		return nil, nil
	}
	raw, e := paths.Read(path)
	if e != nil {
		return nil, e
	}
	var result []entry
	for _, line := range strings.SplitAfter(raw, "\n") {
		if line == "" {
			continue
		}
		val, _, _ := strings.Cut(line, "#")
		name := compact(val)
		if name != "" {
			if e = paths.Validate(name); e != nil {
				return nil, e
			}
		}
		result = append(result, entry{name, line})
	}
	return result, nil
}

func names(path string) ([]string, error) {
	items, e := entries(path)
	result := []string{}
	for _, row := range items {
		if row.name != "" {
			result = append(result, row.name)
		}
	}
	return result, e
}

func (s State) preferred() (string, error) {
	if paths.Link(s.Pref) {
		return "", nil
	}
	raw, e := paths.Read(s.Pref)
	name := compact(raw)
	if !paths.Valid(name) {
		name = ""
	}
	return name, e
}

func (s State) disabled() (map[string]bool, error) {
	list, e := names(s.Disabled)
	if e != nil {
		return nil, e
	}
	env, e := tokens(s.P.Disabled)
	if e != nil {
		return nil, e
	}
	result := map[string]bool{}
	for _, k := range append(list, env...) {
		result[k] = true
		if id := s.key(k); id != "" {
			result["#"+id] = true
		}
	}
	return result, nil
}

func cooldownTime(raw string) int64 {
	v, _, _ := strings.Cut(raw, "\n")
	n, e := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if e != nil {
		return 0
	}
	return n
}

func (s State) cooldown(slot string, now int64) M {
	path := filepath.Join(s.Cooldowns, slot)
	if paths.CredentialName(slot) || paths.Link(path) {
		return nil
	}
	raw, e := paths.Read(path)
	if e != nil {
		return nil
	}
	lines := strings.Split(raw, "\n")
	until, e := strconv.ParseInt(strings.TrimSpace(lines[0]), 10, 64)
	if e != nil {
		return nil
	}
	if until <= now {
		remove(path)
		return nil
	}
	var stamp int64
	if len(lines) > 1 {
		stamp, _ = strconv.ParseInt(strings.TrimSpace(lines[1]), 10, 64)
	}
	return M{"until": until, "recordedAt": max(0, stamp), "remainingSec": until - now}
}

func (s State) Inventory() (M, error) {
	l, e := s.Lock()
	if e != nil {
		return nil, e
	}
	defer l.Close()
	return s.Snapshot(true)
}

// Snapshot requires state.flock. No RPC may be issued under the routing lock.
func (s State) Snapshot(includeLeases bool) (M, error) {
	pref, e := s.preferred()
	if e != nil {
		return nil, e
	}
	disabled, e := s.disabled()
	if e != nil {
		return nil, e
	}
	var priority []string
	if s.P.Priority != "" {
		priority, e = tokens(s.P.Priority)
	} else {
		priority, e = names(s.Priority)
	}
	if e != nil {
		return nil, e
	}
	candidates := append([]string{pref}, priority...)
	candidates = append(candidates, "acc3", "acc1", "acc2")
	dirs, e := os.ReadDir(s.P.Home)
	if e != nil {
		return nil, e
	}
	var links []string
	for _, f := range dirs {
		n, ok := strings.CutPrefix(f.Name(), ".codex-")
		if !ok || !paths.Valid(n) {
			continue
		}
		if f.IsDir() {
			candidates = append(candidates, n)
		} else if f.Type()&os.ModeSymlink != 0 {
			links = append(links, n)
		}
	}
	// Preserve the first priority position but always display the primary as acc1.
	byID := map[string]M{}
	keys := map[string]string{}
	slots, order := []M{}, []string{}
	primary := s.key("acc1")
	for _, name := range candidates {
		if !paths.Valid(name) || keys[name] != "" {
			continue
		}
		id := s.key(name)
		if id == "" {
			continue
		}
		keys[name] = id
		if byID[id] != nil {
			continue
		}
		canonical := s.canonical(name)
		if id == primary {
			name, canonical = "acc1", "acc1"
		}
		keys[name] = id
		home := s.P.Slot(name)
		off := disabled[name] || disabled["#"+id]
		item := M{"slot": name, "canonical": canonical, "aliases": []string{}, "home": home, "identity": id,
			"symlink": paths.Link(home), "protected": name == "acc1", "disabled": off, "cooldown": nil}
		slots = append(slots, item)
		byID[id] = item
		if !off {
			order = append(order, name)
		}
	}
	for _, name := range links {
		if id := s.key(name); byID[id] != nil {
			keys[name] = id
		}
	}
	observedAt := time.Now().Unix()
	cooldowns := M{}
	stamps := map[string][2]int64{}
	for name, id := range keys {
		item := byID[id]
		if name != item["canonical"] {
			item["aliases"] = append(item["aliases"].([]string), name)
		}
		if cd := s.cooldown(name, observedAt); cd != nil {
			cooldowns[name] = cd
			stamps[name] = [2]int64{cd["until"].(int64), cd["recordedAt"].(int64)}
			cur := wire.Obj(item["cooldown"])
			if cur == nil || cd["until"].(int64) > cur["until"].(int64) ||
				cd["until"] == cur["until"] && cd["recordedAt"].(int64) > cur["recordedAt"].(int64) {
				item["cooldown"] = cd
			}
		}
	}
	for _, item := range slots {
		slices.Sort(item["aliases"].([]string))
		// Dispatch v2 keys cooldowns by directory identity, including after rename.
		id := wire.Str(item["identity"])
		cd, _ := cooldownDetail(filepath.Join(s.Cooldowns, id+".json"), id, observedAt)
		if cd != nil {
			cur := wire.Obj(item["cooldown"])
			if cur == nil || cd["until"].(int64) >= cur["until"].(int64) {
				name := wire.Str(item["slot"])
				item["cooldown"], cooldowns[name] = cd, cd
				stamps[name] = [2]int64{cd["until"].(int64), cd["recordedAt"].(int64)}
			}
		}
	}
	off := []string{}
	for name := range disabled {
		if !strings.HasPrefix(name, "#") {
			off = append(off, name)
		}
	}
	slices.Sort(off)
	var preferred any
	if pref != "" {
		preferred = pref
	}
	overrides := M{}
	if s.P.Priority != "" {
		overrides["CODEX_PRIORITY"] = s.P.Priority
	}
	if s.P.Disabled != "" {
		overrides["CODEX_DISABLED"] = s.P.Disabled
	}
	// Exclude the countdown, probe cache and leases from optimistic concurrency.
	raw, e := json.Marshal([]any{pref, priority, order, off, stamps, keys, overrides})
	if e != nil {
		return nil, e
	}
	result := M{"priority": priority, "order": order, "slots": slots, "preferred": preferred, "overrides": overrides,
		"observedAt": observedAt, "disabled": off, "cooldowns": cooldowns, "routingVersion": wire.Hash(string(raw))}
	if includeLeases {
		stats, e := s.scanLeases(keys)
		if e != nil {
			return nil, e
		}
		active, expired, unknown := 0, 0, 0
		for id, item := range byID {
			v := stats[id]
			v.attach(item)
			active += len(v.active)
			unknown += v.unknown
			expired += v.expired
		}
		result["activeLeaseTotal"], result["unknownLeaseTotal"] = active, unknown
		result["leaseDiagnostics"] = M{"active": active, "expired": expired, "unknown": unknown}
	}
	return result, nil
}
