package rpc

import (
	"context"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

type ThreadListOptions struct {
	Archived                                        bool
	Limit                                           int
	Cursor, SearchTerm, Cwd, SortKey, SortDirection string
}

var threadUUID = regexp.MustCompile(`^[0-9A-Fa-f]{8}-(?:[0-9A-Fa-f]{4}-){3}[0-9A-Fa-f]{12}$`)

func ThreadID(id string) (string, error) {
	if !threadUUID.MatchString(id) {
		return "", wire.Bad("对话 ID 必须是标准 UUID")
	}
	return strings.ToLower(id), nil
}

func threadCall(ctx context.Context, home, bin string, timeout time.Duration, method string, params M) (M, error) {
	if method != "thread/list" {
		id, err := ThreadID(wire.Str(params["threadId"]))
		if err != nil {
			return nil, err
		}
		params["threadId"] = id
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c, err := connect(ctx, home, bin)
	if err != nil {
		return nil, err
	}
	defer c.close()
	raw, err := c.call(ctx, method, params)
	if err != nil {
		return nil, err
	}
	result := wire.Obj(raw)
	if result == nil {
		return nil, wire.RPC("对话响应无效")
	}
	return result, nil
}

func clip(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i] + "…"
		}
		n--
	}
	return s
}

// Only expose short text excerpts. Tool calls, reasoning, attachments and
// arbitrary nested app-server fields never pass through to the browser.
func summaries(raw any) []M {
	turns, _ := raw.([]any)
	out := []M{}
	remaining := 64
	for _, v := range turns[max(0, len(turns)-20):] {
		items, _ := wire.Obj(v)["items"].([]any)
		messages := []M{}
		for _, value := range items {
			if remaining == 0 {
				break
			}
			item := wire.Obj(value)
			var text string
			switch item["type"] {
			case "agentMessage":
				text = wire.Str(item["text"])
			case "userMessage":
				parts, _ := item["content"].([]any)
				for _, p := range parts {
					part := wire.Obj(p)
					if part["type"] == "text" {
						text += clip(wire.Str(part["text"]), 512)
						if len(text) >= 2048 {
							break
						}
					}
				}
			}
			if text != "" {
				messages = append(messages, M{"type": item["type"], "text": clip(text, 512)})
				remaining--
			}
		}
		if len(messages) > 0 {
			out = append(out, M{"items": messages})
		}
	}
	return out
}

func threadView(raw any, turns bool) M {
	t := wire.Obj(raw)
	id, err := ThreadID(wire.Str(t["id"]))
	if err != nil {
		return nil
	}
	out := M{"id": id}
	for _, k := range []string{"name", "title", "preview", "model", "modelProvider", "cwd"} {
		if s := wire.Str(t[k]); s != "" {
			out[k] = clip(s, 1024)
		}
	}
	for _, k := range []string{"createdAt", "updatedAt", "tokensUsed"} {
		if n, ok := t[k].(float64); ok {
			out[k] = n
		}
	}
	if archived, ok := t["archived"].(bool); ok {
		out["archived"] = archived
	}
	if turns {
		out["turns"] = summaries(t["turns"])
	}
	return out
}

func ListThreads(ctx context.Context, home, bin string, timeout time.Duration, opts ThreadListOptions) (M, error) {
	if opts.Limit == 0 {
		opts.Limit = 30
	}
	if opts.Limit < 1 || opts.Limit > 100 {
		return nil, wire.Bad("每页对话数须为 1 至 100")
	}
	switch opts.SortKey {
	case "", "created_at", "updated_at", "recency_at", "section_position":
	default:
		return nil, wire.Bad("排序字段无效")
	}
	if opts.SortDirection != "" && opts.SortDirection != "asc" && opts.SortDirection != "desc" {
		return nil, wire.Bad("排序方向无效")
	}
	params := M{"archived": opts.Archived, "limit": opts.Limit}
	for k, v := range map[string]string{"cursor": opts.Cursor, "searchTerm": opts.SearchTerm, "cwd": opts.Cwd, "sortKey": opts.SortKey, "sortDirection": opts.SortDirection} {
		if v != "" {
			params[k] = v
		}
	}
	r, err := threadCall(ctx, home, bin, timeout, "thread/list", params)
	if err != nil {
		return nil, err
	}
	data, ok := r["data"].([]any)
	if !ok {
		return nil, wire.RPC("对话列表无效")
	}
	rows := []M{}
	for _, v := range data[:min(len(data), opts.Limit)] {
		if row := threadView(v, false); row != nil {
			if row["archived"] == nil {
				row["archived"] = opts.Archived
			}
			rows = append(rows, row)
		}
	}
	return M{"data": rows, "nextCursor": wire.Str(r["nextCursor"])}, nil
}

func ReadThread(ctx context.Context, home, bin string, timeout time.Duration, id string, includeTurns bool) (M, error) {
	r, err := threadCall(ctx, home, bin, timeout, "thread/read", M{"threadId": id, "includeTurns": includeTurns})
	if err != nil {
		return nil, err
	}
	t := threadView(r["thread"], includeTurns)
	if t == nil || t["id"] != strings.ToLower(id) {
		return nil, wire.RPC("对话详情无效")
	}
	return M{"thread": t}, nil
}

func RenameThread(ctx context.Context, home, bin string, timeout time.Duration, id, name string) error {
	hasControl := strings.IndexFunc(name, unicode.IsControl) >= 0
	name = strings.TrimSpace(name)
	if hasControl || name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 200 {
		return wire.Bad("对话名称须为 1 至 200 个字符，不能包含控制字符")
	}
	_, err := threadCall(ctx, home, bin, timeout, "thread/name/set", M{"threadId": id, "name": name})
	return err
}

func ArchiveThread(ctx context.Context, home, bin string, timeout time.Duration, id string) error {
	_, err := threadCall(ctx, home, bin, timeout, "thread/archive", M{"threadId": id})
	return err
}

func UnarchiveThread(ctx context.Context, home, bin string, timeout time.Duration, id string) error {
	// The unarchive response contains a thread. Discard it, just as for other writes.
	_, err := threadCall(ctx, home, bin, timeout, "thread/unarchive", M{"threadId": id})
	return err
}

func DeleteThread(ctx context.Context, home, bin string, timeout time.Duration, id string) error {
	_, err := threadCall(ctx, home, bin, timeout, "thread/delete", M{"threadId": id})
	return err
}
