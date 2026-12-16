package dispatch

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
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

func routingKey(data M) []any {
	key := []any{data["priority"], data["preferred"]}
	for _, s := range data["slots"].([]M) {
		key = append(key, s["slot"], s["identity"], s["disabled"], wire.Obj(s["cooldown"])["until"])
	}
	return key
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
	l, e := s.Lock()
	if e != nil {
		return e
	}
	defer l.Close()
	if snapshot != nil {
		data, e := s.Snapshot(false)
		if e != nil {
			return e
		}
		if !reflect.DeepEqual(routingKey(snapshot), routingKey(data)) {
			return wire.Conflict("调度状态已变化，请重新均衡")
		}
	}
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

func (s State) Pin(slot string) error {
	l, e := s.Lock()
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
	if e = paths.Write(s.Pref, target+"\n"); e != nil {
		return e
	}
	return remove(filepath.Join(s.Cooldowns, target))
}

func (s State) Clear(slot string) error {
	if e := paths.Validate(slot); e != nil {
		return e
	}
	l, e := s.Lock()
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

func (s State) Reset(clear bool) error {
	l, e := s.Lock()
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

func (s State) SetDisabled(slot string, off bool) (M, error) {
	if e := paths.Validate(slot); e != nil {
		return nil, e
	}
	l, e := s.Lock()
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
		if out.Len() > 0 && !strings.HasSuffix(out.String(), "\n") {
			out.WriteByte('\n')
		}
		out.WriteString(target + "\n")
	}
	if e = paths.Write(s.Disabled, out.String()); e != nil {
		return nil, e
	}
	if off {
		pref, e := s.preferred()
		if e != nil {
			return nil, e
		}
		if matches(pref) {
			if e = remove(s.Pref); e != nil {
				return nil, e
			}
		}
	} else if e = s.clearWhere(matches); e != nil {
		return nil, e
	}
	return M{"disabled": off || still, "disabledByEnv": still}, nil
}

var modelRE = regexp.MustCompile(`^[a-zA-Z0-9._:/-]{1,128}$`)

func (s State) Init(slot, model, effort string, fast, shared bool) (M, error) {
	if e := paths.Validate(slot); e != nil {
		return nil, e
	}
	l, e := s.Lock()
	if e != nil {
		return nil, e
	}
	defer l.Close()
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

// PrepareChange resolves aliases and validates all affected state before the
// directory move. The caller holds state.flock through commit.
func (s State) PrepareChange(slot, target, id string) (func() ([]string, error), error) {
	if e := s.CheckLeases(map[string]string{slot: id}); e != nil {
		return nil, e
	}
	files, e := os.ReadDir(s.Leases)
	if e != nil {
		return nil, e
	}
	var removals []string
	for _, f := range files {
		if strings.HasPrefix(f.Name(), slot+"@") && strings.HasSuffix(f.Name(), ".lease") && f.Type().IsRegular() {
			removals = append(removals, filepath.Join(s.Leases, f.Name()))
		}
	}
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
	if pref == slot {
		if target != "" {
			writes[s.Pref] = target + "\n"
		} else {
			removals = append(removals, s.Pref)
		}
	}
	cd := filepath.Join(s.Cooldowns, slot)
	move := ""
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
					move = dest
				}
			}
			if move == "" {
				removals = append(removals, cd)
			}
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
	return func() ([]string, error) {
		for path, data := range writes {
			if e := paths.Write(path, data); e != nil {
				return nil, e
			}
		}
		if move != "" {
			if e := os.Rename(cd, move); e != nil {
				return nil, e
			}
		}
		for _, path := range removals {
			if e := remove(path); e != nil {
				return nil, e
			}
		}
		return warnings, nil
	}, nil
}
