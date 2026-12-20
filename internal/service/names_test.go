package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	tk "github.com/yanamianna0501/codex-account-manager/internal/testkit"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

func TestLegacyAccountNameRemainsVerbatim(t *testing.T) {
	s := fixture(t)
	for _, slot := range []string{"acc1", "acc2", "acc3"} {
		tk.Empty(t, filepath.Join(s.P.Slot(slot), "auth.json"), 0)
	}
	s.probe = func(string, float64) M { return M{"loggedIn": true, "accountId": "legacy-id"} }
	key := wire.Hash("legacy-id")
	file := filepath.Join(s.P.ManagerConfig(), "account_names.json")
	tk.Must(t, paths.Private(s.P.ManagerConfig()))
	raw, err := json.Marshal(map[string]string{key: "旧槽位名"})
	tk.Must(t, err)
	tk.Write(t, file, string(raw)+"\n")
	data, err := s.Overview(true, "acc2", false)
	tk.Must(t, err)
	tk.Equal(t, data["accountName"], "旧槽位名")
	tk.Equal(t, tk.Text(t, file), string(raw)+"\n")
}

func TestAccountNamesFollowLogin(t *testing.T) {
	s := fixture(t)
	for _, slot := range []string{"acc1", "acc2", "acc3"} {
		tk.Empty(t, filepath.Join(s.P.Slot(slot), "auth.json"), 0)
	}
	ids := map[string]string{"acc1": "private-A", "acc2": "private-B", "acc3": "private-C"}
	s.probe = func(slot string, _ float64) M {
		d := live(2, 3)
		d["accountId"] = ids[slot]
		return d
	}
	check := func(s *Service, want map[string]string) map[string]string {
		t.Helper()
		data, err := s.Overview(false, "", false)
		tk.Must(t, err)
		tk.Equal(t, data["nameWarning"], nil)
		got, refs := map[string]string{}, map[string]string{}
		for _, item := range data["slots"].([]M) {
			slot := wire.Str(item["slot"])
			got[slot] = wire.Str(item["accountName"])
			refs[slot] = wire.Str(item["accountRef"])
			tk.Equal(t, item["home"], s.P.Slot(slot))
			tk.Equal(t, item["canonical"], slot)
		}
		tk.Equal(t, got, want)
		return refs
	}
	refs := check(s, map[string]string{"acc1": "", "acc2": "", "acc3": ""})
	tk.Equal(t, paths.Exists(filepath.Join(s.P.ManagerConfig(), "account_names.json")), false)
	_, err := s.SetAccountName("acc2", refs["acc2"], "  工作号  ")
	tk.Must(t, err)
	swap := func(slot string) {
		t.Helper()
		_, err := s.Activate(slot, "swap", false)
		tk.Must(t, err)
		ids["acc1"], ids[slot] = ids[slot], ids["acc1"]
	}
	swap("acc2")
	// The old editor cannot rename the incoming account on a reused slot.
	_, err = s.SetAccountName("acc2", refs["acc2"], "错位")
	tk.Code(t, err, 409)
	after := check(s, map[string]string{"acc1": "工作号", "acc2": "", "acc3": ""})
	tk.Equal(t, after["acc1"], refs["acc2"])
	swap("acc3")
	check(s, map[string]string{"acc1": "", "acc2": "", "acc3": "工作号"})
	_, err = s.Activate("acc3", "copy", false)
	tk.Must(t, err)
	ids["acc1"] = ids["acc3"]
	_, err = s.SetAccountName("acc1", refs["acc2"], "两端共用")
	tk.Must(t, err)
	check(s, map[string]string{"acc1": "两端共用", "acc2": "", "acc3": "两端共用"})
	_, err = s.Rename("acc3", "work")
	tk.Must(t, err)
	ids["work"] = ids["acc3"]
	file := filepath.Join(s.P.ManagerConfig(), "account_names.json")
	tk.Mode(t, file, 0600)
	before := tk.Text(t, file)
	tk.Equal(t, strings.Contains(before, "private-"), false)
	again := New(s.P)
	defer again.Close()
	again.probe = s.probe
	check(again, map[string]string{"acc1": "两端共用", "acc2": "", "work": "两端共用"})
	tk.Equal(t, tk.Text(t, file), before)
}

func TestAccountNamesUnavailableOrCorrupt(t *testing.T) {
	s := fixture(t)
	s.probe = func(string, float64) M {
		return M{"loggedIn": false, "accountId": "stale", "accountRef": "ignored", "accountName": "ignored"}
	}
	data, err := s.Overview(true, "acc2", false)
	tk.Must(t, err)
	tk.Equal(t, data["accountName"], nil)
	tk.Equal(t, data["accountRef"], nil)
	file := filepath.Join(s.P.ManagerConfig(), "account_names.json")
	tk.Equal(t, paths.Exists(file), false)
	s.probe = func(string, float64) M {
		return M{"loggedIn": true, "account": M{"email": "user@example.invalid", "workspaceName": "Secret Team"}}
	}
	tk.Must(t, paths.Private(s.P.ManagerConfig()))
	tk.Write(t, file, "{")
	overview, err := s.Overview(true, "", false)
	tk.Must(t, err)
	tk.Equal(t, overview["nameWarning"] != nil, true)
	ref := wire.Hash("email:user@example.invalid|Secret Team")[:16]
	_, err = s.SetAccountName("acc2", ref, "新名称")
	tk.Code(t, err, 409)
	tk.Equal(t, tk.Text(t, file), "{")
	tk.Must(t, os.Remove(file))
	outside := filepath.Join(s.P.Home, "outside")
	tk.Write(t, outside, "{}")
	tk.Link(t, outside, file)
	_, err = s.SetAccountName("acc2", ref, "新名称")
	tk.Code(t, err, 403)
	tk.Equal(t, tk.Text(t, outside), "{}")
}
