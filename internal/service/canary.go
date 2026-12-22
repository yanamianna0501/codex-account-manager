package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/dispatch"
	"github.com/yanamianna0501/codex-account-manager/internal/lock"
	"github.com/yanamianna0501/codex-account-manager/internal/metrics"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/proc"
	"github.com/yanamianna0501/codex-account-manager/internal/rpc"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

const canaryVersion = "canary-v1"

var canaryTasks = map[string]string{
	"ciallo":     "Ciallo",
	"pelican":    "Output ONLY a complete self-contained <svg viewBox=\"0 0 800 600\">...</svg> drawing of a pelican riding a bicycle. Clearly show both wheels, spokes, frame, handlebars, seat, pedals, chain and the pelican's beak, pouch, wings, body, legs and feet. Use SVG shapes, paths and presentation attributes only. No scripts, styles, external assets, prose or Markdown.",
	"candy":      "Distribute 12 identical candies among four distinct children. Each gets at least one and at most five. How many distributions? Reply with the decimal integer only.",
	"constraint": `Sort the digits 1,2,3 so 2 precedes 1 and 3 comes last. Return only a JSON object with exactly one key "order" containing that integer array.`,
	"code":       "Trace Python. Reply with only the printed integer.\nx = 0\nfor n in [3, 0, -2, 4]:\n    if n:\n        x = 2*x + n\nprint(x)",
}

func validTask(task string) bool { _, ok := canaryTasks[task]; return ok }

var cialloSignature = regexp.MustCompile(`\(\s*∠\s*[・·.．]?\s*ω\s*[<＜]\s*\)\s*⌒\s*[☆★]?`)

func canaryScore(task, answer string) bool {
	answer = strings.TrimSpace(answer)
	switch task {
	case "ciallo":
		return cialloSignature.MatchString(answer)
	case "pelican":
		_, m := sanitizeSVG(answer)
		return m.passed()
	case "candy":
		return answer == "85"
	case "code":
		return answer == "12"
	case "constraint":
		// Compact syntax comparison also rejects duplicate keys, coercion and extra data.
		var b bytes.Buffer
		return json.Compact(&b, []byte(answer)) == nil && b.String() == `{"order":[2,1,3]}`
	}
	return false
}

type canaryRequest struct{ slot, home, bin, mode, task, effort string }
type canaryResult struct {
	metrics.Observation
	pass          *bool
	thread        string
	svg           string
	image         *SVGMetrics
	cleanupFailed bool
}
type canaryRunner func(context.Context, canaryRequest) canaryResult

// Only a final agent_message enters the deterministic validator. Ignore all
// other text, including diagnostics and reasoning. Never return CLI output.
func readCanary(r io.Reader, task string) canaryResult {
	var result canaryResult
	scanner := bufio.NewScanner(io.LimitReader(r, 2<<20))
	scanner.Buffer(nil, 2<<20)
	for scanner.Scan() {
		var ev struct {
			Type     string        `json:"type"`
			Thread   string        `json:"thread_id"`
			Duration *int64        `json:"duration_ms"`
			Model    string        `json:"model"`
			Effort   string        `json:"reasoning_effort"`
			Usage    metrics.Usage `json:"usage"`
			Item     struct {
				Type string `json:"type"`
			} `json:"item"`
		}
		if json.Unmarshal(scanner.Bytes(), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "thread.started":
			if result.thread == "" {
				result.thread, _ = rpc.ThreadID(ev.Thread)
			}
		case "item.completed":
			if ev.Item.Type == "agent_message" {
				var msg struct {
					Item struct {
						Text string `json:"text"`
					} `json:"item"`
				}
				if json.Unmarshal(scanner.Bytes(), &msg) == nil {
					var passed bool
					if task == "pelican" {
						svg, m := sanitizeSVG(msg.Item.Text)
						result.svg, result.image = svg, &m
						passed = m.passed()
					} else {
						passed = canaryScore(task, msg.Item.Text)
					}
					result.pass = &passed
				}
			}
		case "turn.started", "turn.completed", "response.completed":
			if ev.Model != "" {
				result.Observed = metrics.Label(ev.Model)
				result.Evidence = "response"
			}
			if ev.Effort != "" {
				result.ObservedEffort = ev.Effort
				result.Evidence = "response"
			}
			if ev.Type == "turn.completed" {
				done := true
				result.Completed = &done
				result.Usage = ev.Usage
				result.Duration = ev.Duration
			}
		}
	}
	if scanner.Err() != nil || result.Completed == nil {
		return canaryResult{thread: result.thread}
	}
	return result
}

