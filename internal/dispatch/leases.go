package dispatch

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/yanamianna0501/codex-account-manager/internal/lock"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/proc"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

var (
	v2Lease  = regexp.MustCompile(`^(id_[a-f0-9]{20})\.([0-9]+)\.([^.]+)\.lease$`)
	pidLease = regexp.MustCompile(`^([^@]+)@([0-9]+)(?:\..+)?\.lease$`)
)

type lease struct {
	key, slot, file, format string
	pid                     int
}

func parseLease(name string) lease {
	l := lease{file: name}
	if m := v2Lease.FindStringSubmatch(name); m != nil {
		l.key, l.format = m[1], "v2"
		l.pid, _ = strconv.Atoi(m[2])
	} else if m := pidLease.FindStringSubmatch(name); m != nil {
		l.slot, l.format = m[1], "legacy_pid"
		l.pid, _ = strconv.Atoi(m[2])
	} else if slot, ok := strings.CutSuffix(name, ".lease"); ok {
		l.slot, l.format = slot, "legacy"
	}
	return l
}

type leaseStats struct {
	active           []M
	expired, unknown int
	expiredLegacy    []string
}

func (v *leaseStats) counts() M {
	return M{"active": len(v.active), "unknown": v.unknown, "expired": v.expired}
}

func (v *leaseStats) attach(slot M) {
	status := "none"
	if len(v.active) > 0 {
		status = "active"
	} else if v.unknown > 0 {
		status = "unknown"
	}
	slot["leases"], slot["activeLeases"] = v.active, v.active
	slot["activeLeaseCount"], slot["unknownLeaseCount"] = len(v.active), v.unknown
	slot["leaseStatus"], slot["leaseDiagnostics"] = status, v.counts()
}

// The filename binds v2 to the physical home. JSON is optional display data,
// never evidence of ownership or liveness.
func (l lease) inspect(dir string, signatures map[int]string) (string, M) {
	f, e := paths.Open(filepath.Join(dir, l.file), os.O_RDONLY)
	if e != nil {
		return "unknown", nil
	}
	defer f.Close()
	item := M{"file": l.file, "pid": l.pid, "uid": nil, "startedAt": nil, "command": nil, "format": l.format}
	r := io.LimitReader(f, 64<<10)
	if l.format == "v2" {
		held, e := lock.LeaseHeld(f, l.pid)
		if e != nil {
			return "unknown", nil
		}
		if !held {
			return "expired", nil
		}
		var meta struct {
			PID             int
			Slot, Mode, Cwd string
			Started         float64 `json:"started_at"`
		}
		if json.NewDecoder(r).Decode(&meta) == nil {
			if meta.PID > 0 {
				item["pid"] = meta.PID
			}
			if paths.Valid(meta.Slot) {
				item["slot"] = meta.Slot
			}
			if meta.Mode != "" {
				item["mode"] = meta.Mode
			}
			if meta.Cwd != "" {
				item["cwd"] = meta.Cwd
			}
			if meta.Started > 0 {
				item["startedAtUnix"] = meta.Started
			}
		}
		return "active", item
	}
	raw, e := io.ReadAll(r)
	if e != nil {
		return "unknown", nil
	}
	sig := string(raw)
	if l.format == "legacy" {
		number, rest, ok := strings.Cut(sig, "\t")
		if !ok {
			return "unknown", nil
		}
		l.pid, e = strconv.Atoi(number)
		if e != nil {
			return "unknown", nil
		}
		item["pid"] = l.pid
		sig = rest
	}
	if l.pid <= 0 {
		return "unknown", nil
	}
	if !proc.Alive(l.pid) {
		return "expired", nil
	}
	current, ok := signatures[l.pid]
	if !ok {
		current = proc.Signature(l.pid)
		signatures[l.pid] = current
	}
	sig = strings.Join(strings.Fields(sig), " ")
	if current == "" || sig != "" && sig != current {
		return "unknown", nil
	}
	fields := strings.SplitN(current, " ", 7)
	if uid, e := strconv.Atoi(fields[0]); e == nil {
		item["uid"] = uid
	}
	if len(fields) >= 6 {
		item["startedAt"] = strings.Join(fields[1:6], " ")
	}
	if len(fields) > 6 {
		item["command"] = fields[6]
	}
	return "active", item
}

// Read each matching lease once per snapshot, including legacy aliases that
// are absent from the configured priority order.
func (s State) scanLeases(keys map[string]string) (map[string]*leaseStats, error) {
	files, e := os.ReadDir(s.Leases)
	if e != nil {
		return nil, e
	}
	stats := map[string]*leaseStats{}
	for _, key := range keys {
		stats[key] = &leaseStats{active: []M{}}
	}
	signatures := map[int]string{}
	for _, file := range files {
		l := parseLease(file.Name())
		if l.key == "" && paths.Valid(l.slot) {
			l.key = keys[l.slot]
			if l.key == "" {
				l.key = s.key(l.slot)
			}
		}
		v := stats[l.key]
		if v == nil {
			continue
		}
		status, item := l.inspect(s.Leases, signatures)
		switch status {
		case "active":
			v.active = append(v.active, item)
		case "expired":
			v.expired++
			if l.format != "v2" {
				v.expiredLegacy = append(v.expiredLegacy, filepath.Join(s.Leases, l.file))
			}
		default:
			v.unknown++
		}
	}
	return stats, nil
}

func (s State) CheckLeases(homes map[string]string) error {
	_, e := s.guardLeases(homes)
	return e
}

func (s State) guardLeases(homes map[string]string) ([]string, error) {
	keys := map[string]string{}
	for name, id := range homes {
		key := s.key(name)
		if key == "" || id != "" && key != id && key != paths.DirectoryKey(id) {
			return nil, wire.Conflict("槽位目录已变化，请刷新后重试")
		}
		keys[name] = key
	}
	stats, e := s.scanLeases(keys)
	if e != nil {
		return nil, wire.Conflict("无法检查调度租约，请核对后重试")
	}
	var expired []string
	for _, v := range stats {
		if len(v.active) > 0 || v.unknown > 0 {
			return nil, wire.Conflict("该槽位仍有活跃或状态未知的租约，请核对进程后重试")
		}
		expired = append(expired, v.expiredLegacy...)
	}
	return expired, nil
}
