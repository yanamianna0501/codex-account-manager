package dispatch

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

func Names(input any) ([]string, error) {
	values, ok := input.([]any)
	if !ok {
		return nil, wire.Bad("请提供槽位列表")
	}
	result := []string{}
	seen := map[string]bool{}
	for _, v := range values {
		n := wire.Str(v)
		if e := paths.Validate(n); e != nil {
			return nil, e
		}
		if !seen[n] {
			result = append(result, n)
			seen[n] = true
		}
	}
	return result, nil
}

// CheckVersion must run under state.flock, in the same critical section as the write.
func (s State) CheckVersion(expected string) error {
	if expected == "" {
		return nil
	}
	current, e := s.Snapshot(false)
	if e != nil {
		return e
	}
	if current["routingVersion"] != expected {
		return wire.Conflict("调度状态已变化，请刷新后重试")
	}
	return nil
}

func (s State) SavePriority(list []string, snapshot M) error {
	var out strings.Builder
	seen := map[string]bool{}
	for _, n := range list {
		if e := paths.Validate(n); e != nil {
			return e
		}
		if !seen[n] {
			out.WriteString(n + "\n")
			seen[n] = true
		}
	}
	l, e := s.Lock(wire.Str(snapshot["routingVersion"]))
	if e != nil {
		return e
	}
	defer l.Close()
	return paths.Write(s.Priority, out.String())
}

func remove(path string) error {
	if paths.Link(path) || paths.CredentialName(filepath.Base(path)) {
		return nil
	}
	if info, e := os.Lstat(path); e == nil && info.Mode().IsRegular() {
		if ok, e := paths.Regular(path); e != nil || !ok {
			return e
		}
		return os.Remove(path)
	}
	return nil
}

func (s State) Pin(slot string, expected ...string) error {
	l, e := s.Lock(expected...)
	if e != nil {
		return e
	}
	defer l.Close()
	if s.key(slot) == "" {
		return os.ErrNotExist
	}
	target := s.canonical(slot)
	off, e := s.disabled()
	if e != nil {
		return e
	}
	if off[slot] || off[target] || off["#"+s.key(target)] {
		return wire.Bad("请先启用该槽位")
	}
	return paths.Write(s.Pref, target+"\n")
}

func (s State) Clear(slot string, expected ...string) error {
	if e := paths.Validate(slot); e != nil {
		return e
	}
	l, e := s.Lock(expected...)
	if e != nil {
		return e
	}
	defer l.Close()
	return remove(filepath.Join(s.Cooldowns, slot))
}

func (s State) clearWhere(matches func(string) bool) error {
	files, e := os.ReadDir(s.Cooldowns)
	if e != nil {
		return e
	}
	for _, f := range files {
		if matches(f.Name()) {
			if e = remove(filepath.Join(s.Cooldowns, f.Name())); e != nil {
				return e
			}
		}
	}
	return nil
}

func (s State) Reset(clear bool, expected ...string) error {
	l, e := s.Lock(expected...)
	if e != nil {
		return e
	}
	defer l.Close()
	if _, e = paths.Regular(s.Pref); e != nil {
		return e
	}
	if e = remove(s.Pref); e != nil {
		return e
	}
	if clear {
		return s.clearWhere(func(string) bool { return true })
	}
	return nil
}

func (s State) SetDisabled(slot string, off bool, expected ...string) (M, error) {
	if e := paths.Validate(slot); e != nil {
		return nil, e
	}
	l, e := s.Lock(expected...)
	if e != nil {
		return nil, e
	}
	defer l.Close()
	target := s.canonical(slot)
	id := s.key(target)
	matches := func(n string) bool { return n == slot || n == target || id != "" && s.key(n) == id }
	rows, e := entries(s.Disabled)
	if e != nil {
		return nil, e
	}
	var out strings.Builder
	for _, row := range rows {
		if !matches(row.name) {
			out.WriteString(row.line)
		}
	}
	env, e := tokens(s.P.Disabled)
	if e != nil {
		return nil, e
	}
	still := !off && slices.ContainsFunc(env, matches)
	if off {
		appendDisabled(&out, target)
	}
	if e = paths.Write(s.Disabled, out.String()); e != nil {
		return nil, e
	}
	if !off {
		if e = s.clearWhere(matches); e != nil {
			return nil, e
		}
	}
	return M{"disabled": off || still, "disabledByEnv": still}, nil
}