func runCanary(ctx context.Context, q canaryRequest) canaryResult {
	if !validTask(q.task) || !validCanaryEffort(q.effort) || ctx.Err() != nil {
		return canaryResult{}
	}
	dir, e := os.MkdirTemp("", "cam-canary-*")
	if e != nil {
		return canaryResult{}
	}
	defer os.RemoveAll(dir)
	work := filepath.Join(dir, "work")
	if os.Mkdir(work, 0700) != nil {
		return canaryResult{}
	}
	var cmd *exec.Cmd
	var rollouts *probeRollouts
	switch q.mode {
	case "direct":
		args := []string{"exec", "--sandbox", "read-only", "--skip-git-repo-check", "--json"}
		rollouts = snapshotRollouts(q.home)
		if rollouts == nil {
			args = append(args, "--ephemeral")
		} else {
			defer rollouts.root.Close()
			args = append(args, "-c", `history.persistence="none"`, "-c", "log_dir="+strconv.Quote(filepath.Join(dir, "logs")))
		}
		if q.effort != "" {
			args = append(args, "-c", "model_reasoning_effort="+strconv.Quote(q.effort))
		}
		cmd = exec.Command(q.bin, append(args, "-")...)
	case "dispatch":
		args := []string{"codex", "--account", q.slot, "--mode", "ro", "--ephemeral", "--no-failover", "--json"}
		if q.effort != "" {
			args = append(args, "--effort", q.effort)
		}
		cmd = exec.Command("dispatch.sh", append(args, "--prompt", "-")...)
	default:
		return canaryResult{}
	}
	cmd.Dir = work
	cmd.Env = append(cmd.Environ(), "CODEX_HOME="+q.home, "CODEX_BIN="+q.bin, "CODEX_SQLITE_HOME="+dir, "CODEX_DISABLE_AUTO_LOGS=1", "XDG_CACHE_HOME="+filepath.Join(dir, "cache"))
	child, e := proc.Start(cmd)
	if e != nil {
		return canaryResult{}
	}
	defer child.Close()
	stop := context.AfterFunc(ctx, child.Close)
	defer stop()
	_, e = io.WriteString(child.In, canaryTasks[q.task]+"\n")
	child.In.Close()
	result := readCanary(child.Out, q.task)
	if e != nil || result.pass == nil || child.Code() != 0 || ctx.Err() != nil {
		result = canaryResult{thread: result.thread}
	}
	child.Close()
	if rollouts != nil {
		if err := rollouts.finish(result.thread, &result); err != nil && !os.IsNotExist(err) {
			result.cleanupFailed = true
		}
	}
	result.thread = ""
	return result
}

type canaryManager struct {
	mu       sync.Mutex
	wg       sync.WaitGroup
	jobs     []*canaryJob
	running  int
	released chan struct{}
	closed   bool
	runner   canaryRunner
}
type canaryJob struct {
	id, mode, task, effort, status string
	total                          int
	cancel                         context.CancelFunc
	results                        []M
}

func (m *canaryManager) shutdown() {
	m.mu.Lock()
	m.closed = true
	for _, j := range m.jobs {
		j.cancel()
	}
	m.mu.Unlock()
	m.wg.Wait()
}

