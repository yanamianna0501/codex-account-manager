package dispatch

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/lock"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/proc"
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

func (s State) Lock() (*os.File, error) {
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

func (s State) cooldown(slot string) any {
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
	now := time.Now().Unix()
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

var pidRE = regexp.MustCompile(`^[0-9]{1,10}$`)

func (s State) leases(slot string, strict bool) ([]M, error) {
	files, e := os.ReadDir(s.Leases)
	if e != nil {
		return nil, e
	}
	result := []M{}
	for _, f := range files {
		rest, ok := strings.CutPrefix(f.Name(), slot+"@")
		if !ok || !strings.HasSuffix(rest, ".lease") || !f.Type().IsRegular() {
			continue
		}
		raw, _, _ := strings.Cut(rest, ".")
		if !pidRE.MatchString(raw) {
			continue
		}
		pid, _ := strconv.Atoi(raw)
		if !proc.Alive(pid) {
			continue
		}
		sig, e := paths.Read(filepath.Join(s.Leases, f.Name()))
		if e != nil {
			return nil, e
		}
		sig = strings.TrimSpace(sig)
		current := proc.Signature(pid)
		if sig != "" && sig != current && (current != "" || !strict) {
			continue
		}
		fields := strings.SplitN(current, " ", 7)
		item := M{"pid": pid, "file": f.Name(), "uid": nil, "startedAt": nil, "command": nil}
		if uid, e := strconv.Atoi(fields[0]); e == nil {
			item["uid"] = uid
		}
		if len(fields) >= 6 {
			item["startedAt"] = strings.Join(fields[1:6], " ")
		}
		if len(fields) > 6 {
			item["command"] = fields[6]
		}
		result = append(result, item)
	}
	return result, nil
}

func (s State) CheckLeases(homes map[string]string) error {
	files, e := os.ReadDir(s.Leases)
	if e != nil {
		return e
	}
	for _, f := range files {
		name, _, ok := strings.Cut(f.Name(), "@")
		if !ok || !paths.Valid(name) || !strings.HasSuffix(f.Name(), ".lease") {
			continue
		}
		match := homes[name] != ""
		for _, id := range homes {
			if wire.Hash(id)[:16] == s.key(name) {
				match = true
			}
		}
		if match {
			leases, e := s.leases(name, true)
			if e != nil {
				return e
			}
			if len(leases) > 0 {
				return wire.Conflict("该槽位仍有活跃租约，请等待相关进程退出后重试")
			}
		}
	}
	return nil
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
	for _, f := range dirs {
		if n, ok := strings.CutPrefix(f.Name(), ".codex-"); ok && f.IsDir() {
			candidates = append(candidates, n)
		}
	}
	slots, order := []M{}, []string{}
	seen := map[string]bool{}
	primary := s.key("acc1")
	for _, name := range candidates {
		if !paths.Valid(name) || seen[name] {
			continue
		}
		seen[name] = true
		id := s.key(name)
		if id == "" || seen["#"+id] {
			continue
		}
		seen["#"+id] = true
		leases := []M{}
		if includeLeases {
			leases, e = s.leases(name, false)
			if e != nil {
				return nil, e
			}
		}
		home := s.P.Slot(name)
		off := disabled[name] || disabled["#"+id]
		slots = append(slots, M{
			"slot":             name,
			"home":             home,
			"canonical":        s.canonical(name),
			"identity":         id,
			"symlink":          paths.Link(home),
			"protected":        name == "acc1" || id == primary,
			"disabled":         off,
			"cooldown":         s.cooldown(name),
			"leases":           leases,
			"activeLeaseCount": len(leases),
		})
		if !off {
			order = append(order, name)
		}
	}
	var preferred any
	if slices.Contains(order, pref) {
		preferred = pref
	}
	overrides := M{}
	if s.P.Priority != "" {
		overrides["CODEX_PRIORITY"] = s.P.Priority
	}
	if s.P.Disabled != "" {
		overrides["CODEX_DISABLED"] = s.P.Disabled
	}
	return M{"priority": priority, "order": order, "slots": slots, "preferred": preferred, "overrides": overrides}, nil
}
