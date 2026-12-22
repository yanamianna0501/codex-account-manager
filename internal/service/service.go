// Package service serializes slot mutations and schedules bounded CLI probes.
package service

import (
	"context"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/dispatch"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/rpc"
	"github.com/yanamianna0501/codex-account-manager/internal/switchstate"
	"github.com/yanamianna0501/codex-account-manager/internal/tomlcfg"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

type job struct {
	id            string
	expires       time.Time
	done          chan struct{}
	history       *ProbeHistory
	data          M
	age           ageObservation
	verified      string
	auth          os.FileInfo
	authErr       error
	historyFailed bool
	sample        quotaSample
}

type Service struct {
	scanMu  sync.Mutex
	scans   map[string]*rpc.RolloutMetrics
	canary  canaryManager
	P       paths.Paths
	State   dispatch.State
	Config  tomlcfg.Store
	Logins  *rpc.LoginSessionManager
	records switchstate.Store
	ctx     context.Context
	cancel  context.CancelFunc
	// Lock order: runMu, mu, state.flock, config or account metadata lock.
	mu           sync.Mutex
	cache        map[string]*job
	workers      chan struct{}
	probe        func(string, float64) M
	ttl          time.Duration
	version      string
	versionDone  chan struct{}
	runMu        sync.Mutex
	balance      M
	wake         chan struct{}
	worker       sync.Once
	bg           sync.WaitGroup
	intervalUnit time.Duration
	pollStop     chan struct{}
	pollSeconds  int
	pollRevision uint64
}

func New(p paths.Paths) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{
		P:            p,
		State:        dispatch.New(p),
		Config:       tomlcfg.Store{P: p},
		records:      switchstate.Store{P: p},
		ctx:          ctx,
		cancel:       cancel,
		cache:        map[string]*job{},
		workers:      make(chan struct{}, 4),
		ttl:          time.Minute,
		wake:         make(chan struct{}, 1),
		intervalUnit: time.Second,
	}
	s.Logins = rpc.NewLogins(p, s.Invalidate)
	s.Logins.OnLogin = s.recordLogin
	s.Logins.OnAuthenticated = s.loginCompleted
	s.probe = func(slot string, min float64) M {
		home, e := p.Require(slot)
		if e != nil {
			return M{"loggedIn": nil, "warning": "无法读取槽位，请检查目录和配置权限"}
		}
		return rpc.Probe(ctx, home, p.Bin, rpc.Timeout, min)
	}
	s.balance = loadBalance(p)
	s.configurePoll(s.Alerts()["backgroundPollSec"].(int))
	if s.balance["enabled"] == true {
		s.startWorker()
	}
	return s
}

func (s *Service) Close() {
	s.cancel()
	s.canary.shutdown()
	// Synchronize with worker creation before waiting.
	s.runMu.Lock()
	s.runMu.Unlock()
	s.bg.Wait()
	s.Logins.Shutdown()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.cache {
		<-j.done
	}
	if s.versionDone != nil {
		<-s.versionDone
	}
}

func (s *Service) wait(slot string) {
	if j := s.cache[slot]; j != nil {
		<-j.done
	}
}