func (j *canaryJob) view() M {
	return M{"id": j.id, "mode": j.mode, "task": j.task, "effective_effort": j.effort,
		"status": j.status, "total": j.total, "completed": len(j.results), "results": append([]M{}, j.results...)}
}

func (s *Service) CanaryJob(id string, cancel bool) (M, error) {
	m := &s.canary
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.jobs {
		if j.id == id {
			if cancel && j.status == "running" {
				j.status = "cancelling"
				j.cancel()
			}
			return j.view(), nil
		}
	}
	return nil, os.ErrNotExist
}

// Single-slot and batch requests share one admission queue and cancellation API.
func (s *Service) StartCanary(only string, b M) (M, error) {
	mode, task, effort := "direct", "pelican", "default"
	var names []string
	for k, v := range b {
		switch k {
		case "mode":
			mode = wire.Str(v)
		case "task":
			task = wire.Str(v)
		case "effort":
			var ok bool
			effort, ok = v.(string)
			if !ok || effort != "default" && !validCanaryEffort(effort) {
				return nil, wire.Bad("推理强度无效")
			}
		case "slots":
			if only != "" {
				return nil, wire.Bad("单槽检测不能指定其他槽位")
			}
			var e error
			names, e = dispatch.Names(v)
			if e != nil || len(names) == 0 || len(names) > 100 {
				return nil, wire.Bad("请选择 1 至 100 个槽位")
			}
		default:
			return nil, wire.Bad("仅支持固定检测任务和运行模式")
		}
	}
	if mode != "direct" && mode != "dispatch" || task != "all" && !validTask(task) {
		return nil, wire.Bad("检测模式或任务无效")
	}
	slots, e := s.diagnosticSlots(nil, only)
	if e != nil {
		return nil, e
	}
	if only == "" {
		choices := map[string]diagnosticSlot{}
		for _, slot := range slots {
			choices[slot.name] = slot
		}
		selected := []diagnosticSlot{}
		if names == nil {
			for _, slot := range slots {
				if !slot.disabled && !slot.busy {
					selected = append(selected, slot)
				}
			}
		} else {
			for _, name := range names {
				slot, ok := choices[name]
				if !ok {
					return nil, wire.Bad("请选择有效的真实槽位")
				}
				selected = append(selected, slot)
			}
		}
		slots = selected
	}
	if len(slots) == 0 || len(slots) > 100 {
		return nil, wire.Conflict("请选择 1 至 100 个可用槽位")
	}
	if only != "" && slots[0].busy {
		return nil, wire.Conflict("存在活跃或未知租约，已跳过检测")
	}
	cfg, e := s.settings(nil)
	if e != nil {
		return nil, e
	}
	// Resolve once for the whole job. "all" contains only the three non-pelican tasks.
	if effort == "default" {
		effort = ""
		if task == "pelican" {
			effort = cfg.PelicanEffort
		}
	}
	m := &s.canary
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || s.ctx.Err() != nil {
		return nil, wire.Conflict("服务正在关闭")
	}
	if mode == "dispatch" && m.runner == nil {
		if _, e := exec.LookPath("dispatch.sh"); e != nil {
			return nil, wire.Conflict("未找到 dispatch.sh，请检查 PATH")
		}
	}
	if len(m.jobs) >= 32 {
		for i, j := range m.jobs {
			if j.status == "completed" || j.status == "cancelled" {
				m.jobs = append(m.jobs[:i], m.jobs[i+1:]...)
				break
			}
		}
		if len(m.jobs) >= 32 {
			return nil, wire.Conflict("检测任务过多，请稍后再试")
		}
	}
	ctx, cancel := context.WithCancel(s.ctx)
	j := &canaryJob{id: paths.Random(), mode: mode, task: task, effort: effort, status: "running", total: len(slots), cancel: cancel}
	m.jobs = append(m.jobs, j)
	m.wg.Add(1)
	go s.processCanary(ctx, j, slots, cfg.Concurrency)
	return j.view(), nil
}

