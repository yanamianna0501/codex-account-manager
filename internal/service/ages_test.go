package service

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	tk "github.com/yanamianna0501/codex-account-manager/internal/testkit"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

func ageFile(s *Service) string {
	return filepath.Join(s.P.ManagerConfig(), "account_ages.json")
}

func ageRecords(t *testing.T, s *Service) map[string]ageRecord {
	t.Helper()
	var records map[string]ageRecord
	tk.Must(t, json.Unmarshal([]byte(tk.Text(t, ageFile(s))), &records))
	return records
}

func slotAge(t *testing.T, s *Service, slot string) M {
	t.Helper()
	data, e := s.Overview(true, slot, false)
	tk.Must(t, e)
	return wire.Obj(data["accountAge"])
}

func TestAgeCalendarAndSources(t *testing.T) {
	zone, e := time.LoadLocation("America/New_York")
	tk.Must(t, e)
	now := time.Date(2024, 3, 11, 0, 1, 0, 0, zone)
	yesterday := now.Add(-2 * time.Minute).Unix()
	r := ageRecord{FirstSeenAt: yesterday}
	check := func(source string, days int, estimated bool) {
		t.Helper()
		age := r.view(now)
		tk.Equal(t, age["days"], days)
		tk.Equal(t, age["estimated"], estimated)
		tk.Equal(t, age["source"], source)
		tk.Equal(t, age["canEdit"], true)
		tk.Equal(t, age["firstSeenAt"], yesterday)
	}
	check("firstSeen", 1, true)
	r.LoggedInAt = now.Unix()
	check("firstSeen", 1, true)
	r.LoggedInAt = yesterday
	check("login", 1, false)
	r.EarliestSessionDate = "2024-03-09"
	check("session", 2, true)
	r.EarliestUsageDate = "2024-02-29"
	check("usage", 11, true)
	r.ManualStartDate = "2024-03-11"
	check("manual", 0, false)
	r.ManualStartDate = ""
	check("usage", 11, true)
}

func TestAgePersistenceIdentityAndUsage(t *testing.T) {
	s := fixture(t)
	tk.Equal(t, ageFile(s), filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "codex-account-manager", "account_ages.json"))
	t.Setenv("XDG_CONFIG_HOME", t.TempDir()) // The instance retains its original resolved root.
	data := live(10, 30)
	data["account"] = M{"email": "  Personal@Example.invalid ", "workspaceName": "Secret Team"}
	usage := M{"dailyUsageBuckets": []any{
		M{"startDate": "2020-01-01", "tokens": 0}, M{"startDate": "2021-01-01", "tokens": -1},
		M{"startDate": "2021-02-29", "tokens": 99}, M{"startDate": "2021-02-10"},
		M{"startDate": "2024-03-01", "tokens": 100}, M{"startDate": "2024-02-29", "tokens": json.Number("1")},
	}}
	data["usage"] = usage
	s.probe = func(string, float64) M { return data }
	before := time.Now().Unix()
	age := slotAge(t, s, "acc2")
	tk.Equal(t, age["startDate"], "2024-02-29")
	tk.Equal(t, age["source"], "usage")
	tk.Mode(t, s.P.ManagerConfig(), 0700)
	tk.Mode(t, ageFile(s), 0600)
	tk.Equal(t, paths.Exists(filepath.Join(s.P.Manager, "account_ages.json")), false)
	raw := tk.Text(t, ageFile(s))
	for _, pii := range []string{"personal", "example.invalid", "secret team"} {
		tk.Equal(t, strings.Contains(strings.ToLower(raw), pii), false)
	}
	key := wire.Hash("email:personal@example.invalid|Secret Team")
	record := ageRecords(t, s)[key]
	tk.Equal(t, record.FirstSeenAt >= before && record.UpdatedAt >= before, true)
	tk.Equal(t, record.EarliestUsageDate, "2024-02-29")
	usage["dailyUsageBuckets"] = []M{{"startDate": "2024-05-02", "tokens": 1}}
	tk.Equal(t, slotAge(t, s, "acc2"), age)
	tk.Equal(t, tk.Text(t, ageFile(s)), raw)
	_, e := s.SetAccountAge("acc2", "2024-06-01")
	tk.Must(t, e)
	usage["dailyUsageBuckets"] = []M{{"startDate": "2022-01-01", "tokens": 1}}
	tk.Equal(t, slotAge(t, s, "acc2")["source"], "manual")
	age, e = s.SetAccountAge("acc2", "")
	tk.Must(t, e)
	tk.Equal(t, age["startDate"], "2022-01-01")
	tk.Equal(t, age["firstSeenAt"], record.FirstSeenAt)
	data["accountId"] = " private-account-id "
	slotAge(t, s, "acc1")
	tk.Equal(t, ageRecords(t, s)[wire.Hash("private-account-id")].EarliestUsageDate, "2022-01-01")
	tk.Equal(t, strings.Contains(tk.Text(t, ageFile(s)), "private-account-id"), false)
}

