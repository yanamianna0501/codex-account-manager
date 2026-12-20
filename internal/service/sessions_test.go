package service

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	tk "github.com/yanamianna0501/codex-account-manager/internal/testkit"
)

func TestSessionsPartialAndCommands(t *testing.T) {
	s := fixture(t)
	key := strings.Repeat("a", 64)
	for _, slot := range []string{"acc1", "acc2"} {
		tk.Must(t, s.updateSlotIndexName(slot, key, "same"))
	}
	tk.Must(t, s.updateSlotIndexName("acc3", key, "Team O'Brien $x"))
	tk.Write(t, filepath.Join(s.P.Slot("acc2"), "thread-error"), "")
	all, e := s.Sessions("", "0", "", "", 30)
	tk.Must(t, e)
	failures := all["errors"].([]M)
	tk.Equal(t, len(failures), 1)
	tk.Equal(t, failures[0]["slot"], "acc2")
	rows := all["items"].([]M)
	tk.Equal(t, len(rows), 2)
	tk.Equal(t, rows[0]["rank"], 1)
	tk.Equal(t, rows[0]["accountRef"], key[:16])
	tk.Equal(t, rows[0]["dispatchResumeCmd"], `dispatch.sh codex --account 'Team O'"'"'Brien $x' --resume-id `+tk.TestThreadID+` --prompt "..."`)
	tk.Equal(t, rows[1]["dispatchForkCmd"], `dispatch.sh codex --account 'acc1' --fork `+tk.TestThreadID+` --prompt "..."`)
	tk.Equal(t, all["nextCursor"], "")
	single, e := s.Sessions("acc1", "1", "search", "cur", 1)
	tk.Must(t, e)
	tk.Equal(t, single["nextCursor"], "more +/")
	tk.Equal(t, single["items"].([]M)[0]["dispatchForkCmd"], rows[1]["dispatchForkCmd"])
	row := M{"id": tk.TestThreadID}
	sessionAccount{}.attach(row, "/tmp/user's dir")
	tk.Equal(t, row["resumeCmd"], `CODEX_HOME='/tmp/user'"'"'s dir' codex resume `+tk.TestThreadID)
	for _, name := range []string{"acc2", "AUTO", "help", "bad\u2028name", strings.Repeat("a", 65)} {
		tk.Must(t, s.updateSlotIndexName("acc1", key, name))
		a, e := s.sessionAccounts("acc1")
		tk.Must(t, e)
		tk.Equal(t, a[0].dispatch, "acc1")
	}
}

func TestSessionsLeaseConflict(t *testing.T) {
	s := fixture(t)
	_, e := s.State.Inventory()
	tk.Must(t, e)
	for _, file := range []string{"acc2.lease", fmt.Sprintf("acc2@%d.live.lease", os.Getpid())} {
		path := filepath.Join(s.State.Leases, file)
		tk.Write(t, path, "")
		for _, op := range []func(string, string) (M, error){s.ArchiveSession, s.UnarchiveSession, s.DeleteSession} {
			_, e = op("acc2", tk.TestThreadID)
			tk.Code(t, e, 409)
		}
		tk.Equal(t, paths.Exists(filepath.Join(s.P.Slot("acc2"), "calls")), false)
		tk.Must(t, os.Remove(path))
	}
}

func TestSessionsNameAfterSingleRefresh(t *testing.T) {
	s := fixture(t)
	s.probe = func(slot string, _ float64) M { return M{"loggedIn": true, "accountId": "test-" + slot} }
	_, err := s.Overview(true, "", false)
	tk.Must(t, err)
	before, err := s.sessionAccounts("")
	tk.Must(t, err)
	for _, a := range before {
		_, err = s.SetAccountName(a.slot, a.AccountRef, "shared")
		tk.Must(t, err)
	}
	_, err = s.Overview(true, "acc2", false)
	tk.Must(t, err)
	after, err := s.sessionAccounts("")
	tk.Must(t, err)
	tk.Equal(t, len(after), 3)
	for _, a := range after {
		tk.Equal(t, a.AccountName, "shared")
		tk.Equal(t, a.dispatch, a.slot)
	}
}
