package rpc_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/rpc"
	. "github.com/yanamianna0501/codex-account-manager/internal/testkit"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

func TestThreads(t *testing.T) {
	p := Home(t)
	home, id, ctx := p.Slot("acc2"), strings.ToUpper(TestThreadID), t.Context()
	opts := rpc.ThreadListOptions{Archived: true, Cursor: "cur", SearchTerm: "search", Cwd: "/example", SortKey: "updated_at", SortDirection: "desc"}
	page, e := rpc.ListThreads(ctx, home, p.Bin, rpc.Timeout, opts)
	Must(t, e)
	rows := page["data"].([]M)
	Equal(t, len(rows), 1)
	Equal(t, rows[0]["archived"], true)
	Equal(t, rows[0]["secret"], nil)
	Equal(t, page["nextCursor"], "more +/")
	for _, load := range []bool{false, true} {
		result, e := rpc.ReadThread(ctx, home, p.Bin, rpc.Timeout, id, load)
		Must(t, e)
		thread := wire.Obj(result["thread"])
		Equal(t, thread["id"], TestThreadID)
		if !load {
			Equal(t, thread["turns"], nil)
			continue
		}
		turns := thread["turns"].([]M)
		Equal(t, len(turns), 20)
		items := turns[0]["items"].([]M)
		Equal(t, len(items), 2)
		Equal(t, items[0]["text"], "question")
		Equal(t, utf8.RuneCountInString(wire.Str(items[1]["text"])), 513)
		raw, _ := json.Marshal(result)
		Equal(t, strings.Contains(string(raw), "private"), false)
	}
	Must(t, rpc.RenameThread(ctx, home, p.Bin, rpc.Timeout, id, " 新名字 "))
	Must(t, rpc.ArchiveThread(ctx, home, p.Bin, rpc.Timeout, id))
	Must(t, rpc.UnarchiveThread(ctx, home, p.Bin, rpc.Timeout, id))
	Must(t, rpc.DeleteThread(ctx, home, p.Bin, rpc.Timeout, id))
	lines := strings.Split(strings.TrimSpace(Text(t, filepath.Join(home, "calls"))), "\n")
	Equal(t, len(lines), 21)
	for i, method := range strings.Fields("thread/list thread/read thread/read thread/name/set thread/archive thread/unarchive thread/delete") {
		var msg M
		Must(t, json.Unmarshal([]byte(lines[i*3+2]), &msg))
		Equal(t, msg["method"], method)
		args := wire.Obj(msg["params"])
		if i == 0 {
			Equal(t, args, M{"archived": true, "cursor": "cur", "searchTerm": "search", "cwd": "/example", "sortKey": "updated_at", "sortDirection": "desc", "limit": 30.0})
		} else {
			Equal(t, args["threadId"], TestThreadID)
		}
		if i == 1 || i == 2 {
			Equal(t, args["includeTurns"], i == 2)
		}
		if i == 3 {
			Equal(t, args["name"], "新名字")
		}
	}
	dead(t, filepath.Join(home, "pid"))
}

func TestThreadsInvalidBeforeHandshake(t *testing.T) {
	p := Home(t)
	home, ctx := p.Slot("acc1"), t.Context()
	for _, id := range []string{"", " " + TestThreadID, TestThreadID + "\n", strings.ReplaceAll(TestThreadID, "-", ""), "z" + TestThreadID[1:], "../bad"} {
		_, e := rpc.ReadThread(ctx, home, p.Bin, time.Second, id, false)
		Code(t, e, 400)
		Code(t, rpc.RenameThread(ctx, home, p.Bin, time.Second, id, "test"), 400)
		Code(t, rpc.ArchiveThread(ctx, home, p.Bin, time.Second, id), 400)
		Code(t, rpc.UnarchiveThread(ctx, home, p.Bin, time.Second, id), 400)
		Code(t, rpc.DeleteThread(ctx, home, p.Bin, time.Second, id), 400)
	}
	for _, name := range []string{"  ", "a\nb", "name\n", strings.Repeat("字", 201)} {
		Code(t, rpc.RenameThread(ctx, home, p.Bin, time.Second, TestThreadID, name), 400)
	}
	_, e := rpc.ListThreads(ctx, home, p.Bin, time.Second, rpc.ThreadListOptions{Limit: 101})
	Code(t, e, 400)
	Equal(t, paths.Exists(filepath.Join(home, "pid")), false)
	Write(t, filepath.Join(home, "timeout"), "")
	_, e = rpc.ListThreads(ctx, home, p.Bin, time.Second, rpc.ThreadListOptions{})
	Code(t, e, 504)
	dead(t, filepath.Join(home, "pid"))
	dead(t, filepath.Join(home, "child"))
}
