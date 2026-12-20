// Package wire holds the open-ended JSON objects exchanged with Codex and the UI.
package wire

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"math"
	"time"
)

type Object = map[string]any

func Obj(v any) Object {
	if o, ok := v.(OrderedObject); ok {
		return o.Values
	}
	m, _ := v.(Object)
	return m
}

func Str(v any) string { s, _ := v.(string); return s }
func Num(v any) float64 {
	switch x := v.(type) {
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case float64:
		if !math.IsInf(x, 0) {
			return x
		}
	case json.Number:
		if n, e := x.Float64(); e == nil {
			return n
		}
	}
	return math.NaN()
}

func Now() float64         { return float64(time.Now().UnixNano()) / 1e9 }
func Hash(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func Decode(r io.Reader, v any) error {
	d := json.NewDecoder(r)
	d.UseNumber()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		return Bad("JSON 格式无效")
	}
	return nil
}

type Error struct {
	Status  int
	Message string
	Details Object
}

func (e *Error) Error() string { return e.Message }
func Bad(s string) error       { return &Error{Status: 400, Message: s} }
func Deny(s string) error      { return &Error{Status: 403, Message: s} }
func Conflict(s string) error  { return &Error{Status: 409, Message: s} }
func RPC(s string) error       { return &Error{Status: 502, Message: s} }
func Public(err error) (int, string) {
	var e *Error
	switch {
	case errors.As(err, &e):
		return e.Status, e.Message
	case errors.Is(err, fs.ErrNotExist):
		return 404, "资源、槽位或登录会话不存在"
	case errors.Is(err, fs.ErrExist):
		return 409, "槽位已存在或为符号链接"
	default:
		return 500, "请检查文件权限、符号链接和 CODEX_BIN"
	}
}

// OrderedObject retains member order for the two protocol fields where
// position has meaning: quick edits and the first available rate-limit pool.
type OrderedObject struct {
	Values Object
	Keys   []string
}

func (o OrderedObject) MarshalJSON() ([]byte, error) { return json.Marshal(o.Values) }

func OrderField(parent Object, key string, raw []byte) {
	values := Obj(parent[key])
	if len(values) < 2 {
		return
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return
	}
	d := json.NewDecoder(bytes.NewReader(fields[key]))
	if token, e := d.Token(); e != nil || token != json.Delim('{') {
		return
	}
	order := OrderedObject{Values: values}
	seen := map[string]bool{}
	for d.More() {
		name, e := d.Token()
		if e != nil {
			return
		}
		k, ok := name.(string)
		if !ok {
			return
		}
		var skip json.RawMessage
		if d.Decode(&skip) != nil {
			return
		}
		if !seen[k] {
			order.Keys = append(order.Keys, k)
			seen[k] = true
		}
	}
	if len(order.Keys) == len(values) {
		parent[key] = order
	}
}

func Keys(v any, fallback []string) []string {
	if x, ok := v.(OrderedObject); ok {
		return x.Keys
	}
	return fallback
}
