// Package service serializes slot mutations and schedules bounded CLI probes.
package service

import (
	"context"
	"math"
	"os"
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
	id      string
	expires time.Time
	done    chan struct{}
	history *ProbeHistory
	data    M
}

type Service struct {
	P       paths.Paths
	State   dispatch.State
	Config  tomlcfg.Store
	Logins  *rpc.LoginSessionManager
	records switchstate.Store
	ctx     context.Context
	cancel  context.CancelFunc
	// Lock order: runMu, mu, state.flock, config lock.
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
	s.probe = func(slot string, min float64) M {
		home, e := p.Require(slot)
		if e != nil {
			return M{"loggedIn": nil, "warning": "无法读取槽位，请检查目录和配置权限"}
		}
		return rpc.Probe(ctx, home, p.Bin, rpc.Timeout, min)
	}
	s.balance = loadBalance(p)
	if s.balance["enabled"] == true {
		s.startWorker()
	}
	return s
}

func (s *Service) Close() {
	s.cancel()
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
	go func() {
		defer close(j.done)
		select {
		case s.workers <- struct{}{}:
			defer func() { <-s.workers }()
		case <-s.ctx.Done():
			return
		}
		j.data = h.Observe(s.probe(name, h.minimum()))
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
	for i, item := range slots {
		item["command"] = command(wire.Str(item["home"]))
		cfg, e := s.Config.Get(wire.Str(item["canonical"]), false)
		if e != nil {
			cfg = M{"quick": M{}, "error": "无法读取配置"}
		}
		item["config"] = cfg
		<-jobs[i].done
		for k, v := range jobs[i].data {
			if _, ok := item[k]; !ok {
				item[k] = v
			}
		}
	}
	<-s.versionDone
	result["version"] = s.version
	if only != "" {
		return slots[0], nil
	}
	result["duplicateGroups"] = duplicates(slots)
	result["autoBalance"] = s.Balance()
	return result, nil
}
