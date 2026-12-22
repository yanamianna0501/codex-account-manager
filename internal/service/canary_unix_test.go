//go:build unix

package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tk "github.com/yanamianna0501/codex-account-manager/internal/testkit"
)

// Use a private PATH with only fake executables. No fallback to an installed CLI.
func TestCanaryCommandIsolation(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PATH", root)
	t.Setenv("EXPECTED_HOME", root)
	bin := filepath.Join(root, "fake-codex")
	for _, name := range []string{bin, filepath.Join(root, "dispatch.sh")} {
		tk.Write(t, name, `#!/bin/sh
set -eu
test "$CODEX_HOME" = "$EXPECTED_HOME"
test "$CODEX_DISABLE_AUTO_LOGS" = 1
test "$PWD" != "$EXPECTED_HOME"
test "$XDG_CACHE_HOME" = "${PWD%/*}/cache"
test ! -e "./.git"
case "$0" in
 */dispatch.sh)
    test "$1 $2 $3 $4 $5 $6 $7 $8" = 'codex --account acc1 --mode ro --ephemeral --no-failover --json'
    shift 8
    if test -n "$EXPECTED_EFFORT"; then
      test "$1" = --effort && test "$2" = "$EXPECTED_EFFORT" || exit 1
      shift 2
    fi
    test "$*" = '--prompt -' ;;
 *) case "$*" in
     'exec --sandbox read-only --skip-git-repo-check --json -c history.persistence="none" -c log_dir='*' -') ;;
     *) exit 1 ;;
    esac
    shift 9
    if test -n "$EXPECTED_EFFORT"; then
      test "$1" = -c && test "$2" = "model_reasoning_effort=\"$EXPECTED_EFFORT\"" || exit 1
      shift 2
    fi
    test "$*" = '-' ;;
esac
while IFS= read -r line; do :; done
printf '%s\n' '{"type":"item.completed","item":{"type":"agent_message","text":"85"}}' '{"type":"turn.completed"}'
`)
		tk.Must(t, os.Chmod(name, 0700))
	}
	for _, mode := range []string{"direct", "dispatch"} {
		for _, effort := range []string{"", "medium", "xhigh"} {
			t.Setenv("EXPECTED_EFFORT", effort)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			result := runCanary(ctx, canaryRequest{"acc1", root, bin, mode, "candy", effort})
			cancel()
			if result.pass == nil || !*result.pass {
				t.Fatalf("isolation or arguments failed in %s with effort %q", mode, effort)
			}
		}
	}
}

func TestPelicanProbeRollout(t *testing.T) {
	const thread = "12345678-1234-1234-1234-123456789abc"
	for _, mode := range []string{"ok", "failure", "timeout", "cancel", "missing", "preexisting", "no-thread"} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			bin := filepath.Join(home, "fake-codex")
			dir := filepath.Join(home, "sessions", "2026", "12", "20")
			tk.Must(t, os.MkdirAll(dir, 0700))
			old := filepath.Join(dir, "rollout-old-"+thread+".jsonl")
			tk.Write(t, old, "UNTOUCHED")
			probe := filepath.Join(dir, "rollout-now-"+thread+".jsonl")
			if mode == "preexisting" {
				tk.Write(t, probe, "UNTOUCHED")
			}
			t.Setenv("RUN_MODE", mode)
			t.Setenv("PATH", home)
			tk.Write(t, bin, `#!/bin/sh
set -eu
while IFS= read -r line; do :; done
if [ "$RUN_MODE" != no-thread ]; then
  printf '%s\n' '{"type":"thread.started","thread_id":"`+thread+`"}'
fi
case "$RUN_MODE" in
  missing|preexisting|no-thread) ;;
  *)
    dir="$CODEX_HOME/sessions/2026/12/20"
    printf '%s\n' '{"type":"session_meta","payload":{"id":"`+thread+`","model_provider":"local"}}' \
       '{"type":"turn_context","payload":{"model":"requested","effort":"low","service_tier":"fast"}}' \
       '{"type":"event_msg","payload":{"type":"token_count","observed_model":"actual","observed_effort":"high","info":{"last_token_usage":{"reasoning_output_tokens":123}}}}' \
       '{"type":"event_msg","timestamp":"2026-12-20T00:00:02Z","payload":{"type":"task_complete"}}' > "$dir/rollout-now-`+thread+`.jsonl"
    printf '%s' 'OTHER' > "$dir/rollout-unrelated.jsonl"
    ;;
esac
case "$RUN_MODE" in
  failure) exit 2 ;;
  timeout|cancel) exec /bin/sleep 10 ;;
esac
printf '%s\n' '{"type":"item.completed","item":{"type":"agent_message","text":"RAW_MARKER<svg><rect/></svg>"}}' '{"type":"turn.completed","usage":{"output_tokens":7},"duration_ms":23}'
`)
			tk.Must(t, os.Chmod(bin, 0700))
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if mode == "cancel" {
				timer := time.AfterFunc(300*time.Millisecond, cancel)
				defer timer.Stop()
			}
			r := runCanary(ctx, canaryRequest{"acc1", home, bin, "direct", "pelican", ""})
			tk.Equal(t, tk.Text(t, old), "UNTOUCHED")
			if mode == "preexisting" {
				tk.Equal(t, tk.Text(t, probe), "UNTOUCHED")
			} else if _, err := os.Lstat(probe); !os.IsNotExist(err) {
				t.Error("rollout leaked")
			}
			switch mode {
			case "failure", "timeout", "cancel", "ok":
				tk.Equal(t, tk.Text(t, filepath.Join(dir, "rollout-unrelated.jsonl")), "OTHER")
				if mode != "ok" {
					if r.pass != nil || r.svg != "" {
						t.Fatal("failed probe returned answer")
					}
					return
				}
				if r.Reasoning == nil || *r.Reasoning != 123 || r.Observed != "actual" || r.ObservedEffort != "high" || r.Tier != "fast" || r.Provider != "local" {
					t.Fatal("missing rollout metrics")
				}
			default:
				if r.Reasoning != nil || r.Observed != "" || r.ObservedEffort != "" {
					t.Fatal("invented metrics")
				}
			}
			if r.Output == nil || *r.Output != 7 || r.Duration == nil || *r.Duration != 23 || r.Session != "" || r.thread != "" {
				t.Fatal("stdout fallback or privacy failed")
			}
		})
	}
}

