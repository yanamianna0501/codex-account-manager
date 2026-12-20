// Package paths centralizes slot boundaries and private file operations.
package paths

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

type Paths struct{ Home, Config, Cache, Manager, Bin, Priority, Disabled string }

// ConfigDir returns the config root resolved by Env, before the dispatch suffix.
func (p Paths) ConfigDir() string { return filepath.Dir(p.Config) }

func (p Paths) ManagerConfig() string {
	return filepath.Join(p.ConfigDir(), "codex-account-manager")
}

func Env() (Paths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, err
	}
	home, err = filepath.Abs(home)
	if err != nil {
		return Paths{}, err
	}
	base := func(xdg, win, def string) (string, error) {
		dir := os.Getenv(xdg)
		if dir == "" && runtime.GOOS == "windows" {
			dir = os.Getenv(win)
		}
		if dir == "" {
			dir = filepath.Join(home, def)
		}
		return filepath.Abs(dir)
	}
	cfg, err := base("XDG_CONFIG_HOME", "APPDATA", ".config")
	if err != nil {
		return Paths{}, err
	}
	cache, err := base("XDG_CACHE_HOME", "LOCALAPPDATA", ".cache")
	if err != nil {
		return Paths{}, err
	}
	bin := os.Getenv("CODEX_BIN")
	if bin == "" {
		bin = "codex"
	}
	const dispatch = "cli-worker-dispatch"
	return Paths{
		home,
		filepath.Join(cfg, dispatch),
		filepath.Join(cache, dispatch),
		filepath.Join(cache, "codex-account-manager"),
		bin,
		os.Getenv("CODEX_PRIORITY"),
		os.Getenv("CODEX_DISABLED"),
	}, nil
}

var slotRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func Valid(s string) bool {
	return s != "auto" && s != "default" && utf8.RuneCountInString(s) <= 248 && slotRE.MatchString(s) && (runtime.GOOS != "windows" || filepath.IsLocal(s) && !strings.HasSuffix(s, "."))
}

func Validate(s string) error {
	if !Valid(s) {
		return wire.Bad("槽位名称无效，不能使用 auto 或 default")
	}
	return nil
}

func (p Paths) Slot(s string) string {
	if s == "acc1" {
		return filepath.Join(p.Home, ".codex")
	}
	if !Valid(s) {
		return ""
	}
	return filepath.Join(p.Home, ".codex-"+s)
}

func Exists(path string) bool { _, err := os.Lstat(path); return !errors.Is(err, os.ErrNotExist) }
func Link(path string) bool   { info, e := os.Lstat(path); return e == nil && isLink(info) }
func Resolved(path string) string {
	if r, e := filepath.EvalSymlinks(path); e == nil {
		return r
	}
	dir := filepath.Dir(path)
	if dir == path {
		return path
	}
	if Link(path) {
		if r, e := os.Readlink(path); e == nil {
			if filepath.IsAbs(r) {
				return filepath.Clean(r)
			}
			return filepath.Join(dir, r)
		}
	}
	return filepath.Join(Resolved(dir), filepath.Base(path))
}

func contains(dir, path string) bool {
	rel, e := filepath.Rel(Resolved(dir), Resolved(path))
	return e == nil && (rel == "." || filepath.IsLocal(rel))
}

// DirectoryKey maps the raw device:inode pair returned by ID to dispatch v2.
func DirectoryKey(id string) string { return "id_" + wire.Hash(id)[:20] }

func Key(path string) string {
	// Resolve inventory aliases, but never open a FIFO or a file as a slot.
	resolved, e := filepath.EvalSymlinks(path)
	if e != nil {
		return ""
	}
	info, e := os.Lstat(resolved)
	if e != nil || !info.IsDir() || isLink(info) {
		return ""
	}
	f, e := openDir(resolved, false)
	if e != nil {
		return ""
	}
	defer f.Close()
	if !same(f, info) {
		return ""
	}
	id, _, e := identity(f)
	if e != nil {
		return ""
	}
	return DirectoryKey(id)
}

