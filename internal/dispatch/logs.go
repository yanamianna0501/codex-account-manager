package dispatch

import (
	"bytes"
	"cmp"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

const maxSidecar = 64 << 10

// paths.Open also rejects symlinks, hardlinks, non-regular files and
// replacements between inspection and open. Never open the worker's .log.
func sidecarBytes(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxSidecar {
		return nil, os.ErrInvalid
	}
	f, err := paths.Open(path, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() || opened.Size() > maxSidecar {
		return nil, os.ErrInvalid
	}
	b, err := io.ReadAll(io.LimitReader(f, maxSidecar+1))
	if err != nil || len(b) > maxSidecar {
		return nil, os.ErrInvalid
	}
	return b, nil
}

func readSidecar(path string) (M, error) {
	b, err := sidecarBytes(path)
	if err != nil {
		return nil, err
	}
	var data M
	if wire.Decode(bytes.NewReader(b), &data) != nil || data == nil {
		return nil, os.ErrInvalid
	}
	return data, nil
}

// Project only scalar diagnostic fields. In particular, never forward a
// nested object or unrelated payload from a sidecar.
func diagnosticFields(data M) M {
	out := M{}
	for _, k := range []string{"slot", "reason", "scope"} {
		out[k] = wire.Str(data[k])
	}
	return out
}

func failureView(data M) M {
	attempts, ok := data["attempts"].([]any)
	if !ok || wire.Num(data["schema_version"]) != 1 || !safeNumber(data["final_exit_code"]) {
		return nil
	}
	rows := []M{}
	for _, item := range attempts {
		a := wire.Obj(item)
		if a == nil {
			return nil
		}
		row := diagnosticFields(a)
		row["mode"] = wire.Str(a["mode"])
		row["classification"] = wire.Str(a["classification"])
		for _, key := range []string{"http_status", "duration_sec"} {
			if safeNumber(a[key]) {
				row[key] = a[key]
			}
		}
		rows = append(rows, row)
	}
	stamp := data["created_at"]
	if !safeNumber(stamp) {
		stamp = wire.Str(stamp)
	}
	return M{"schema_version": 1, "created_at": stamp, "final_exit_code": data["final_exit_code"], "attempts": rows}
}

func safeNumber(v any) bool {
	n := wire.Num(v)
	return n >= -(1<<53-1) && n <= 1<<53-1
}

func cooldownDetail(path, identity string, now int64) (M, error) {
	data, err := readSidecar(path)
	if err != nil {
		return nil, err
	}
	if wire.Num(data["schema_version"]) != 2 || !paths.Valid(wire.Str(data["slot"])) || !safeNumber(data["until"]) ||
		identity != "" && data["identity"] != identity {
		return nil, os.ErrInvalid
	}
	until := int64(wire.Num(data["until"]))
	if until <= now {
		return nil, nil
	}
	out := diagnosticFields(data)
	out["category"] = wire.Str(data["category"])
	out["until"] = until
	out["remainingSec"] = until - now
	var recorded int64
	if safeNumber(data["recorded_at"]) {
		recorded = int64(wire.Num(data["recorded_at"]))
	}
	out["recordedAt"] = recorded
	// recorded_ns is intentionally omitted: JS cannot represent nanoseconds.
	return out, nil
}

// DispatchLogsReport never takes the mutating state lock or cleans expired files.
func (s State) DispatchLogsReport() M {
	logs, cooldowns := []M{}, []M{}
	var warning any
	warn := func() { warning = "部分 Dispatch 记录无效或无法读取，已跳过。" }
	list := func(dir string) []string {
		names, err := paths.DirNames(dir, 0)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			warn()
		}
		return names
	}
	dir := filepath.Join(s.P.Cache, "logs")
	var files []os.FileInfo
	for _, name := range list(dir) {
		if !strings.HasPrefix(name, "fail_") || !strings.HasSuffix(name, ".json") {
			continue
		}
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil {
			warn()
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		files = append(files, info)
	}
	slices.SortFunc(files, func(a, b os.FileInfo) int {
		if n := b.ModTime().Compare(a.ModTime()); n != 0 {
			return n
		}
		return cmp.Compare(b.Name(), a.Name())
	})
	for _, info := range files[:min(50, len(files))] {
		data, err := readSidecar(filepath.Join(dir, info.Name()))
		if view := failureView(data); err == nil && view != nil {
			logs = append(logs, view)
		} else {
			warn()
		}
	}
	now := time.Now().Unix()
	for _, name := range list(s.Cooldowns) {
		if !strings.HasSuffix(name, ".json") || paths.CredentialName(name) {
			continue
		}
		path := filepath.Join(s.Cooldowns, name)
		if paths.Link(path) {
			continue
		}
		cd, err := cooldownDetail(path, "", now)
		if err != nil {
			warn()
		} else if cd != nil {
			cooldowns = append(cooldowns, cd)
		}
	}
	return M{"logs": logs, "cooldowns": cooldowns, "warning": warning}
}