func (s *Service) processCanary(ctx context.Context, j *canaryJob, slots []diagnosticSlot, workers int) {
	m := &s.canary
	defer m.wg.Done()
	defer j.cancel()
	queue := make(chan diagnosticSlot, len(slots))
	for _, slot := range slots {
		queue <- slot
	}
	close(queue)
	var wg sync.WaitGroup
	for range min(workers, len(slots)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for slot := range queue {
				if ctx.Err() != nil {
					break
				}
				result := s.probeSlot(ctx, j, slot)
				m.mu.Lock()
				j.results = append(j.results, result)
				m.mu.Unlock()
			}
		}()
	}
	wg.Wait()
	m.mu.Lock()
	j.status = "completed"
	if ctx.Err() != nil {
		j.status = "cancelled"
	}
	m.mu.Unlock()
}

// Reserve before starting the first task. Failed attempts, cancellations and
// timeouts consume the reservation so retries cannot bypass the daily limit.
func (s *Service) reserve(ctx context.Context, slot diagnosticSlot, cost int) (degradationSettings, func(), error) {
	m := &s.canary
	for {
		if ctx.Err() != nil {
			return degradationSettings{}, nil, wire.Conflict("检测已取消")
		}
		var cfg degradationSettings
		var held, lane *os.File
		m.mu.Lock()
		if m.released == nil {
			m.released = make(chan struct{})
		}
		released := m.released
		if m.running > 0 {
			current, e := s.settings(nil)
			if e != nil {
				m.mu.Unlock()
				return cfg, nil, e
			}
			if m.running >= current.Concurrency {
				m.mu.Unlock()
				select {
				case <-ctx.Done():
				case <-released:
				case <-time.After(2 * time.Second):
				}
				continue
			}
		}
		err := s.diagnostics(func(h *degradationHistory, c degradationSettings) (bool, error) {
			cfg = c
			if m.running >= cfg.Concurrency {
				return false, nil
			}
			if ctx.Err() != nil {
				return false, wire.Conflict("检测已取消")
			}
			now := time.Now().UnixMilli()
			if h.Used+cost > c.Budget {
				return false, wire.Conflict("今日检测预算不足")
			}
			if now-h.Last[slot.id] < int64(c.Cooldown)*1000 {
				return false, wire.Conflict("该槽位仍在检测冷却期")
			}
			var e error
			held, e = lock.Acquire(filepath.Join(s.P.Manager, "canary-"+slot.id+".flock"), false)
			if e != nil {
				return false, wire.Conflict("该槽位正在检测或无法加锁")
			}
			// Separate managers sharing a cache also share the same capacity.
			for i := range c.Concurrency {
				lane, e = lock.Acquire(filepath.Join(s.P.Manager, "canary-worker-"+strconv.Itoa(i)+".flock"), false)
				if e == nil {
					break
				}
			}
			if e != nil {
				return false, wire.Conflict("检测并发已满或并发锁不可用")
			}
			h.Used += cost
			h.Last[slot.id] = now
			return true, nil
		})
		if err == nil && held != nil {
			m.running++
		}
		m.mu.Unlock()
		if err != nil {
			if lane != nil {
				lane.Close()
			}
			if held != nil {
				held.Close()
			}
			return cfg, nil, err
		}
		if held != nil {
			return cfg, func() {
				lane.Close()
				held.Close()
				m.mu.Lock()
				m.running--
				close(m.released)
				m.released = make(chan struct{})
				m.mu.Unlock()
			}, nil
		}
		select {
		case <-ctx.Done():
		case <-released:
		case <-time.After(2 * time.Second):
		}
	}
}