func (s *Service) invalidate(slot string) { s.wait(slot); delete(s.cache, slot) }
func (s *Service) Invalidate(slot string) { s.mu.Lock(); defer s.mu.Unlock(); s.invalidate(slot) }
func (s *Service) schedule(item M, refresh, automatic bool, min float64) *job {
	name, id := wire.Str(item["canonical"]), wire.Str(item["identity"])
	h := &ProbeHistory{switched: min}
	if prev := s.cache[name]; prev != nil {
		if prev.id == id && prev.history.switched == min {
			select {
			case <-prev.done:
			default:
				return prev
			}
			h = prev.history
			now := time.Now()
			if !refresh && now.Before(prev.expires) || (automatic || !refresh) && now.Before(h.retry) {
				if prev.data["quotaSource"] != "rollout_cache" || validSnapshot(prev.data, min) {
					return prev
				}
			}
		} else {
			<-prev.done
		}
	}
	j := &job{id: id, expires: time.Now().Add(s.ttl), done: make(chan struct{}), history: h}
	s.cache[name] = j
	home := ""
	if item["slot"] == name && item["symlink"] != true {
		home = wire.Str(item["home"])
	}
	go func() {
		defer close(j.done)
		select {
		case s.workers <- struct{}{}:
			defer func() { <-s.workers }()
		case <-s.ctx.Done():
			return
		}
		// Only metadata is used to detect replacement during or after account/read.
		if path, e := s.P.Require(name); e == nil {
			j.auth, j.authErr = os.Lstat(filepath.Join(path, "auth.json"))
		} else {
			j.authErr = e
		}
		raw := s.probe(name, h.minimum())
		if raw["loggedIn"] == true && raw["stale"] != true {
			j.verified = accountDigest(raw)
		}
		j.data = h.Observe(raw)
		if liveQuota(j.data) && raw["stale"] != true && accountDigestRE.MatchString(j.verified) {
			j.sample = sampleQuota(j.data, time.Now().Unix())
			if j.sample.FiveUsed != nil || j.sample.WeekUsed != nil {
				_, err := s.history(j.verified, j.sample)
				j.historyFailed = err != nil
			}
		}
		j.age = h.observeAge(raw, j.data, home)
	}()
	return j
}

func (s *Service) plan(refresh bool, only string, automatic bool) (M, []*job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, e := s.State.Lock()
	if e != nil {
		return nil, nil, e
	}
	result, e := s.State.Snapshot(true)
	if e != nil {
		l.Close()
		return nil, nil, e
	}
	cutoffs, warning, e := s.records.Snapshot()
	l.Close()
	floor := 0.0
	if e != nil {
		floor = math.Inf(1)
		warning = "无法读取账号切换记录，已暂停使用离线快照。"
	}
	result["switchWarning"] = warning
	result["pollRevision"] = s.pollRevision
	slots := result["slots"].([]M)
	if only != "" {
		if _, e := s.P.Require(only); e != nil {
			return nil, nil, e
		}
		filtered := []M{}
		for _, item := range slots {
			if item["slot"] == only || item["canonical"] == only {
				filtered = append(filtered, item)
			}
		}
		if len(filtered) == 0 {
			return nil, nil, os.ErrNotExist
		}
		slots = filtered
		result["slots"] = slots
	}
	if s.versionDone == nil {
		s.versionDone = make(chan struct{})
		go func() {
			defer close(s.versionDone)
			s.workers <- struct{}{}
			defer func() { <-s.workers }()
			s.version = rpc.Version(s.ctx, s.P.Bin)
		}()
	}
	jobs := make([]*job, len(slots))
	for i, item := range slots {
		min, ok := cutoffs[wire.Str(item["canonical"])]
		if !ok {
			min = floor
		}
		if s.Logins.Active(map[string]string{wire.Str(item["canonical"]): ""}) {
			min = math.Inf(1)
		}
		jobs[i] = s.schedule(item, refresh, automatic, min)
	}
	return result, jobs, nil
}

var simple = regexp.MustCompile(`^[a-zA-Z0-9_@%+=:,./-]+$`)

func command(home string) string {
	if runtime.GOOS == "windows" {
		return "$env:CODEX_HOME='" + strings.ReplaceAll(home, "'", "''") + "'; codex"
	}
	if !simple.MatchString(home) {
		home = "'" + strings.ReplaceAll(home, "'", "'\"'\"'") + "'"
	}
	return "CODEX_HOME=" + home + " codex"
}

