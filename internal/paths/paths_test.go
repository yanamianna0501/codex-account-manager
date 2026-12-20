package paths_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	. "github.com/yanamianna0501/codex-account-manager/internal/testkit"
)

func TestSlotNames(t *testing.T) {
	p := Home(t)
	for _, n := range []string{"auto", "default", "../a", ".hidden", "/a", "acc1\n", "a b", "", `a\b`} {
		Equal(t, paths.Valid(n), false)
		Code(t, paths.Validate(n), 400)
	}
	for _, n := range []string{"x", "A.1", "a_-2"} {
		Must(t, paths.Validate(n))
	}
	Equal(t, filepath.Base(p.Slot("acc1")), ".codex")
	Equal(t, filepath.Base(p.Slot("acc2")), ".codex-acc2")
}

func TestPrivateAtomicAndForbiddenNames(t *testing.T) {
	p := Home(t)
	dir := p.Slot("acc2")
	file := filepath.Join(dir, "test")
	Must(t, paths.Write(file, "abc"))
	Mode(t, file, 0600)
	Mode(t, dir, 0700)
	f, e := os.Open(file)
	Must(t, e)
	old, e := f.Stat()
	Must(t, e)
	Must(t, f.Close())
	Must(t, paths.Write(file, "xyz"))
	next, e := os.Stat(file)
	Must(t, e)
	Equal(t, os.SameFile(old, next), false)
	for _, name := range []string{"auth.json", "AUTH.JSON", "Auth.Json"} {
		path := filepath.Join(dir, name)
		_, e = paths.Read(path)
		Code(t, e, 403)
		Code(t, paths.Write(path, ""), 403)
		Code(t, paths.Private(path), 403)
	}
	other := filepath.Join(dir, "other")
	Must(t, os.Link(file, other))
	_, e = paths.Read(file)
	Code(t, e, 403)
	Code(t, paths.Write(file, "fail"), 403)
	Must(t, os.Remove(other))
	Equal(t, Text(t, file), "xyz")
	Link(t, file, other)
	Code(t, paths.Write(other, "fail"), 403)
}

func TestPrimaryAndAliases(t *testing.T) {
	p := Home(t)
	primary := p.Slot("acc1")
	alias := p.Slot("alias")
	Link(t, primary, alias)
	Equal(t, paths.Key(alias), paths.Key(primary))
	for _, slot := range []string{"acc1", "alias"} {
		_, _, e := p.Mutable(slot)
		Code(t, e, 403)
	}
	_, e := p.AuthHome("alias")
	Code(t, e, 403)
	Must(t, os.Remove(primary))
	Link(t, p.Slot("acc2"), primary)
	_, _, e = p.Mutable("acc2")
	Code(t, e, 403)
	_, e = p.AuthHome("acc2")
	Code(t, e, 403)
}

func TestPrivateTreeRemoval(t *testing.T) {
	p := Home(t)
	a, b := p.Slot("acc1"), p.Slot("acc2")
	p.Cache = filepath.Join(b, "cache")
	_, _, e := p.Mutable("acc2")
	Code(t, e, 403)
	id, e := paths.Real(b, a)
	Must(t, e)
	child := filepath.Join(b, "nested")
	Must(t, os.Mkdir(child, 0700))
	marker := filepath.Join(child, "AUTH.JSON")
	Empty(t, marker, 0)
	other := filepath.Join(b, "keep")
	Write(t, other, "safe")
	Code(t, paths.Tree(b, a, id, false), 403)
	Equal(t, Text(t, other), "safe")
	Must(t, os.Remove(marker))
	Write(t, filepath.Join(child, "leaf"), "x")
	Link(t, a, filepath.Join(b, "link"))
	if runtime.GOOS != "windows" {
		Must(t, os.Chmod(child, 0500))
	}
	Code(t, paths.Tree(b, a, "wrong", true), 403)
	Must(t, paths.Tree(b, a, id, false))
	Must(t, paths.Tree(b, a, id, true))
	Equal(t, paths.Exists(b), false)
	Equal(t, paths.Exists(a), true)
}