func TestAgeRequiresLiveObservation(t *testing.T) {
	s := fixture(t)
	var probe M
	s.probe = func(string, float64) M { return probe }
	for _, input := range []M{
		{"loggedIn": false, "accountId": "known"},
		{"loggedIn": true, "accountId": "known", "warning": "deactivated"},
		{"loggedIn": true, "accountId": "known", "source": "rollout_cache", "snapshotTimestamp": wire.Now()},
		{"loggedIn": true, "stale": true, "accountId": "known", "source": "rpc", "rateLimits": live(1, 1)["rateLimits"]},
		live(10, 10),
	} {
		probe = input
		tk.Equal(t, slotAge(t, s, "acc1") == nil, true)
		tk.Equal(t, paths.Exists(ageFile(s)), false)
	}
	probe = live(1, 2)
	probe["accountId"] = "known"
	age := slotAge(t, s, "acc1")
	tk.Equal(t, age["source"], "firstSeen")
	probe = M{"warning": "offline"}
	tk.Equal(t, slotAge(t, s, "acc1"), age)
	s.Invalidate("acc1")
	probe = M{"loggedIn": true, "accountId": "known", "warning": "deactivated"}
	tk.Equal(t, slotAge(t, s, "acc1"), age)
	edited, e := s.SetAccountAge("acc1", "2021-01-01")
	tk.Must(t, e)
	tk.Equal(t, edited["source"], "manual")
	probe["loggedIn"] = false
	tk.Equal(t, slotAge(t, s, "acc1") == nil, true)
	_, e = s.SetAccountAge("acc1", "")
	tk.Code(t, e, 409)
}

func TestAgeSessionBoundaries(t *testing.T) {
	s := fixture(t)
	home := s.P.Slot("acc2")
	leaf := func(date string, populated bool) {
		dir := filepath.Join(home, "sessions", date)
		tk.Must(t, os.MkdirAll(dir, 0700))
		if populated {
			tk.Write(t, filepath.Join(dir, "entry"), "")
		}
	}
	for _, day := range []string{"2023/1/01", "2023/02/29", "2024/01/01", "2024/01/02", "2024/01/04", "2024/01/05"} {
		leaf(day, true)
	}
	leaf("2024/01/03", false)
	tk.Link(t, filepath.Join(home, "sessions", "2024"), filepath.Join(home, "sessions", "2022"))
	zone := time.FixedZone("UTC+8", 8*3600)
	now := time.Date(2024, 1, 8, 0, 0, 0, 0, zone)
	tk.Equal(t, sessionDate(home, 0, now), "2024-01-01")
	tk.Equal(t, sessionDate(home, float64(now.AddDate(0, 0, -6).Unix()), now), "2024-01-04")
	tk.Equal(t, sessionDate(home, math.Inf(1), now), "")
	stamp := time.Date(2024, 1, 2, 0, 0, 0, 0, time.Local).Unix()
	tk.Must(t, paths.Private(s.P.Manager))
	tk.Write(t, filepath.Join(s.P.Manager, "slot_meta.json"), fmt.Sprintf(`{"acc2":{"authSwitchedAt":%d}}`, stamp))
	s.probe = func(string, float64) M {
		data := live(1, 2)
		data["accountId"] = "account"
		return data
	}
	age := slotAge(t, s, "acc2")
	tk.Equal(t, age["source"], "session")
	tk.Equal(t, age["startDate"], "2024-01-04")
	leaf("2024/01/03", true)
	tk.Equal(t, slotAge(t, s, "acc2"), age) // Session scan is lazy per history.
	s.Invalidate("acc2")
	tk.Equal(t, slotAge(t, s, "acc2")["startDate"], "2024-01-03")
	alias := s.P.Slot("alias")
	tk.Link(t, home, alias)
	tk.Must(t, s.State.SavePriority([]string{"alias"}, nil))
	s.Invalidate("acc2")
	leaf("2024/01/01", true)
	data, e := s.Overview(true, "acc2", false)
	tk.Must(t, e)
	tk.Equal(t, data["symlink"], true)
	tk.Equal(t, wire.Obj(data["accountAge"])["startDate"], "2024-01-03")
	tk.Equal(t, s.cache["acc2"].history.sessionKey, "")
}