// SwapSlotStateLocked runs after the credential swap, under the caller's state.flock.
func (s State) SwapSlotStateLocked(slot, primary string) ([]string, error) {
	a, b := s.key(slot), s.key(primary)
	if a == "" || b == "" || a == b {
		return nil, os.ErrInvalid
	}
	other := map[string]string{a: primary, b: slot}
	c := Change{writes: map[string]string{}}
	env, err := tokens(s.P.Disabled)
	if err != nil || slices.ContainsFunc(env, func(n string) bool { return other[s.key(n)] != "" }) {
		c.warnings = append(c.warnings, "CODEX_DISABLED 仍按原槽位生效，请核对启动环境中的禁用设置。")
	}

	for _, path := range []string{s.Disabled, s.Pref} {
		if _, err := paths.Regular(path); err != nil {
			return nil, err
		}
	}
	rows, err := entries(s.Disabled)
	if err != nil {
		return nil, err
	}
	var out strings.Builder
	moved := map[string]bool{}
	for _, row := range rows {
		if dest := other[s.key(row.name)]; dest != "" {
			moved[dest] = true
		} else {
			out.WriteString(row.line)
		}
	}
	if moved[slot] != moved[primary] {
		if moved[slot] {
			appendDisabled(&out, slot)
		} else {
			appendDisabled(&out, primary)
		}
		c.writes[s.Disabled] = out.String()
	}
	pref, err := s.preferred()
	if err != nil {
		return nil, err
	}
	if dest := other[s.key(pref)]; dest != "" {
		c.writes[s.Pref] = dest + "\n"
	}
	if err := s.swapCooldowns(&c, other); err != nil {
		return nil, err
	}
	warnings, err := c.Commit()
	if err != nil {
		return nil, errors.Join(err, c.Rollback())
	}
	return warnings, nil
}

