package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/metrics"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	tk "github.com/yanamianna0501/codex-account-manager/internal/testkit"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

func TestPelicanEffortSettings(t *testing.T) {
	s := fixture(t)
	load := func() any {
		t.Helper()
		cfg, err := s.DegradationSettings(nil)
		tk.Must(t, err)
		return cfg["pelican_effort"]
	}
	tk.Equal(t, load(), "medium")
	path := filepath.Join(s.P.Manager, "degradation_settings.json")
	tk.Write(t, path, `{"daily_budget":12,"timeout_sec":180,"auto_probe_enabled":false}`)
	tk.Equal(t, load(), "medium")
	for _, effort := range []string{"low", "medium", "high", "xhigh", "max", ""} {
		_, err := s.DegradationSettings(M{"pelican_effort": effort})
		tk.Must(t, err)
		tk.Equal(t, load(), effort)
	}
}

func TestDiagnosticEvidence(t *testing.T) {
	cfg := defaultDegradation()
	status := func(rows ...degradationRecord) any { return wire.Obj(diagnose(rows, cfg, false)["summary"])["status"] }
	turn := func(count int64) degradationRecord {
		return degradationRecord{Observation: metrics.Observation{Model: "m", Effort: "high", Usage: metrics.Usage{Reasoning: &count}}, Source: "rollout", Version: "v1"}
	}
	a, b := turn(100), turn(5)
	tk.Equal(t, status(a, b), "insufficient")
	tk.Equal(t, status(b, a, a, a, a), "insufficient")
	tk.Equal(t, status(b, a, a, a, a, a), "suspect")
	for _, change := range []func(*degradationRecord){
		func(x *degradationRecord) { x.Scope = "other" }, func(x *degradationRecord) { x.Model = "other" }, func(x *degradationRecord) { x.Provider = "other" },
		func(x *degradationRecord) { x.Effort = "low" }, func(x *degradationRecord) { x.Version = "other" },
	} {
		c := b
		change(&c)
		tk.Equal(t, status(c, a, a, a, a, a), "insufficient")
	}
	a.Observed = "m"
	tk.Equal(t, status(a, a, a, a, a), "normal")
	a.Observed = "other"
	tk.Equal(t, status(a), "suspect")
	tk.Equal(t, status(a, a), "high_risk")
	a.Observed = ""
	a.ObservedEffort = "low"
	a.Evidence = "response"
	tk.Equal(t, status(a), "high_risk")
	a = turn(100)
	a.Fallback = true
	tk.Equal(t, status(a), "suspect")
	a = turn(100)
	a.HTTP = 429
	tk.Equal(t, status(a, a), "suspect")
	b.HTTP = 429
	tk.Equal(t, status(b, a, a, a, a, a), "high_risk")
	pass := false
	f := degradationRecord{Source: "canary", Pass: &pass}
	tk.Equal(t, status(f), "insufficient")
	tk.Equal(t, status(f, f), "suspect")
}