func (p Paths) Protected(slot string) bool {
	a, b := p.Slot("acc1"), p.Slot(slot)
	if slot == "acc1" || Resolved(a) == Resolved(b) {
		return true
	}
	key := Key(a)
	return key != "" && key == Key(b)
}

func (p Paths) Guard(slot string) error {
	if err := Validate(slot); err != nil {
		return err
	}
	if Link(p.Slot(slot)) {
		return wire.Deny("拒绝操作符号链接槽位，请使用原目录（默认槽位为 acc1）")
	}
	if p.Protected(slot) {
		return wire.Deny("默认槽位 acc1 及其目录别名受保护，禁止重新初始化、重命名或删除")
	}
	return nil
}

func (p Paths) Require(slot string) (string, error) {
	if err := Validate(slot); err != nil {
		return "", err
	}
	path := p.Slot(slot)
	d, e := directory(path, false)
	if e != nil {
		if errors.Is(e, os.ErrNotExist) {
			return "", e
		}
		return "", wire.Deny("请使用真实且属于当前用户的槽位目录，默认槽位请使用 acc1")
	}
	d.Close()
	return path, nil
}

func (p Paths) Mutable(slot string) (string, string, error) {
	if e := p.Guard(slot); e != nil {
		return "", "", e
	}
	path, e := p.Require(slot)
	if e != nil {
		return "", "", e
	}
	entries, e := os.ReadDir(p.Home)
	if e != nil {
		return "", "", e
	}
	found := false
	for _, entry := range entries {
		if entry.Name() == filepath.Base(path) {
			found = true
			break
		}
	}
	if !found {
		return "", "", wire.Deny("槽位目录路径或大小写不匹配")
	}
	for _, other := range []string{p.Config, p.Cache, p.Manager, p.ManagerConfig()} {
		if contains(path, other) {
			return "", "", wire.Deny("槽位目录包含管理器或调度数据，无法操作")
		}
	}
	id, e := Real(path, p.Slot("acc1"))
	return path, id, e
}

func Real(path, primary string) (string, error) {
	d, e := directory(path, false)
	if e != nil {
		return "", e
	}
	defer d.Close()
	id, _, e := identity(d)
	if e != nil {
		return "", e
	}
	if DirectoryKey(id) == Key(primary) || contains(path, primary) {
		return "", wire.Deny("默认槽位 acc1 及其目录别名受保护，禁止重命名或删除")
	}
	return id, nil
}

func ID(path string) (string, error) {
	d, e := directory(path, false)
	if e != nil {
		return "", e
	}
	defer d.Close()
	id, _, e := identity(d)
	return id, e
}

func check(path string) error {
	if strings.EqualFold(filepath.Base(path), auth) {
		return wire.Deny("拒绝访问凭据文件")
	}
	return nil
}

func directory(path string, secure bool) (*os.File, error) {
	if e := check(path); e != nil {
		return nil, e
	}
	info, e := os.Lstat(path)
	if e != nil {
		return nil, e
	}
	if !info.IsDir() || isLink(info) {
		return nil, wire.Deny("拒绝符号链接或不安全的私有目录")
	}
	d, e := openDir(path, secure)
	if e != nil {
		return nil, e
	}
	if !same(d, info) || !owned(d, false) {
		d.Close()
		return nil, wire.Deny("目录已变化或所有者不匹配")
	}
	if secure {
		if e = restrict(d, 0700); e != nil {
			d.Close()
			return nil, e
		}
	}
	return d, nil
}

func Private(path string) error {
	if e := check(path); e != nil {
		return e
	}
	if Link(path) {
		return wire.Deny("拒绝符号链接目录 " + filepath.Base(path))
	}
	if e := os.MkdirAll(path, 0700); e != nil {
		return e
	}
	d, e := directory(path, true)
	if e == nil {
		d.Close()
	}
	return e
}

