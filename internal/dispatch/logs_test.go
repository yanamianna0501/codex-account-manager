package dispatch_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/dispatch"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	. "github.com/yanamianna0501/codex-account-manager/internal/testkit"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

const failure = `{"schema_version":1,"created_at":"2026-12-20T10:12:00Z","final_exit_code":9,
 "stderr":"private","attempts":[{"slot":"acc2","mode":"exec","reason":"limit","scope":"account","classification":"soft_quota","http_status":429,"duration_sec":2.5,"stdout":"private"}]}`

func TestDispatchLogsReadOnly(t *testing.T) {
	s := dispatch.New(Home(t))
	dir := filepath.Join(s.P.Cache, "logs")
	Equal(t, s.DispatchLogsReport(), M{"logs": []M{}, "cooldowns": []M{}, "warning": nil})
	Equal(t, paths.Exists(dir), false)
	Must(t, os.MkdirAll(dir, 0700))
	Must(t, os.MkdirAll(s.Cooldowns, 0700))
	Write(t, filepath.Join(dir, "fail_good.json"), failure)
	Write(t, filepath.Join(dir, "fail_raw.log"), failure)
	Write(t, filepath.Join(dir, "unrelated.json"), failure)
	Link(t, filepath.Join(dir, "fail_raw.log"), filepath.Join(dir, "fail_link.json"))
	Must(t, os.Mkdir(filepath.Join(dir, "fail_dir.json"), 0700))
	Write(t, filepath.Join(dir, "fail_bad.json"), strings.Replace(failure, "version\":1", "version\":2", 1))
	Write(t, filepath.Join(dir, "fail_large.json"), failure+strings.Repeat(" ", 64<<10))
	id := paths.Key(s.P.Slot("acc2"))
	cd := fmt.Sprintf(`{"schema_version":2,"identity":%q,"slot":"acc2","until":%d,"recorded_ns":1782197001123456789,"category":"hard_auth","scope":"account","reason":"refresh_failed"}`, id, time.Now().Unix()+900)
	path := filepath.Join(s.Cooldowns, id+".json")
	Write(t, path, cd)
	expired := filepath.Join(s.Cooldowns, "expired.json")
	Write(t, expired, `{"schema_version":2,"slot":"acc1","until":1}`)
	Link(t, path, filepath.Join(s.Cooldowns, "link.json"))
	report := s.DispatchLogsReport()
	Equal(t, report["warning"] != nil, true)
	Equal(t, len(report["logs"].([]M)), 1)
	row := report["logs"].([]M)[0]["attempts"].([]M)[0]
	Equal(t, wire.Num(row["http_status"]), 429.0)
	Equal(t, wire.Num(row["duration_sec"]), 2.5)
	Equal(t, len(report["cooldowns"].([]M)), 1)
	Equal(t, report["cooldowns"].([]M)[0]["reason"], "refresh_failed")
	raw, err := json.Marshal(report)
	Must(t, err)
	for _, bad := range []string{"private", "stdout", "stderr", "recorded_ns", "1782197001"} {
		Equal(t, strings.Contains(string(raw), bad), false)
	}
	Equal(t, Text(t, path), cd)
	Equal(t, paths.Exists(expired), true)
	Equal(t, paths.Exists(filepath.Join(s.P.Cache, "state.flock")), false)
	data, e := s.Inventory()
	Must(t, e)
	Equal(t, wire.Obj(wire.Obj(data["cooldowns"])["acc2"])["scope"], "account")
}

func TestDispatchLogsNewest(t *testing.T) {
	s := setup(t)
	dir := filepath.Join(s.P.Cache, "logs")
	Must(t, os.Mkdir(dir, 0700))
	for i := range 55 {
		path := filepath.Join(dir, fmt.Sprintf("fail_%d.json", 55-i))
		Write(t, path, fmt.Sprintf(`{"schema_version":1,"attempts":[],"final_exit_code":%d}`, i))
		at := time.Unix(1700000000+int64(i), 0)
		Must(t, os.Chtimes(path, at, at))
	}
	logs := s.DispatchLogsReport()["logs"].([]M)
	Equal(t, len(logs), 50)
	for i, item := range logs {
		Equal(t, wire.Num(item["final_exit_code"]), float64(54-i))
	}
}
