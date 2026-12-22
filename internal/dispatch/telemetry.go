package dispatch

import (
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/metrics"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

// Binding fields are for correlation only. Project only Observation into history.
type AttemptMetric struct {
	ID, Slot, Identity, AccountRef, Source string
	metrics.Observation
}

type attemptFields struct {
	metrics.Observation
	Slot        string   `json:"slot"`
	Identity    string   `json:"identity"`
	AccountRef  string   `json:"account_ref"`
	AttemptID   string   `json:"attempt_id"`
	DurationSec *float64 `json:"duration_sec"`
}

func (v attemptFields) project(at int64, source, id string) (AttemptMetric, bool) {
	if !paths.Valid(v.Slot) || at <= 0 || len(v.Identity) > 128 || len(v.AccountRef) > 128 {
		return AttemptMetric{}, false
	}
	if v.AttemptID != "" {
		id = "attempt:" + v.AttemptID
	}
	row := AttemptMetric{Slot: v.Slot, Identity: v.Identity, AccountRef: v.AccountRef, ID: wire.Hash(id), Source: source, Observation: v.Observation}
	row.At = at
	row.Session = ""
	if source == "failure" {
		// Legacy attempts are diagnostic summaries, never evidence of model changes.
		row.Observation = metrics.Observation{At: at, Outcome: "failed", Mode: v.Mode, Class: v.Class, HTTP: v.HTTP, Retries: v.Retries, Duration: v.Duration}
		if d := v.DurationSec; d != nil && *d >= 0 && *d <= 86400 {
			ms := int64(1000 * *d)
			row.Duration = &ms
		}
	}
	row.Clean()
	return row, true
}

func (s State) Telemetry() []AttemptMetric {
	dir := filepath.Join(s.P.Cache, "logs")
	names, _ := paths.DirNames(dir, 8192)
	var files []os.FileInfo
	for _, name := range names {
		if (!strings.HasPrefix(name, "telemetry_") && !strings.HasPrefix(name, "fail_")) || !strings.HasSuffix(name, ".json") {
			continue
		}
		info, err := os.Lstat(filepath.Join(dir, name))
		if err == nil && info.Mode().IsRegular() && info.Size() <= maxSidecar {
			files = append(files, info)
		}
	}
	slices.SortFunc(files, func(a, b os.FileInfo) int {
		if n := b.ModTime().Compare(a.ModTime()); n != 0 {
			return n
		}
		return cmp.Compare(b.Name(), a.Name())
	})
	var rows []AttemptMetric
	for _, f := range files[:min(128, len(files))] {
		raw, err := sidecarBytes(filepath.Join(dir, f.Name()))
		if err != nil {
			continue
		}
		if strings.HasPrefix(f.Name(), "telemetry_") {
			var data struct {
				attemptFields
				Schema    int       `json:"schema_version"`
				Kind      string    `json:"kind"`
				Timestamp time.Time `json:"timestamp"`
			}
			if json.Unmarshal(raw, &data) != nil || data.Schema != 1 || data.Kind != "attempt_telemetry" {
				continue
			}
			if a, ok := data.project(data.Timestamp.UnixMilli(), "dispatch", f.Name()); ok {
				rows = append(rows, a)
			}
			continue
		}
		var failure struct {
			Schema   int             `json:"schema_version"`
			Created  json.RawMessage `json:"created_at"`
			Attempts []attemptFields `json:"attempts"`
		}
		if json.Unmarshal(raw, &failure) != nil || failure.Schema != 1 {
			continue
		}
		at := f.ModTime().UnixMilli()
		var t time.Time
		var n float64
		if json.Unmarshal(failure.Created, &t) == nil && !t.IsZero() {
			at = t.UnixMilli()
		} else if json.Unmarshal(failure.Created, &n) == nil && n > 0 && n < 1e11 {
			at = int64(n * 1000)
		}
		for i, item := range failure.Attempts[:min(16, len(failure.Attempts))] {
			if a, ok := item.project(at, "failure", f.Name()+":"+strconv.Itoa(i)); ok {
				a.Retries = max(a.Retries, i)
				rows = append(rows, a)
			}
		}
	}
	return rows
}
