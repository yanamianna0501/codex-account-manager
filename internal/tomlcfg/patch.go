package tomlcfg

import (
	"bytes"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"

	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

type M = wire.Object

var fields = []string{"cli_auth_credentials_store", "model", "model_reasoning_effort", "service_tier", "model_provider"}

func Validate(m M) error {
	if m == nil {
		return wire.Bad("仅支持快捷配置字段")
	}
	for k, v := range m {
		if !slices.Contains(fields, k) {
			return wire.Bad("仅支持快捷配置字段")
		}
		if v == nil {
			continue
		}
		s, ok := v.(string)
		if !ok || strings.IndexFunc(s, func(c rune) bool { return c < 32 || c == 127 }) >= 0 {
			return wire.Bad("配置值必须是单行字符串")
		}
	}
	return nil
}

func parse(raw string) (M, error) {
	doc := M{}
	if e := toml.Unmarshal([]byte(raw), &doc); e != nil {
		return nil, wire.Bad(e.Error())
	}
	return doc, nil
}

func summary(raw string) M {
	doc, e := parse(raw)
	if e != nil {
		return M{"quick": M{}, "sections": M{}, "provider": M{}, "error": e.Error()}
	}
	q, details, sections := M{}, M{}, M{}
	for _, k := range fields {
		q[k] = nil
		if s, ok := doc[k].(string); ok {
			q[k] = s
		}
	}
	provider := wire.Obj(wire.Obj(doc["model_providers"])[wire.Str(q["model_provider"])])
	for _, k := range []string{"name", "base_url", "wire_api", "requires_openai_auth", "supports_websockets"} {
		switch provider[k].(type) {
		case string, bool:
			details[k] = provider[k]
		}
	}
	for k, v := range doc {
		if k == "model_providers" {
			continue
		}
		switch x := v.(type) {
		case M:
			sections[k] = len(x)
		case []any:
			if len(x) > 0 && wire.Obj(x[0]) != nil {
				sections[k] = len(x)
			}
		case []M:
			if len(x) > 0 {
				sections[k] = len(x)
			}
		}
	}
	return M{"quick": q, "provider": details, "sections": sections, "sectionCount": len(sections)}
}

func literal(value string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.Encode(value)
	return strings.TrimSuffix(b.String(), "\n")
}

// Patch uses syntax ranges for strings (including multi-line strings). It
// never serializes the document or treats a quoted '#' as a comment.
func Patch(raw string, changes M, order ...string) (string, error) {
	if e := Validate(changes); e != nil {
		return "", e
	}
	expected, e := parse(raw)
	if e != nil {
		return "", e
	}
	pending := map[string]string{}
	for k, v := range changes {
		val := wire.Str(v)
		old, exists := expected[k]
		if exists {
			if _, ok := old.(string); !ok {
				return "", wire.Bad(k + " 不是字符串，请使用原始编辑器")
			}
		}
		if val == "" {
			delete(expected, k)
			if !exists {
				continue
			}
		} else {
			expected[k] = val
			if old == val {
				continue
			}
		}
		pending[k] = val
	}
	if len(pending) == 0 {
		return raw, nil
	}
	var p unstable.Parser
	p.Reset([]byte(raw))
	var out strings.Builder
	pos, insert := 0, len(raw)
	for p.NextExpression() {
		expr := p.Expression()
		keys := expr.Key()
		if !keys.Next() {
			continue
		}
		key := keys.Node()
		start := int(key.Raw.Offset)
		if expr.Kind != unstable.KeyValue {
			insert = strings.LastIndexByte(raw[:start], '\n') + 1
			break
		}
		k := string(key.Data)
		value, ok := pending[k]
		if !ok {
			continue
		}
		delete(pending, k)
		r := expr.Value().Raw
		lo, hi := int(r.Offset), int(r.Offset+r.Length)
		if value != "" {
			out.WriteString(raw[pos:lo])
			out.WriteString(literal(value))
			pos = hi
			continue
		}
		tail := strings.TrimLeft(raw[hi:], " \t")
		if strings.HasPrefix(tail, "#") {
			out.WriteString(raw[pos:start])
			pos = len(raw) - len(tail)
		} else {
			line := strings.LastIndexByte(raw[:start], '\n') + 1
			out.WriteString(raw[pos:line])
			pos = len(raw)
			if i := strings.IndexByte(raw[hi:], '\n'); i >= 0 {
				pos = hi + i + 1
			}
		}
	}
	if p.Error() != nil {
		return "", wire.Bad("无法安全修改，请使用原始编辑器")
	}
	out.WriteString(raw[pos:insert])
	nl := "\n"
	if strings.Contains(raw, "\r\n") {
		nl = "\r\n"
	}
	if len(order) == 0 {
		order = fields
	}
	for _, k := range order {
		if v := pending[k]; v != "" {
			if out.Len() > 0 && !strings.HasSuffix(out.String(), "\n") {
				out.WriteString(nl)
			}
			out.WriteString(k + " = " + literal(v) + nl)
		}
	}
	out.WriteString(raw[insert:])
	result := out.String()
	check, e := parse(result)
	if e != nil {
		return "", e
	}
	if !maps.EqualFunc(check, expected, reflect.DeepEqual) {
		return "", wire.Bad("无法安全修改，请使用原始编辑器")
	}
	return result, nil
}