// DirNames lists a real, owned directory without opening any of its entries.
// A positive limit allows nonempty checks to stop at the first name.
func DirNames(path string, limit int) ([]string, error) {
	d, e := directory(path, false)
	if e != nil {
		return nil, e
	}
	defer d.Close()
	names, e := d.Readdirnames(limit)
	slices.Sort(names)
	return names, e
}

func same(f *os.File, info os.FileInfo) bool {
	cur, e := f.Stat()
	return e == nil && os.SameFile(cur, info)
}

func unsafeFile(name string) error { return wire.Deny("拒绝不安全的文件 " + name) }

// Always inspect the entry before opening (including FIFOs), then verify
// the opened handle against that entry, its owner and the link count.
func checked(d *os.File, name string, flags int, secure bool) (*os.File, error) {
	info, e := statAt(d, name)
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		return nil, e
	}
	if e == nil && (!info.Mode().IsRegular() || isLink(info)) {
		return nil, unsafeFile(name)
	}
	if info == nil && flags&os.O_CREATE == 0 {
		return nil, os.ErrNotExist
	}
	f, e := openAt(d, name, flags, secure)
	if e != nil {
		return nil, e
	}
	if (info != nil && !same(f, info)) || !owned(f, true) {
		f.Close()
		return nil, unsafeFile(name)
	}
	if secure {
		if e = restrict(f, 0600); e != nil {
			f.Close()
			return nil, e
		}
	}
	return f, nil
}

func Open(path string, flags int) (*os.File, error) {
	if e := check(path); e != nil {
		return nil, e
	}
	d, e := directory(filepath.Dir(path), false)
	if e != nil {
		return nil, e
	}
	defer d.Close()
	return checked(d, filepath.Base(path), flags, flags != os.O_RDONLY)
}

func Regular(path string) (bool, error) {
	f, e := Open(path, os.O_RDONLY)
	if errors.Is(e, os.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	return true, f.Close()
}

func Read(path string) (string, error) { return Tail(path, 0) }
func Tail(path string, n int64) (string, error) {
	raw, e := read(path, n)
	if errors.Is(e, os.ErrNotExist) {
		return "", nil
	}
	return raw, e
}

// ReadRequired distinguishes an empty file from a missing one.
func ReadRequired(path string) (string, error) { return read(path, 0) }

func read(path string, n int64) (string, error) {
	f, e := Open(path, os.O_RDONLY)
	if e != nil {
		return "", e
	}
	defer f.Close()
	var r io.Reader = f
	if n > 0 {
		info, e := f.Stat()
		if e != nil {
			return "", e
		}
		r = io.NewSectionReader(f, max(0, info.Size()-n), n)
	}
	b, e := io.ReadAll(r)
	if e != nil {
		return "", e
	}
	if n == 0 && !utf8.Valid(b) {
		return "", wire.Bad("文件不是有效的 UTF-8 文本")
	}
	return string(b), nil
}

func Random() string { var b [16]byte; rand.Read(b[:]); return hex.EncodeToString(b[:]) }
func Stamp() string  { return time.Now().UTC().Format("20060102T150405.000000Z") }
func Write(path, content string) error {
	if e := check(path); e != nil {
		return e
	}
	d, e := directory(filepath.Dir(path), true)
	if e != nil {
		return e
	}
	defer d.Close()
	name := filepath.Base(path)
	if old, e := checked(d, name, os.O_RDONLY, false); e == nil {
		old.Close()
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	tmp := ".tmp-" + Random()
	f, e := checked(d, tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, true)
	if e != nil {
		return e
	}
	defer removeAt(d, tmp, false)
	if _, e = f.WriteString(content); e == nil {
		e = f.Sync()
	}
	if err := f.Close(); e == nil {
		e = err
	}
	if e != nil {
		return e
	}
	return replaceAt(d, tmp, name)
}