func TestAgeFollowsSwapCopyRenameAndRestart(t *testing.T) {
	s := fixture(t)
	for _, name := range []string{"acc1", "acc2"} {
		tk.Empty(t, filepath.Join(s.P.Slot(name), "auth.json"), 0)
	}
	// Simulate the CLI's account/read responses independently of credential files.
	ids := map[string]string{"acc1": "one", "acc2": "two"}
	s.probe = func(name string, _ float64) M {
		data := live(2, 3)
		data["accountId"] = ids[name]
		return data
	}
	one, e := s.SetAccountAge("acc1", "2023-02-01")
	tk.Must(t, e)
	two, e := s.SetAccountAge("acc2", "2021-01-05")
	tk.Must(t, e)
	_, e = s.Activate("acc2", "swap", false)
	tk.Must(t, e)
	ids["acc1"], ids["acc2"] = "two", "one"
	tk.Equal(t, slotAge(t, s, "acc1"), two)
	tk.Equal(t, slotAge(t, s, "acc2"), one)
	_, e = s.Activate("acc2", "copy", false)
	tk.Must(t, e)
	ids["acc1"] = "one"
	result, e := s.Overview(false, "", false)
	tk.Must(t, e)
	for _, slot := range result["slots"].([]M) {
		if slot["slot"] != "acc3" {
			tk.Equal(t, slot["accountAge"], one)
		}
	}
	_, e = s.Rename("acc2", "work")
	tk.Must(t, e)
	ids["work"] = "one"
	tk.Equal(t, slotAge(t, s, "work"), one)
	s.Close()
	tk.Must(t, os.RemoveAll(s.P.Manager))
	again := New(s.P)
	defer again.Close()
	again.probe = s.probe
	tk.Equal(t, slotAge(t, again, "work"), one)
	tk.Equal(t, slotAge(t, again, "acc1"), one)
	ids["acc1"] = "two"
	tk.Equal(t, slotAge(t, again, "acc1"), two)
}

func TestAgeConcurrentServices(t *testing.T) {
	s := fixture(t)
	other := New(s.P)
	defer other.Close()
	for _, svc := range []*Service{s, other} {
		svc.probe = func(slot string, _ float64) M {
			data := live(1, 1)
			data["accountId"] = slot
			return data
		}
		_, e := svc.Overview(false, "", false)
		tk.Must(t, e)
	}
	var group sync.WaitGroup
	for i := range 12 {
		svc := []*Service{s, other}[i%2]
		group.Add(1)
		go func() {
			defer group.Done()
			slot := fmt.Sprintf("acc%d", i%3+1)
			if _, e := svc.SetAccountAge(slot, "2024-01-01"); e != nil {
				t.Error(e)
			}
			if _, e := svc.Overview(false, "", false); e != nil {
				t.Error(e)
			}
			if e := svc.recordLogin(M{"accountId": slot}, int64(1700000000+i)); e != nil {
				t.Error(e)
			}
		}()
	}
	group.Wait()
	records := ageRecords(t, s)
	for i := range 3 {
		r := records[wire.Hash(fmt.Sprintf("acc%d", i+1))]
		tk.Equal(t, r.ManualStartDate, "2024-01-01")
		tk.Equal(t, r.LoggedInAt, int64(1700000000+i))
		tk.Equal(t, r.FirstSeenAt > 0, true)
	}
}

func TestAgeCorruptionAndLinkAreNotOverwritten(t *testing.T) {
	s := fixture(t)
	tk.Must(t, paths.Private(s.P.ManagerConfig()))
	file := ageFile(s)
	tk.Write(t, file, "{")
	data, e := s.Overview(false, "", false)
	tk.Must(t, e)
	tk.Equal(t, data["ageWarning"] != nil, true)
	_, e = s.SetAccountAge("acc2", "2022-02-02")
	tk.Code(t, e, 409)
	tk.Equal(t, tk.Text(t, file), "{")
	tk.Must(t, os.Remove(file))
	outside := filepath.Join(s.P.Home, "outside")
	tk.Write(t, outside, "{}")
	tk.Link(t, outside, file)
	_, e = s.SetAccountAge("acc2", "2022-02-02")
	tk.Code(t, e, 403)
	tk.Equal(t, tk.Text(t, outside), "{}")
}

func TestAgeEditRejectsConcurrentSwitch(t *testing.T) {
	s := fixture(t)
	for _, name := range []string{"acc1", "acc2"} {
		tk.Empty(t, filepath.Join(s.P.Slot(name), "auth.json"), 0)
	}
	other := New(s.P)
	defer other.Close()
	started, resume := make(chan struct{}), make(chan struct{})
	s.probe = func(string, float64) M {
		close(started)
		<-resume
		data := live(10, 20)
		data["accountId"] = "previous"
		return data
	}
	done := make(chan error, 1)
	go func() {
		_, e := s.SetAccountAge("acc1", "2021-01-01")
		done <- e
	}()
	<-started
	_, e := other.Activate("acc2", "copy", false)
	close(resume)
	tk.Must(t, e)
	tk.Code(t, <-done, 409)
	tk.Equal(t, paths.Exists(ageFile(s)), false)
}

func TestAgeManualOnlyWhileOffline(t *testing.T) {
	s := fixture(t)
	s.probe = func(string, float64) M {
		return M{"loggedIn": true, "accountId": "known", "warning": "deactivated"}
	}
	age, e := s.SetAccountAge("acc2", "2022-01-01")
	tk.Must(t, e)
	tk.Equal(t, age["firstSeenAt"], int64(0))
	tk.Equal(t, slotAge(t, s, "acc2"), age)
	reset, e := s.SetAccountAge("acc2", "")
	tk.Must(t, e)
	tk.Equal(t, reset, M{"accountAge": nil})
	tk.Equal(t, slotAge(t, s, "acc2") == nil, true)
}
