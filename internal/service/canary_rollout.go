package service

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/yanamianna0501/codex-account-manager/internal/metrics"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/rpc"
)

// Hold a directory handle for the probe lifetime. Snapshot metadata only, never
// opening an existing rollout. An incomplete inventory forces ephemeral mode.
type probeRollouts struct {
	root   *os.Root
	before map[string]os.FileInfo
}

func snapshotRollouts(home string) *probeRollouts {
	dir := filepath.Join(home, "sessions")
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil
	}
	f, err := os.Lstat(dir)
	if err != nil || !f.IsDir() || paths.Link(dir) {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	p := &probeRollouts{root: root, before: map[string]os.FileInfo{}}
	left := 100000
	err = fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		left--
		if left < 0 {
			return os.ErrInvalid
		}
		if strings.HasPrefix(d.Name(), "rollout-") && strings.HasSuffix(d.Name(), ".jsonl") {
			info, err := d.Info()
			if err != nil {
				return err
			}
			p.before[path] = info
		}
		return nil
	})
	if err != nil {
		root.Close()
		return nil
	}
	return p
}

func (p *probeRollouts) finish(thread string, result *canaryResult) error {
	if thread == "" {
		return nil
	}
	var match string
	err := fs.WalkDir(p.root.FS(), ".", func(path string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		name := d.Name()
		if !d.Type().IsRegular() || !strings.HasPrefix(name, "rollout-") || !strings.HasSuffix(strings.ToLower(name), "-"+thread+".jsonl") || p.before[path] != nil {
			return nil
		}
		if match != "" {
			return os.ErrInvalid
		}
		match = path
		return nil
	})
	if err != nil || match == "" {
		return err
	}
	info, err := p.root.Lstat(match)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return os.ErrInvalid
	}
	// Protect an old file even if another process renamed it mid-probe.
	for _, old := range p.before {
		if os.SameFile(info, old) {
			return nil
		}
	}
	f, err := paths.Open(filepath.Join(p.root.Name(), match), os.O_RDONLY)
	if err != nil {
		return err
	}
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		f.Close()
		return os.ErrInvalid
	}
	if result.pass != nil {
		result.mergeRollout(rpc.ProbeMetrics(f, thread))
	}
	f.Close()
	now, err := p.root.Lstat(match)
	if err != nil {
		return err
	}
	if !os.SameFile(now, opened) {
		return os.ErrInvalid
	}
	return p.root.Remove(match)
}

func (r *canaryResult) mergeRollout(m metrics.Observation) {
	if m.Observed != "" {
		r.Observed = m.Observed
	}
	if m.ObservedEffort != "" {
		r.ObservedEffort = m.ObservedEffort
	}
	if m.Evidence != "" {
		r.Evidence = m.Evidence
	}
	if m.Provider != "" {
		r.Provider = m.Provider
	}
	if m.Tier != "" {
		r.Tier = m.Tier
	}
	if m.Input != nil {
		r.Input = m.Input
	}
	if m.Cached != nil {
		r.Cached = m.Cached
	}
	if m.Output != nil {
		r.Output = m.Output
	}
	if m.Total != nil {
		r.Total = m.Total
	}
	if m.Reasoning != nil {
		r.Reasoning = m.Reasoning
	}
}
