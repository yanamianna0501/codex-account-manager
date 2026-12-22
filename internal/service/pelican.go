package service

import (
	"cmp"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

const artifactDir = "degradation_artifacts"

// Called under the diagnostics lock, including when multiple managers share a cache.
func (s *Service) saveSVG(id, svg string) error {
	if !accountDigestRE.MatchString(id) || len(svg) > maxSVG || wire.Hash(svg) != id {
		return os.ErrInvalid
	}
	dir := filepath.Join(s.P.Manager, artifactDir)
	if err := paths.Private(dir); err != nil {
		return err
	}
	name := id + ".svg"
	if err := paths.Write(filepath.Join(dir, name), svg); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var older []os.FileInfo
	for _, entry := range entries {
		base, ok := strings.CutSuffix(entry.Name(), ".svg")
		if !ok || !accountDigestRE.MatchString(base) || entry.Name() == name {
			continue
		}
		if f, e := entry.Info(); e == nil && f.Mode().IsRegular() {
			older = append(older, f)
		}
	}
	slices.SortFunc(older, func(a, b os.FileInfo) int { return b.ModTime().Compare(a.ModTime()) })
	for _, f := range older[min(119, len(older)):] {
		path := filepath.Join(dir, f.Name())
		if current, e := os.Lstat(path); e == nil && os.SameFile(current, f) {
			if e = os.Remove(path); e != nil {
				return e
			}
		}
	}
	return nil
}

func (s *Service) PelicanArtifact(id string) ([]byte, error) {
	if !accountDigestRE.MatchString(id) {
		return nil, os.ErrNotExist
	}
	f, err := paths.Open(filepath.Join(s.P.Manager, artifactDir, id+".svg"), os.O_RDONLY)
	if err != nil {
		return nil, os.ErrNotExist
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSVG+1))
	if err != nil || len(data) > maxSVG || wire.Hash(string(data)) != id {
		return nil, os.ErrNotExist
	}
	// Even a locally replaced, correctly named file must be canonical safe SVG.
	if safe, _ := sanitizeSVG(string(data)); safe == "" || safe != string(data) {
		return nil, os.ErrNotExist
	}
	return data, nil
}

var verdictLabels = map[string]string{"normal": "正常", "suspect": "疑似降智", "high_risk": "高风险"}

func (s *Service) ReviewPelican(slot string, b M) (M, error) {
	id, verdict := wire.Str(b["id"]), wire.Str(b["verdict"])
	if len(b) != 2 || !accountDigestRE.MatchString(id) || verdictLabels[verdict] == "" {
		return nil, wire.Bad("无效的鹈鹕记录或判定")
	}
	slots, e := s.diagnosticSlots(nil, slot)
	if e != nil {
		return nil, e
	}
	e = s.diagnostics(func(h *degradationHistory, _ degradationSettings) (bool, error) {
		for i := range h.Records {
			r := &h.Records[i]
			if r.Scope == slots[0].scope && r.ID == id && r.Source == "canary" && r.Task == "pelican" && r.SVGMetrics != nil && r.Valid && r.At >= time.Now().UnixMilli()-historyLifetime*1000 {
				r.Review = verdict
				return true, nil
			}
		}
		return false, os.ErrNotExist
	})
	if e != nil {
		return nil, e
	}
	return M{"id": id, "review_status": verdict}, nil
}

type pelicanItem struct {
	Slot   string `json:"slot"`
	Status string `json:"status"`
	degradationRecord
}

// Read only the scoped history. Opening a gallery never starts a passive scan.
func (s *Service) Pelicans() (M, error) {
	slots, e := s.diagnosticSlots(nil, "")
	if e != nil {
		return nil, e
	}
	items := []pelicanItem{}
	e = s.diagnostics(func(h *degradationHistory, cfg degradationSettings) (bool, error) {
		rows := map[string][]degradationRecord{}
		cut := time.Now().UnixMilli() - historyLifetime*1000
		for _, r := range h.Records {
			if r.At >= cut {
				rows[r.Scope] = append(rows[r.Scope], r)
			}
		}
		for _, slot := range slots {
			d := diagnose(rows[slot.scope], cfg, slot.busy)
			if r, ok := d["pelican"].(degradationRecord); ok {
				items = append(items, pelicanItem{slot.name, wire.Str(wire.Obj(d["summary"])["status"]), r})
			}
		}
		return false, nil
	})
	slices.SortFunc(items, func(a, b pelicanItem) int { return cmp.Compare(a.Slot, b.Slot) })
	return M{"items": items}, e
}
