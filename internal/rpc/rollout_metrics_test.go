package rpc

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tk "github.com/yanamianna0501/codex-account-manager/internal/testkit"
)

func TestRolloutMetricCursor(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "sessions", "2026", "12", "01", "rollout-demo.jsonl")
	tk.Must(t, os.MkdirAll(filepath.Dir(path), 0700))
	const id = "00000000-1111-2222-3333-444444444444"
	tk.Write(t, path, `{"type":"session_meta","payload":{"id":"`+id+`","model_provider":"test"}}
{"type":"event_msg","timestamp":"2026-12-01T00:00:01Z","payload":{"type":"task_started"}}
{"type":"turn_context","timestamp":"2026-12-01T00:00:02Z","payload":{"model":"m1","effort":"high","service_tier":"priority","extra":"HIDDEN"}}
{"type":"response_item","payload":{"type":"message","model":"m2","content":[{"text":"HIDDEN"}]}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":9000},"last_token_usage":{"input_tokens":17,"cached_input_tokens":3,"output_tokens":7,"reasoning_output_tokens":5,"total_tokens":24}}}}
{"type":"event_msg","timestamp":"2026-12-01T00:00:05Z","payload":{"type":"task_com`)
	var scan RolloutMetrics
	tk.Equal(t, len(scan.Scan(home)), 0)
	appendLine := func(line string) {
		f, e := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
		tk.Must(t, e)
		_, e = f.WriteString(line)
		tk.Must(t, e)
		tk.Must(t, f.Close())
	}
	appendLine("plete\"}}\n")
	rows := scan.Scan(home)
	tk.Equal(t, len(rows), 1)
	row := rows[0]
	tk.Equal(t, row.Session, id)
	tk.Equal(t, row.Mismatch(), true)
	tk.Equal(t, row.Provider, "test")
	tk.Equal(t, row.Tier, "priority")
	tk.Equal(t, *row.Duration, int64(4000))
	tk.Equal(t, *row.Completed, true)
	tk.Equal(t, []int64{*row.Input, *row.Cached, *row.Output, *row.Reasoning, *row.Total}, []int64{17, 3, 7, 5, 24})
	raw, e := json.Marshal(row)
	tk.Must(t, e)
	tk.Equal(t, strings.Contains(string(raw), "HIDDEN"), false)
	tk.Equal(t, len(scan.Scan(home)), 0)
	appendLine(strings.Repeat("x", 300<<10) + "\n" + `{"type":"event_msg","timestamp":"2026-12-01T01:00:05Z","payload":{"type":"turn_aborted"}}
`)
	rows = scan.Scan(home)
	tk.Equal(t, len(rows), 1)
	tk.Equal(t, *rows[0].Completed, false)
	if rows[0].Reasoning != nil || rows[0].Observed != "" {
		t.Fatal("turn fields leaked")
	}
	tk.Write(t, path, `{"type":"event_msg","timestamp":"2026-12-01T02:00:05Z","payload":{"type":"task_complete"}}
`)
	tk.Equal(t, len(scan.Scan(home)), 1)
}