func (s State) swapCooldowns(c *Change, other map[string]string) error {
	// V2 embeds the directory identity. readSidecar uses json.Number, so
	// recorded_ns and any additional numeric fields survive the rewrite.
	var sources []string
	for id, dest := range other {
		path := filepath.Join(s.Cooldowns, id+".json")
		data, err := readSidecar(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if wire.Num(data["schema_version"]) != 2 || data["identity"] != id || !paths.Valid(wire.Str(data["slot"])) || !safeNumber(data["until"]) {
			return os.ErrInvalid
		}
		target := s.key(dest)
		if target == id || other[target] == "" {
			return os.ErrInvalid
		}
		data["identity"], data["slot"] = target, dest
		raw, err := json.Marshal(data)
		if err != nil {
			return err
		}
		if len(raw) > maxSidecar {
			return os.ErrInvalid
		}
		c.writes[filepath.Join(s.Cooldowns, target+".json")] = string(raw)
		sources = append(sources, path)
	}

	// Legacy files can use aliases. Keep the effective longest cooldown,
	// breaking ties by recorded time as Snapshot does.
	files, err := os.ReadDir(s.Cooldowns)
	if err != nil {
		return err
	}
	for _, f := range files {
		dest := other[s.key(f.Name())]
		if dest == "" || paths.CredentialName(f.Name()) {
			continue
		}
		path := filepath.Join(s.Cooldowns, f.Name())
		raw, err := paths.ReadRequired(path)
		if err != nil {
			return err
		}
		target := filepath.Join(s.Cooldowns, dest)
		prev := c.writes[target]
		_, stamp, _ := strings.Cut(raw, "\n")
		_, oldStamp, _ := strings.Cut(prev, "\n")
		until, oldUntil := cooldownTime(raw), cooldownTime(prev)
		if until <= 0 {
			return os.ErrInvalid
		}
		if until > oldUntil || until == oldUntil && cooldownTime(stamp) > cooldownTime(oldStamp) {
			c.writes[target] = raw
		}
		sources = append(sources, path)
	}
	for _, path := range sources {
		if _, replaced := c.writes[path]; !replaced {
			c.removals = append(c.removals, path)
		}
	}
	return nil
}

func appendDisabled(out *strings.Builder, target string) {
	if out.Len() > 0 && !strings.HasSuffix(out.String(), "\n") {
		out.WriteByte('\n')
	}
	out.WriteString(target + "\n")
}

// DisableSlots only appends new identities. Preserve existing aliases and comments
// verbatim, even if the request includes a slot that is already disabled.
func (s State) DisableSlots(slots []string, version string) (M, error) {
	if len(slots) == 0 || len(slots) > 100 {
		return nil, wire.Bad("请提供 1 至 100 个槽位")
	}
	for _, slot := range slots {
		if e := paths.Validate(slot); e != nil {
			return nil, e
		}
	}
	if version == "" {
		return nil, wire.Bad("请提供调度版本")
	}
	l, e := s.Lock(version)
	if e != nil {
		return nil, e
	}
	defer l.Close()
	off, e := s.disabled()
	if e != nil {
		return nil, e
	}
	added, skipped := []string{}, []string{}
	for _, slot := range slots {
		target := s.canonical(slot)
		id := s.key(target)
		if id == "" {
			return nil, wire.Bad("槽位不存在")
		}
		if off[slot] || off[target] || off["#"+id] {
			skipped = append(skipped, slot)
			continue
		}
		off["#"+id] = true
		added = append(added, target)
	}
	if len(added) > 0 {
		raw, e := paths.Read(s.Disabled)
		if e != nil {
			return nil, e
		}
		var out strings.Builder
		out.WriteString(raw)
		for _, target := range added {
			appendDisabled(&out, target)
		}
		if e = paths.Write(s.Disabled, out.String()); e != nil {
			return nil, e
		}
		state, e := s.Snapshot(false)
		if e != nil {
			return nil, e
		}
		version = wire.Str(state["routingVersion"])
	}
	return M{"disabled": added, "skipped": skipped, "routingVersion": version, "changed": len(added) > 0}, nil
}

var modelRE = regexp.MustCompile(`^[a-zA-Z0-9._:/-]{1,128}$`)

func (s State) Init(slot, model, effort string, fast, shared bool) (M, error) {
	slot = strings.TrimSpace(slot)
	l, e := s.Lock()
	if e != nil {
		return nil, e
	}
	defer l.Close()
	if slot == "" {
		used := map[string]bool{"acc1": true}
		entries, e := os.ReadDir(s.P.Home)
		if e != nil {
			return nil, e
		}
		for _, entry := range entries {
			if name, ok := strings.CutPrefix(entry.Name(), ".codex-"); ok && paths.Valid(name) {
				used[name] = true
			}
		}
		for n := 2; ; n++ {
			candidate := fmt.Sprintf("acc%d", n)
			if !used[candidate] {
				slot = candidate
				break
			}
		}
	}
	if e := paths.Validate(slot); e != nil {
		return nil, e
	}
	if e = s.P.Guard(slot); e != nil {
		return nil, e
	}
	home := s.P.Slot(slot)
	if paths.Exists(home) {
		return nil, os.ErrExist
	}
	if !modelRE.MatchString(model) || !modelRE.MatchString(effort) {
		return nil, wire.Bad("模型或推理强度无效")
	}
	raw := fmt.Sprintf("cli_auth_credentials_store = \"file\"\nmodel = %q\n", model)
	if fast {
		raw += "service_tier = \"priority\"\n"
	}
	raw += fmt.Sprintf(`model_reasoning_effort = %q
model_provider = "chatgpt-http"

[model_providers.chatgpt-http]
name = "ChatGPT HTTP"
base_url = "https://chatgpt.com/backend-api/codex"
wire_api = "responses"
requires_openai_auth = true
supports_websockets = false
`, effort)
	if e = os.Mkdir(home, 0700); e != nil {
		return nil, e
	}
	created := []string{home}
	defer func() {
		for i := len(created) - 1; i >= 0; i-- {
			os.Remove(created[i])
		}
	}()
	cfg := filepath.Join(home, "config.toml")
	if e = paths.Write(cfg, raw); e != nil {
		return nil, e
	}
	created = append(created, cfg)
	primary := s.P.Slot("acc1")
	if shared && !paths.Link(primary) {
		for _, n := range []string{"AGENTS.md", "rules"} {
			src, dst := filepath.Join(primary, n), filepath.Join(home, n)
			if _, e := os.Stat(src); e == nil {
				if e = os.Symlink(src, dst); e != nil {
					return nil, e
				}
				created = append(created, dst)
			}
		}
	}
	created = nil
	return M{"slot": slot, "home": home}, nil
}

func (s State) rewrite(path, slot, target string) (string, error) {
	rows, e := entries(path)
	if e != nil {
		return "", e
	}
	var out strings.Builder
	emitted := false
	for _, r := range rows {
		if r.name == "" || r.name != slot && r.name != target && s.canonical(r.name) != slot {
			out.WriteString(r.line)
			continue
		}
		val, comment, has := strings.Cut(r.line, "#")
		indent := val[:len(val)-len(strings.TrimLeft(val, " \t"))]
		if has {
			comment = "#" + comment
		}
		if target != "" && !emitted {
			out.WriteString(indent + target + val[len(strings.TrimRight(val, " \r\n\t")):] + comment)
			emitted = true
		} else if has {
			out.WriteString(indent + comment)
		}
	}
	return out.String(), nil
}

// Change tracks only successfully applied routing edits. Expired lease
// cleanup is deliberately never undone.
type Change struct {
	writes            map[string]string
	removals, expired []string
	warnings          []string
	undo              []func() error
}

func (c *Change) Commit() ([]string, error) {
	for path, after := range c.writes {
		before, e := paths.ReadRequired(path)
		missing := errors.Is(e, os.ErrNotExist)
		if e != nil && !missing {
			return nil, e
		}
		if e = paths.Write(path, after); e != nil {
			return nil, e
		}
		c.undo = append(c.undo, func() error {
			if raw, e := paths.ReadRequired(path); e != nil || raw != after {
				return os.ErrInvalid
			}
			if missing {
				return remove(path)
			}
			return paths.Write(path, before)
		})
	}
	for _, path := range c.removals {
		before, e := paths.ReadRequired(path)
		if e != nil {
			return nil, e
		}
		if e = remove(path); e != nil {
			return nil, e
		}
		c.undo = append(c.undo, func() error {
			if paths.Exists(path) {
				return os.ErrExist
			}
			return paths.Write(path, before)
		})
	}
	for _, path := range c.expired {
		if e := remove(path); e != nil {
			return nil, e
		}
	}
	return c.warnings, nil
}

func (c *Change) Rollback() error {
	var err error
	for _, undo := range slices.Backward(c.undo) {
		err = errors.Join(err, undo())
	}
	return err
}

// PrepareChange resolves aliases and validates all affected state before the
// directory move. The caller holds state.flock through commit.
func (s State) PrepareChange(slot, target, id string) (*Change, error) {
	expired, e := s.guardLeases(map[string]string{slot: id})
	if e != nil {
		return nil, e
	}
	var removals []string
	writes := map[string]string{}
	for _, path := range []string{s.Priority, s.Disabled} {
		ok, e := paths.Regular(path)
		if e != nil {
			return nil, e
		}
		if ok {
			writes[path], e = s.rewrite(path, slot, target)
			if e != nil {
				return nil, e
			}
		}
	}
	if _, e = paths.Regular(s.Pref); e != nil {
		return nil, e
	}
	pref, e := s.preferred()
	if e != nil {
		return nil, e
	}
	if pref == slot || pref != "" && s.key(pref) == paths.DirectoryKey(id) {
		if target != "" {
			writes[s.Pref] = target + "\n"
		} else {
			removals = append(removals, s.Pref)
		}
	}
	cd := filepath.Join(s.Cooldowns, slot)
	if !paths.Link(cd) {
		ok, e := paths.Regular(cd)
		if e != nil {
			return nil, e
		}
		if ok {
			if target != "" {
				dest := filepath.Join(s.Cooldowns, target)
				a, e := paths.Read(cd)
				if e != nil {
					return nil, e
				}
				b, e := paths.Read(dest)
				if e != nil {
					return nil, e
				}
				if !paths.Exists(dest) || cooldownTime(a) > cooldownTime(b) {
					writes[dest] = a
				}
			}
			removals = append(removals, cd)
		}
	}
	warnings := []string{}
	for _, env := range [][2]string{{"CODEX_PRIORITY", s.P.Priority}, {"CODEX_DISABLED", s.P.Disabled}} {
		names, e := tokens(env[1])
		if e != nil {
			return nil, e
		}
		if slices.Contains(names, slot) {
			warnings = append(warnings, fmt.Sprintf("环境变量 %s 仍引用槽位 %s，请更新启动环境并重启管理器。", env[0], slot))
		}
	}
	return &Change{writes: writes, removals: removals, warnings: warnings, expired: expired}, nil
}