func (s *Service) checkCanary(slot diagnosticSlot) error {
	current, e := s.diagnosticSlots(nil, slot.name)
	if e != nil || current[0].scope != slot.scope {
		return wire.Conflict("槽位或账号已变化，已跳过检测")
	}
	if current[0].busy {
		return wire.Conflict("存在活跃或未知租约，已跳过检测")
	}
	return s.State.CheckLeases(map[string]string{slot.name: slot.id})
}

func (s *Service) probeSlot(ctx context.Context, j *canaryJob, slot diagnosticSlot) M {
	result := M{"slot": slot.name, "mode": j.mode, "status": "skipped"}
	skip := func(e error) M { result["status"] = "skipped"; _, result["message"] = wire.Public(e); return result }
	home, e := s.P.Require(slot.name)
	if e != nil {
		return skip(e)
	}
	if e = s.checkCanary(slot); e != nil {
		return skip(e)
	}
	tasks := []string{j.task}
	if j.task == "all" {
		tasks = []string{"candy", "constraint", "code"}
	}
	cfg, release, e := s.reserve(ctx, slot, len(tasks))
	if e != nil {
		return skip(e)
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.Timeout)*time.Second)
	defer cancel()
	runner := s.canary.runner
	if runner == nil {
		runner = runCanary
	}
	result["status"] = "completed"
	records := []degradationRecord{}
	for _, task := range tasks {
		if e = s.checkCanary(slot); e != nil {
			return skip(e)
		}
		config, _ := s.Config.Get(slot.name, false)
		quick := wire.Obj(config["quick"])
		start := time.Now()
		var response canaryResult
		if ctx.Err() == nil {
			response = runner(ctx, canaryRequest{slot.name, home, s.P.Bin, j.mode, task, j.effort})
		}
		duration := time.Since(start).Milliseconds()
		current, err := s.diagnosticSlots(nil, slot.name)
		if err != nil || current[0].scope != slot.scope {
			return skip(wire.Conflict("检测期间账号或槽位已改变，结果已丢弃"))
		}
		r := degradationRecord{Observation: response.Observation, ID: wire.Hash(j.id + slot.id + task), Scope: slot.scope, Source: "canary", Version: canaryVersion, Task: task, Pass: response.pass}
		r.At = time.Now().UnixMilli()
		if r.Duration == nil {
			r.Duration = &duration
		}
		if task == "pelican" {
			r.SVGMetrics = response.image
			if r.SVGMetrics == nil {
				r.SVGMetrics = &SVGMetrics{}
			}
		}
		r.Mode = j.mode
		r.Model, r.Effort = wire.Str(quick["model"]), j.effort
		if r.Effort == "" {
			r.Effort = wire.Str(quick["model_reasoning_effort"])
		}
		if r.Provider == "" {
			r.Provider = wire.Str(quick["model_provider"])
		}
		r.Outcome = "ok"
		switch {
		case ctx.Err() == context.DeadlineExceeded:
			r.Outcome = "timeout"
			r.Pass = nil
		case ctx.Err() != nil:
			r.Outcome = "cancelled"
			r.Pass = nil
		case r.Pass == nil:
			r.Outcome = "error"
		case !*r.Pass:
			r.Outcome = "failed"
		}
		r.Clean()
		e = s.diagnostics(func(h *degradationHistory, _ degradationSettings) (bool, error) {
			if r.SVGMetrics != nil && r.Valid {
				if err := s.saveSVG(r.ArtifactID, response.svg); err != nil {
					return false, err
				}
			}
			return h.add([]degradationRecord{r}), nil
		})
		if e != nil {
			result["status"] = "error"
			result["message"] = "结果无法保存，已停止"
			return result
		}
		records = append(records, r)
		result["records"] = records
		if response.cleanupFailed {
			result["status"] = "error"
			result["message"] = "无法确认临时检测记录已清理，已停止后续检测"
			break
		}
		if r.Pass == nil {
			result["status"] = r.Outcome
			break
		}
	}
	return result
}
