//go:build unix

package paths_test

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	. "github.com/yanamianna0501/codex-account-manager/internal/testkit"
)

func TestFIFOSentinel(t *testing.T) {
	p := Home(t)
	a := p.Slot("acc1")
	file := filepath.Join(a, "auth.json")
	Must(t, unix.Mkfifo(file, 0))
	Equal(t, paths.Key(file), "")
	Must(t, unix.Mkfifo(p.Slot("fifo"), 0600))
	Equal(t, paths.Key(p.Slot("fifo")), "")
	before, e := os.Lstat(file)
	Must(t, e)
	Code(t, paths.CheckCLI(a), 403)
	after, e := os.Lstat(file)
	Must(t, e)
	Equal(t, after.Mode(), before.Mode())
	Equal(t, os.SameFile(before, after), true)
}

func TestForeignOwner(t *testing.T) {
	if os.Getuid() != 0 {
		// Exercise the same owner check using metadata only.
		_, e := paths.ID(string(os.PathSeparator))
		Code(t, e, 403)
		return
	}
	p := Home(t)
	b := p.Slot("acc2")
	file := filepath.Join(b, "config.toml")
	Write(t, file, "")
	Must(t, os.Chown(file, 65534, -1))
	_, e := paths.Read(file)
	Code(t, e, 403)
	Must(t, os.Chown(b, 65534, -1))
	_, e = p.Require("acc2")
	Code(t, e, 403)
}