func (s *Service) Overview(refresh bool, only string, automatic bool) (M, error) {
	result, jobs, e := s.plan(refresh, only, automatic)
	if e != nil {
		return nil, e
	}
	slots := result["slots"].([]M)
	observations := make([]ageObservation, 0, len(jobs))
	for i, item := range slots {
		item["command"] = command(wire.Str(item["home"]))
		cfg, e := s.Config.Get(wire.Str(item["canonical"]), false)
		if e != nil {
			cfg = M{"quick": M{}, "error": "无法读取配置"}
		}
		item["config"] = cfg
		<-jobs[i].done
		if jobs[i].age.key != "" {
			observations = append(observations, jobs[i].age)
		}
		for k, v := range jobs[i].data {
			if _, ok := item[k]; !ok && k != "accountAge" && k != "accountName" && k != "accountRef" && k != "accountMeta" && k != "quotaAlerts" {
				item[k] = v
			}
		}
	}
	// Resolve after merging every slot, including duplicates. Dates and day
	// counts stay fresh even when the underlying probe is served from cache.
	ages, err := s.updateAges(observations...)
	if err != nil {
		result["ageWarning"] = "无法读取或保存账号存活日期，请检查配置目录和 account_ages.json。"
	}
	if err := s.attachAccountNames(slots, jobs); err != nil {
		result["nameWarning"] = "无法读取或保存账号显示名，暂时使用自动显示名。请检查配置目录和 account_names.json。"
	}
	if err := s.attachAccountMeta(slots, jobs); err != nil {
		result["metaWarning"] = "无法读取账号备注，已保留原文件。请检查配置目录和 account_meta.json。"
	}
	if err := s.updateSlotAccountIndex(slots, jobs, only); err != nil {
		result["indexWarning"] = "无法更新跨工具账号索引，概览仍可正常使用。"
	}
	now := time.Now()
	for i, j := range jobs {
		if r, ok := ages[j.age.key]; ok {
			if age := r.view(now); age != nil {
				slots[i]["accountAge"] = age
			}
		}
	}
	dispatch.Availability(result)
	s.attachAlerts(result, slots, jobs, now.Unix())
	s.attachDegradation(slots)
	<-s.versionDone
	result["version"] = s.version
	if only != "" {
		return slots[0], nil
	}
	result["duplicateGroups"] = duplicates(slots)
	result["autoBalance"] = s.Balance()
	return result, nil
}

// RoutingState never schedules or waits for a probe. Use only unexpired,
// completed evidence for the same physical directory and account epoch.
func (s *Service) RoutingState() (M, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, e := s.State.Lock()
	if e != nil {
		return nil, e
	}
	defer l.Close()
	data, e := s.State.Snapshot(true)
	if e != nil {
		return nil, e
	}
	cutoffs, _, err := s.records.Snapshot()
	slots := data["slots"].([]M)
	for _, item := range slots {
		name := wire.Str(item["canonical"])
		j := s.cache[name]
		if err != nil || j == nil || j.id != item["identity"] || time.Now().After(j.expires) {
			continue
		}
		select {
		case <-j.done:
			if j.history.switched == cutoffs[name] {
				for _, k := range []string{"loggedIn", "rateLimits", "ordinaryUsageAllowed", "quotaSource", "stale", "probeError"} {
					item[k] = j.data[k]
				}
			}
		default:
		}
	}
	dispatch.Availability(data)
	for i, item := range slots {
		view := M{}
		for _, k := range []string{"slot", "canonical", "aliases", "activeLeaseCount", "unknownLeaseCount", "leaseStatus", "activeLeases", "leaseDiagnostics", "cooldown", "disabled"} {
			view[k] = item[k]
		}
		slots[i] = view
	}
	data["autoBalance"] = maps.Clone(s.balance)
	data["pollRevision"] = s.pollRevision
	return data, nil
}

func (s *Service) SwitchJournal(limit int) (M, error) {
	items, err := s.records.Journal(limit)
	if err != nil {
		return nil, err
	}
	return M{"entries": items}, nil
}