func TestUnsafeCredentialEntries(t *testing.T) {
	p := Home(t)
	home := p.Slot("acc2")
	file := filepath.Join(home, "auth.json")
	target := filepath.Join(p.Home, "outside")
	Empty(t, target, 0)
	Must(t, os.Mkdir(file, 0700))
	Code(t, paths.CheckCLI(home), 403)
	Must(t, os.Remove(file))
	Must(t, os.Link(target, file))
	Code(t, paths.CheckCLI(home), 403)
	Must(t, os.Remove(file))
	Link(t, target, file)
	Code(t, paths.CheckCLI(home), 403)
}

func TestSwitchRollbackAndConcurrentLogin(t *testing.T) {
	for _, original := range []bool{false, true} {
		p := Home(t)
		a, b := p.Slot("acc1"), p.Slot("acc2")
		dst, src := filepath.Join(a, "auth.json"), filepath.Join(b, "auth.json")
		if original {
			Empty(t, dst, 17)
		}
		Empty(t, src, 5)
		aid, e := paths.ID(a)
		Must(t, e)
		bid, e := paths.ID(b)
		Must(t, e)
		last := ""
		e = p.Switch("acc2", aid, bid, "swap", func(stage, _ string) error {
			last = stage
			if stage == "primary_replaced" {
				tmp := filepath.Join(b, "new")
				Empty(t, tmp, 23)
				return os.Rename(tmp, src)
			}
			return nil
		})
		Code(t, e, 403)
		Equal(t, last, "rolled_back")
		Equal(t, paths.Exists(dst), original)
		info, e := os.Stat(src)
		Must(t, e)
		Equal(t, info.Size(), int64(23))
		if original {
			info, e = os.Stat(dst)
			Must(t, e)
			Equal(t, info.Size(), int64(17))
		}
		e = p.Switch("acc2", aid, bid, "swap", func(stage, _ string) error {
			last = stage
			if stage == "primary_replaced" {
				return errors.New("injected failure")
			}
			return nil
		})
		if e == nil {
			t.Fatal("missing rollback")
		}
		Equal(t, last, "rolled_back")
		for _, dir := range []string{a, b} {
			files, e := os.ReadDir(dir)
			Must(t, e)
			for _, f := range files {
				if strings.HasPrefix(f.Name(), ".auth-") {
					t.Fatal("staging file retained")
				}
			}
		}
	}
}

func TestStagingHomeReplaced(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows denies renaming pinned directories")
	}
	p := Home(t)
	a, b := p.Slot("acc1"), p.Slot("acc2")
	Empty(t, filepath.Join(b, "auth.json"), 5)
	aid, e := paths.ID(a)
	Must(t, e)
	bid, e := paths.ID(b)
	Must(t, e)
	e = p.Switch("acc2", aid, bid, "swap", func(stage, _ string) error {
		if stage == "started" {
			Must(t, os.Rename(b, filepath.Join(p.Home, "old")))
			Link(t, p.Slot("acc3"), b)
		}
		return nil
	})
	Code(t, e, 403)
	Equal(t, paths.Exists(filepath.Join(a, "auth.json")), false)
}

func TestManagerConfigRoot(t *testing.T) {
	p := Home(t)
	roaming := filepath.Join(p.Home, "roaming")
	t.Setenv("APPDATA", roaming)
	check := func(root string) {
		t.Helper()
		p, e := paths.Env()
		Must(t, e)
		Equal(t, p.ConfigDir(), root)
		Equal(t, p.ManagerConfig(), filepath.Join(root, "codex-account-manager"))
	}
	check(os.Getenv("XDG_CONFIG_HOME"))
	t.Setenv("XDG_CONFIG_HOME", "")
	if runtime.GOOS == "windows" {
		check(roaming)
	} else {
		check(filepath.Join(p.Home, ".config"))
	}
}
