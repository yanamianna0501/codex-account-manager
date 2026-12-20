//go:build unix

package dispatch_test

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	. "github.com/yanamianna0501/codex-account-manager/internal/testkit"
)

func TestStrictLeaseWithoutPS(t *testing.T) {
	s := setup(t)
	t.Setenv("PATH", t.TempDir())
	name := fmt.Sprintf("acc3@%d.active.lease", os.Getpid())
	Write(t, filepath.Join(s.Leases, name), "unknown signature")
	d, e := s.Inventory()
	Must(t, e)
	item := d["slots"].([]M)[0]
	Equal(t, item["activeLeaseCount"], 0)
	Equal(t, item["leaseStatus"], "unknown")
	Equal(t, item["unknownLeaseCount"], 1)
	id, e := paths.ID(s.P.Slot("acc3"))
	Must(t, e)
	l, e := s.Lock()
	Must(t, e)
	defer l.Close()
	Code(t, s.CheckLeases(map[string]string{"acc3": id}), 409)
}

func TestFlockLeaseAndAlias(t *testing.T) {
	s := setup(t)
	home := s.P.Slot("acc3")
	Link(t, home, s.P.Slot("work"))
	var st unix.Stat_t
	Must(t, unix.Stat(home, &st))
	raw := fmt.Sprintf("%d:%d", st.Dev, st.Ino)
	key := fmt.Sprintf("id_%x", sha256.Sum256([]byte(raw)))[:23]
	Equal(t, paths.Key(home), key)
	path := filepath.Join(s.Leases, key+".99999999.test.lease")
	f, e := os.Create(path)
	Must(t, e)
	defer f.Close()
	Must(t, unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB))
	check := func(active int) M {
		data, e := s.Inventory()
		Must(t, e)
		Equal(t, data["activeLeaseTotal"], active)
		guard := s.CheckLeases(map[string]string{"acc3": raw})
		if active > 0 {
			Code(t, guard, 409)
		} else {
			Must(t, guard)
		}
		return data["slots"].([]M)[0]
	}
	Equal(t, check(1)["leaseStatus"], "active")
	_, e = f.WriteString(`{"slot":"work","pid":99999999,"started_at":1766000000,"mode":"ro","cwd":"/work","secret":"omit"}`)
	Must(t, e)
	item := check(1)["activeLeases"].([]M)[0]
	Equal(t, item["mode"], "ro")
	Equal(t, item["slot"], "work")
	Equal(t, item["cwd"], "/work")
	Equal(t, item["startedAtUnix"], 1766000000.0)
	Equal(t, item["secret"], nil)
	Must(t, unix.Flock(int(f.Fd()), unix.LOCK_UN))
	Equal(t, check(0)["leaseDiagnostics"], M{"active": 0, "expired": 1, "unknown": 0})
	Equal(t, paths.Exists(path), true)
	Link(t, path, filepath.Join(s.Leases, "work.lease"))
	Code(t, s.CheckLeases(map[string]string{"acc3": raw}), 409)
}

func TestLegacyLeaseUTC(t *testing.T) {
	s := setup(t)
	bin := t.TempDir()
	ps := filepath.Join(bin, "ps")
	const signature = "501 Wed Dec 2 10:10:00 2026 example"
	Write(t, ps, "#!/bin/sh\n[ \"$TZ/$LC_ALL\" = UTC/C ] || exit 1\necho '"+signature+"'\n")
	Must(t, os.Chmod(ps, 0700))
	t.Setenv("PATH", bin)
	Link(t, s.P.Slot("acc2"), s.P.Slot("alias"))
	Write(t, filepath.Join(s.Leases, "alias.lease"), fmt.Sprintf("%d\t%s\n", os.Getpid(), signature))
	Write(t, filepath.Join(s.Leases, fmt.Sprintf("acc2@%d.lease", os.Getpid())), signature)
	data, e := s.Inventory()
	Must(t, e)
	Equal(t, data["activeLeaseTotal"], 2)
	id, e := paths.ID(s.P.Slot("acc2"))
	Must(t, e)
	Code(t, s.CheckLeases(map[string]string{"acc2": id}), 409)
}
