package switchstate_test

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/switchstate"
	. "github.com/yanamianna0501/codex-account-manager/internal/testkit"
)

func TestCrashFencesRollbackAndWarnings(t *testing.T) {
	p := Home(t)
	s := switchstate.Store{P: p}
	for _, stage := range []string{"started", "primary_replaced", "rolled_back", "failed"} {
		tx, e := s.Begin("acc2", "swap")
		Must(t, e)
		Must(t, tx.Record(stage, ""))
		cutoffs, warning, e := s.Snapshot()
		Must(t, e)
		if stage == "started" || stage == "primary_replaced" {
			for _, k := range []string{"acc1", "acc2"} {
				Equal(t, math.IsInf(cutoffs[k], 1), true)
			}
		}
		Equal(t, cutoffs["acc3"], float64(0))
		want := "未完成"
		if stage == "rolled_back" {
			want = "回滚"
		}
		Equal(t, strings.Contains(warning.(string), want), true)
		Must(t, os.Remove(filepath.Join(p.Manager, "switch_journal.json")))
	}
}

func TestJournalRetentionCopyAndMetadata(t *testing.T) {
	p := Home(t)
	s := switchstate.Store{P: p}
	for range 21 {
		tx, e := s.Begin("acc2", "copy")
		Must(t, e)
		for _, stage := range []string{"started", "primary_replaced", "completed"} {
			Must(t, tx.Record(stage, "backup"))
		}
	}
	file := filepath.Join(p.Manager, "switch_journal.json")
	Mode(t, file, 0600)
	Mode(t, p.Manager, 0700)
	var entries []M
	Must(t, json.Unmarshal([]byte(Text(t, file)), &entries))
	Equal(t, len(entries), 20)
	seen := map[any]bool{}
	for _, m := range entries {
		Equal(t, len(m), 8)
		Equal(t, m["stage"], "completed")
		Equal(t, m["error"], nil)
		seen[m["id"]] = true
	}
	Equal(t, len(seen), 20)
	cutoffs, w, e := s.Snapshot()
	Must(t, e)
	Equal(t, w, nil)
	Equal(t, len(cutoffs), 1)
	Equal(t, cutoffs["acc1"] > 0, true)
}

func TestInvalidMetadataAndUnsafeLinks(t *testing.T) {
	p := Home(t)
	s := switchstate.Store{P: p}
	Must(t, paths.Private(p.Manager))
	target := filepath.Join(p.Home, "outside")
	Write(t, target, "{}")
	for _, file := range []string{"slot_meta.json", "switch_journal.json"} {
		path := filepath.Join(p.Manager, file)
		Write(t, path, `{"acc2":{"authSwitchedAt":true}}`)
		_, _, e := s.Snapshot()
		Code(t, e, 400)
		Must(t, os.Remove(path))
		Must(t, os.Link(target, path))
		_, e = s.Begin("acc2", "swap")
		Code(t, e, 403)
		Must(t, os.Remove(path))
		Link(t, target, path)
		_, e = s.Begin("acc2", "swap")
		Code(t, e, 403)
		Must(t, os.Remove(path))
	}
	Equal(t, Text(t, target), "{}")
}