func TestDegradationScopeAndReplay(t *testing.T) {
	s := fixture(t)
	for _, dir := range []string{s.P.Manager, filepath.Join(s.P.Cache, "logs"), filepath.Join(s.P.Slot("acc2"), "sessions")} {
		tk.Must(t, os.MkdirAll(dir, 0700))
	}
	id := paths.Key(s.P.Slot("acc2"))
	index := func(slot, ref string) {
		b, e := json.Marshal(slotIndexFile{SchemaVersion: 1, Slots: map[string]slotIndexEntry{slot: {AccountRef: ref}}})
		tk.Must(t, e)
		tk.Write(t, filepath.Join(s.P.Manager, "slot_account_names.json"), string(b))
	}
	const ref = "1111111111111111"
	index("acc2", ref)
	now := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	tk.Write(t, filepath.Join(s.P.Slot("acc2"), "sessions", "rollout-test.jsonl"), `{"type":"session_meta","payload":{"id":"00000000-1111-2222-3333-444444444444"}}
{"type":"turn_context","timestamp":"`+now+`","payload":{"model":"a"}}
{"type":"response_item","payload":{"type":"message","model":"b","extra":"HIDDEN"}}
{"type":"event_msg","timestamp":"`+now+`","payload":{"type":"task_complete"}}
`)
	tk.Write(t, filepath.Join(s.P.Cache, "logs", "telemetry_synthetic.json"), `{"schema_version":1,"kind":"attempt_telemetry","slot":"acc2","identity":"`+id+`","account_ref":"`+ref+`","timestamp":"`+now+`","fallback_detected":true}`)
	check := func(slot string, n int) {
		d, e := s.Degradation(slot)
		tk.Must(t, e)
		tk.Equal(t, wire.Obj(d["summary"])["sample_count"], n)
	}
	check("acc2", 2)
	check("acc2", 2)
	tag := M{"slot": "acc2", "accountRef": ref, "id": "00000000-1111-2222-3333-444444444444"}
	s.tagSessionAnomalies([]M{tag})
	tk.Equal(t, tag["degradation"], "suspect")
	tk.Must(t, os.Rename(s.P.Slot("acc2"), s.P.Slot("renamed")))
	index("renamed", ref)
	check("renamed", 2)
	index("renamed", "2222222222222222")
	check("renamed", 0)
	s.scans = nil
	check("renamed", 0)
	tk.Must(t, os.Mkdir(s.P.Slot("acc2"), 0700))
	index("acc2", ref)
	check("acc2", 0)
	raw := tk.Text(t, filepath.Join(s.P.Manager, "degradation_history.json"))
	if strings.Contains(raw, "HIDDEN") || strings.Contains(raw, ref) {
		t.Fatal("stored unprojected field")
	}
}

func TestPassiveOverviewWithoutRoutingChanges(t *testing.T) {
	s := fixture(t)
	file := filepath.Join(s.P.Manager, "degradation_history.json")
	before, e := s.RoutingState()
	tk.Must(t, e)
	tk.Equal(t, paths.Exists(file), false)
	tk.Must(t, os.MkdirAll(filepath.Join(s.P.Cache, "logs"), 0700))
	tk.Write(t, filepath.Join(s.P.Cache, "logs", "telemetry_1.json"), `{"schema_version":1,"kind":"attempt_telemetry","timestamp":"`+time.Now().UTC().Format(time.RFC3339Nano)+`","slot":"acc1","effort_mismatch":true}`)
	overview, e := s.Overview(false, "acc1", false)
	tk.Must(t, e)
	tk.Equal(t, wire.Obj(overview["degradation"])["status"], "suspect")
	after, e := s.RoutingState()
	tk.Must(t, e)
	tk.Equal(t, before["routingVersion"], after["routingVersion"])
	for _, item := range after["slots"].([]M) {
		if item["degradation"] != nil {
			t.Fatal("poll included degradation")
		}
	}
}

func TestDiagnosticRetentionAndMalformedCache(t *testing.T) {
	s := fixture(t)
	var rows []degradationRecord
	now := time.Now().UnixMilli()
	for i := range 180 {
		rows = append(rows, degradationRecord{Observation: metrics.Observation{At: now - int64(i)}, ID: wire.Hash(paths.Random()), Scope: wire.Hash("physical"), Source: "rollout", Version: "passive-v1"})
	}
	h := degradationHistory{}
	h.add(rows)
	tk.Equal(t, len(h.Records), 128)
	tk.Equal(t, h.Records[127].At, now-127)
	tk.Equal(t, h.add(rows[:3]), false)
	path := filepath.Join(s.P.Manager, "degradation_history.json")
	tk.Must(t, paths.Private(s.P.Manager))
	tk.Write(t, path, "{}")
	_, e := s.Degradation("acc1")
	tk.Code(t, e, 409)
	tk.Equal(t, tk.Text(t, path), "{}")
}