func TestCialloProbe(t *testing.T) {
	const thread = "12345678-1234-1234-1234-123456789abc"
	for _, mode := range []string{"direct", "dispatch"} {
		t.Run(mode, func(t *testing.T) {
			s := fixture(t)
			bin := t.TempDir()
			t.Setenv("PATH", bin)
			s.P.Bin = filepath.Join(bin, "fake-codex")
			executable := s.P.Bin
			if mode == "dispatch" {
				executable = filepath.Join(bin, "dispatch.sh")
			}
			dir := filepath.Join(s.P.Slot("acc1"), "sessions")
			tk.Must(t, os.MkdirAll(dir, 0700))
			probe := filepath.Join(dir, "rollout-test-"+thread+".jsonl")
			t.Setenv("PROBE_FILE", probe)
			tk.Write(t, executable, `#!/bin/sh
set -eu
read -r task
test "$task" = Ciallo
reply=PRIVATE_MARKER
if test "$1" = exec; then
  reply='PRIVATE_MARKER(∠・ω< )⌒☆'
  printf '%s\n' '{"type":"thread.started","thread_id":"`+thread+`"}'
  printf '%s\n' '{"type":"session_meta","payload":{"id":"`+thread+`"}}' \
    '{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"reasoning_output_tokens":123}}}}' > "$PROBE_FILE"
fi
printf '{"type":"item.completed","item":{"type":"agent_message","text":"%s"}}\n' "$reply"
printf '%s\n' '{"type":"turn.completed"}'
`)
			tk.Must(t, os.Chmod(executable, 0700))
			job, err := s.StartCanary("acc1", M{"task": "ciallo", "mode": mode})
			tk.Must(t, err)
			result := awaitCanary(t, s, job)["results"].([]M)[0]
			tk.Equal(t, result["status"], "completed")
			r := result["records"].([]degradationRecord)[0]
			want := mode == "direct"
			if r.Pass == nil || *r.Pass != want {
				t.Fatal("incorrect Ciallo pass")
			}
			if want && (r.Reasoning == nil || *r.Reasoning != 123) {
				t.Fatal("missing rollout metrics")
			}
			if _, err := os.Lstat(probe); !os.IsNotExist(err) {
				t.Fatal("rollout leaked")
			}
			history := tk.Text(t, filepath.Join(s.P.Manager, "degradation_history.json"))
			if strings.Contains(history, "PRIVATE_MARKER") || strings.Contains(history, "∠") {
				t.Fatal("reply leaked into history")
			}
			if !want {
				detail, err := s.Degradation("acc1")
				tk.Must(t, err)
				summary := detail["summary"].(M)
				tk.Equal(t, summary["status"], "insufficient")
				if !strings.Contains(summary["reason_summary"].(string), "鹈鹕测试复核") {
					t.Fatal("missing review hint")
				}
			}
		})
	}
}
