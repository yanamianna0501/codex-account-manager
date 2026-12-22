package dispatch_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yanamianna0501/codex-account-manager/internal/dispatch"
	tk "github.com/yanamianna0501/codex-account-manager/internal/testkit"
)

func TestAttemptTelemetry(t *testing.T) {
	s := dispatch.New(tk.Home(t))
	tk.Equal(t, len(s.Telemetry()), 0)
	dir := filepath.Join(s.P.Cache, "logs")
	tk.Must(t, os.MkdirAll(dir, 0700))
	write := func(name, data string) { tk.Write(t, filepath.Join(dir, name+".json"), data) }
	const base = `"kind":"attempt_telemetry","timestamp":"2026-01-01T00:00:00Z","slot":"acc1"`
	write("telemetry_unknown", `{"schema_version":2,`+base+`}`)
	write("telemetry_empty", `{"schema_version":1,`+base+`}`)
	write("telemetry_ok", `{"schema_version":1,`+base+`,"attempt_id":"HIDDEN","outcome":"ok","requested_model":"fake","observed_model":"other","requested_effort":"high","observed_effort":"low","model_mismatch":true,"fallback_detected":true,"reasoning_tokens":0,"output_tokens":14,"ttft_ms":33,"duration_ms":400,"provider":"<HIDDEN>","classification":"HIDDEN invalid","extra":"HIDDEN"}`)
	write("telemetry_broken", "{")
	write("telemetry_big", strings.Repeat(" ", 65536)+`{"schema_version":1,`+base+`}`)
	write("fail_one", `{"schema_version":1,"created_at":1700000000,"final_exit_code":1,"attempts":[{"slot":"acc3","classification":"soft_quota","http_status":429,"retry_count":3,"duration_sec":1.25,"reason":"HIDDEN"}]}`)
	rows := s.Telemetry()
	tk.Equal(t, len(rows), 3)
	for _, r := range rows {
		switch {
		case r.Source == "failure":
			tk.Equal(t, r.HTTP, 429)
			tk.Equal(t, r.Class, "soft_quota")
			tk.Equal(t, r.Retries, 3)
			tk.Equal(t, *r.Duration, int64(1250))
		case r.Outcome == "ok":
			tk.Equal(t, r.Mismatch(), true)
			tk.Equal(t, r.Fallback, true)
			tk.Equal(t, *r.TTFT, int64(33))
			tk.Equal(t, *r.Reasoning, int64(0))
		default:
			if r.Reasoning != nil || r.Mismatch() {
				t.Fatal("missing values treated as evidence")
			}
		}
	}
	b, e := json.Marshal(rows)
	tk.Must(t, e)
	tk.Equal(t, strings.Contains(string(b), "HIDDEN"), false)
}
