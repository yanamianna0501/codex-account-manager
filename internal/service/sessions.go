package service

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/rpc"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

type sessionAccount struct {
	slot, dispatch string
	rank           int
	slotIndexEntry
}

var indexRef = regexp.MustCompile(`^[0-9a-f]{16}$`)

// Match dispatch's validate_account_ref. Physical names and aliases win
// before the display-name lookup, even when a display name is unique.
func dispatchName(name string) bool {
	switch strings.ToLower(name) {
	case "auto", "enable", "disable", "list", "status", "cleanup", "help", "all", "default", "validate", "show", "explain":
		return false
	}
	return validAccountName(name) && !strings.HasPrefix(name, "-") && utf8.RuneCountInString(name) <= 64 && !strings.ContainsAny(name, "\u2028\u2029")
}

func (s *Service) sessionAccounts(only string) ([]sessionAccount, error) {
	if only != "" {
		if err := paths.Validate(only); err != nil {
			return nil, err
		}
	}
	l, err := s.State.Lock()
	if err != nil {
		return nil, err
	}
	inventory, err := s.State.Snapshot(false)
	l.Close()
	if err != nil {
		return nil, err
	}
	// Use the same non-secret index as dispatch, without triggering quota or account probes.
	var index slotIndexFile
	raw, err := paths.Read(filepath.Join(s.P.Manager, "slot_account_names.json"))
	if err != nil || wire.Decode(strings.NewReader(raw), &index) != nil || index.SchemaVersion != 1 {
		index.Slots = nil
	}
	counts := map[string]int{}
	physical := map[string]bool{}
	var accounts []sessionAccount
	for i, row := range inventory["slots"].([]M) {
		slot := wire.Str(row["canonical"])
		physical[slot] = true
		for _, alias := range row["aliases"].([]string) {
			physical[alias] = true
		}
		entry := index.Slots[slot]
		entry.AccountName = strings.TrimSpace(entry.AccountName)
		if !indexRef.MatchString(entry.AccountRef) {
			entry.AccountRef = ""
		}
		if !validAccountName(entry.AccountName) {
			entry.AccountName = ""
		}
		counts[entry.AccountName]++
		if only == "" || only == slot {
			accounts = append(accounts, sessionAccount{slot, slot, i + 1, entry})
		}
	}
	if only != "" && len(accounts) == 0 {
		return nil, os.ErrNotExist
	}
	for i, a := range accounts {
		if counts[a.AccountName] == 1 && !physical[a.AccountName] && dispatchName(a.AccountName) {
			accounts[i].dispatch = a.AccountName
		}
	}
	return accounts, nil
}

func shellQuote(v string) string { return "'" + strings.ReplaceAll(v, "'", "'\"'\"'") + "'" }

func (a sessionAccount) attach(row M, home string) {
	row["slot"], row["rank"], row["accountName"], row["accountRef"] = a.slot, a.rank, a.AccountName, a.AccountRef
	id := wire.Str(row["id"])
	if id == "" {
		return
	}
	row["resumeCmd"] = "CODEX_HOME=" + shellQuote(home) + " codex resume " + id
	prefix := "dispatch.sh codex --account " + shellQuote(a.dispatch)
	row["dispatchResumeCmd"] = prefix + " --resume-id " + id + ` --prompt "..."`
	row["dispatchForkCmd"] = prefix + " --fork " + id + ` --prompt "..."`
}

func (s *Service) Sessions(slot, archived, query, cursor string, limit int) (M, error) {
	if archived != "" && archived != "0" && archived != "1" {
		return nil, wire.Bad("archived 应为 0 或 1")
	}
	if limit < 0 || limit > 100 {
		return nil, wire.Bad("每页对话数须为 1 至 100")
	}
	if slot == "" && cursor != "" {
		return nil, wire.Bad("请先选择一个账号再翻页")
	}
	accounts, err := s.sessionAccounts(slot)
	if err != nil {
		return nil, err
	}
	opts := rpc.ThreadListOptions{Archived: archived == "1", SearchTerm: query, Cursor: cursor, Limit: limit, SortKey: "updated_at", SortDirection: "desc"}
	pages := make([]M, len(accounts))
	failures := make([]error, len(accounts))
	var wg sync.WaitGroup
	for i, a := range accounts {
		select {
		case s.workers <- struct{}{}:
		case <-s.ctx.Done():
			wg.Wait()
			return nil, s.ctx.Err()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-s.workers }()
			home, e := s.P.Require(a.slot)
			if e == nil {
				pages[i], e = rpc.ListThreads(s.ctx, home, s.P.Bin, rpc.Timeout, opts)
			}
			failures[i] = e
		}()
	}
	wg.Wait()
	items, errs := []M{}, []M{}
	next := ""
	for i, a := range accounts {
		if err := failures[i]; err != nil {
			if slot != "" {
				return nil, err
			}
			_, message := wire.Public(err)
			failure := M{"error": message}
			a.attach(failure, "")
			errs = append(errs, failure)
			continue
		}
		for _, row := range pages[i]["data"].([]M) {
			a.attach(row, s.P.Slot(a.slot))
			items = append(items, row)
		}
		if slot != "" {
			next = wire.Str(pages[i]["nextCursor"])
		}
	}
	if slot == "" {
		slices.SortStableFunc(items, func(a, b M) int { return cmp.Compare(wire.Num(b["updatedAt"]), wire.Num(a["updatedAt"])) })
	}
	s.tagSessionAnomalies(items)
	return M{"items": items, "errors": errs, "nextCursor": next}, nil
}

func (s *Service) SessionDetail(slot, id string, includeTurns bool) (M, error) {
	home, err := s.P.Require(slot)
	if err != nil {
		return nil, err
	}
	return rpc.ReadThread(s.ctx, home, s.P.Bin, rpc.Timeout, id, includeTurns)
}

func (s *Service) RenameSession(slot, id, name string) (M, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	home, err := s.P.Require(slot)
	if err != nil {
		return nil, err
	}
	if err = rpc.RenameThread(s.ctx, home, s.P.Bin, rpc.Timeout, id, name); err != nil {
		return nil, err
	}
	return M{"ok": true}, nil
}

type threadMutation func(context.Context, string, string, time.Duration, string) error

func (s *Service) mutateSession(slot, id string, op threadMutation) (M, error) {
	if _, err := rpc.ThreadID(id); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	home, err := s.P.Require(slot)
	if err != nil {
		return nil, err
	}
	l, err := s.State.Lock()
	if err != nil {
		return nil, err
	}
	err = s.State.CheckLeases(map[string]string{slot: ""})
	l.Close() // Never hold the routing lock across an RPC.
	if err != nil {
		return nil, err
	}
	if err = op(s.ctx, home, s.P.Bin, rpc.Timeout, id); err != nil {
		return nil, err
	}
	return M{"ok": true}, nil
}

func (s *Service) ArchiveSession(slot, id string) (M, error) {
	return s.mutateSession(slot, id, rpc.ArchiveThread)
}
func (s *Service) UnarchiveSession(slot, id string) (M, error) {
	return s.mutateSession(slot, id, rpc.UnarchiveThread)
}
func (s *Service) DeleteSession(slot, id string) (M, error) {
	return s.mutateSession(slot, id, rpc.DeleteThread)
}
