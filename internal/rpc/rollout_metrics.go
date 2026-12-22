package rpc

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/metrics"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

// RolloutMetrics belongs to one physical slot. No shared cursor with Rollout.
// Only complete lines advance a turn. Never retain partial JSON or message bodies.
type RolloutMetrics struct{ files map[string]*turnCursor }
type turnCursor struct {
	info              os.FileInfo
	offset            int64
	skipping          bool
	session, provider string
	start             int64
	turn              metrics.Observation
}
type TurnMetric struct {
	ID string
	metrics.Observation
}

type usageFields struct {
	metrics.Usage
	ReasoningOutput *int64 `json:"reasoning_output_tokens"`
	OutputDetails   struct {
		Reasoning *int64 `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
	InputDetails struct {
		Cached *int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
}
type responseFields struct {
	Model           string `json:"model"`
	Effort          string `json:"effort"`
	ReasoningEffort string `json:"reasoning_effort"`
	Reasoning       struct {
		Effort string `json:"effort"`
	} `json:"reasoning"`
	Tier     string       `json:"service_tier"`
	Provider string       `json:"provider"`
	Usage    *usageFields `json:"usage"`
}
type rolloutLine struct {
	Type      string    `json:"type"`
	Timestamp time.Time `json:"timestamp"`
	Payload   struct {
		responseFields
		Type           string         `json:"type"`
		ID             string         `json:"id"`
		Session        string         `json:"session_id"`
		ModelProvider  string         `json:"model_provider"`
		ModelEffort    string         `json:"model_reasoning_effort"`
		Observed       string         `json:"observed_model"`
		ObservedEffort string         `json:"observed_effort"`
		Response       responseFields `json:"response"`
		Info           struct {
			Last *usageFields `json:"last_token_usage"`
		} `json:"info"`
	} `json:"payload"`
}

func firstField(values ...string) string {
	for _, s := range values {
		if s != "" {
			return metrics.Label(s)
		}
	}
	return ""
}

func (c *turnCursor) parse(line []byte) *TurnMetric {
	var row rolloutLine
	if json.Unmarshal(line, &row) != nil {
		return nil
	}
	p := row.Payload
	at := row.Timestamp.UnixMilli()
	m := &c.turn
	switch row.Type {
	case "session_meta":
		if id, e := ThreadID(p.ID); e == nil {
			c.session = id
		} else if id, e := ThreadID(p.Session); e == nil {
			c.session = id
		}
		c.provider = firstField(p.ModelProvider, p.Provider)
		return nil
	case "turn_context":
		if c.start == 0 {
			c.start = at
		}
		m.Model = metrics.Label(p.Model)
		m.Effort = firstField(p.Effort, p.ReasoningEffort, p.ModelEffort, p.Reasoning.Effort)
		m.Tier = metrics.Label(p.Tier)
		m.Provider = firstField(p.ModelProvider, p.Provider, c.provider)
		return nil
	case "event_msg", "response_item", "response.completed", "response":
	default:
		return nil
	}
	switch p.Type {
	case "task_started", "turn_started":
		*m = metrics.Observation{Provider: c.provider}
		c.start = at
		return nil
	case "token_count", "task_complete", "turn_complete", "turn_completed", "turn_aborted", "task_aborted", "response", "response_completed", "response.completed", "model_response", "message", "agent_message":
	default:
		if row.Type != "response.completed" && row.Type != "response" {
			return nil
		}
	}
	if model := firstField(p.Observed, p.Response.Model, p.Model); model != "" {
		m.Observed = model
	}
	if effort := firstField(p.ObservedEffort, p.Response.Effort, p.Response.ReasoningEffort, p.Response.Reasoning.Effort, p.Effort, p.ReasoningEffort, p.Reasoning.Effort); effort != "" {
		m.ObservedEffort = effort
	}
	if m.Observed != "" || m.ObservedEffort != "" {
		m.Evidence = "response"
	}
	m.Provider = firstField(m.Provider, p.Response.Provider, p.Provider, c.provider)
	m.Tier = firstField(m.Tier, p.Response.Tier, p.Tier)
	// Cumulative totals across turns cannot serve as a per-turn baseline.
	u := p.Info.Last
	if u == nil {
		u = p.Response.Usage
	}
	if u == nil {
		u = p.Usage
	}
	if u != nil {
		m.Usage = u.Usage
		if m.Reasoning == nil {
			m.Reasoning = u.ReasoningOutput
		}
		if m.Reasoning == nil {
			m.Reasoning = u.OutputDetails.Reasoning
		}
		if m.Cached == nil {
			m.Cached = u.InputDetails.Cached
		}
	}
	switch p.Type {
	case "task_complete", "turn_complete", "turn_completed", "turn_aborted", "task_aborted":
	default:
		return nil
	}
	completed := !strings.HasSuffix(p.Type, "aborted")
	m.Completed = &completed
	m.At = at
	m.Session = c.session
	if c.start > 0 && at >= c.start {
		d := at - c.start
		m.Duration = &d
	}
	m.Clean()
	result := &TurnMetric{Observation: *m}
	*m = metrics.Observation{}
	c.start = 0
	return result
}

func (r *RolloutMetrics) Scan(home string) []TurnMetric {
	type candidate struct {
		path string
		info os.FileInfo
	}
	var files []candidate
	dirs := []string{filepath.Join(home, "sessions")}
	// Prefer recent date directories, with independent entry, file and byte caps.
	left := 8192
	for len(dirs) > 0 && left > 0 {
		dir := dirs[len(dirs)-1]
		dirs = dirs[:len(dirs)-1]
		names, _ := paths.DirNames(dir, left)
		left -= len(names) + 1
		for _, name := range names {
			path := filepath.Join(dir, name)
			f, e := os.Lstat(path)
			if e != nil {
				continue
			}
			if f.IsDir() && !paths.Link(path) {
				dirs = append(dirs, path)
			} else if f.Mode().IsRegular() && strings.HasPrefix(name, "rollout-") && strings.HasSuffix(name, ".jsonl") {
				files = append(files, candidate{path, f})
			}
		}
	}
	slices.SortFunc(files, func(a, b candidate) int { return b.info.ModTime().Compare(a.info.ModTime()) })
	next := map[string]*turnCursor{}
	var out []TurnMetric
	remaining := int64(8 << 20)
	for _, file := range files[:min(len(files), 32)] {
		c := r.files[file.path]
		if c == nil || !os.SameFile(c.info, file.info) || c.offset > file.info.Size() || c.offset == file.info.Size() && c.info.ModTime() != file.info.ModTime() {
			c = &turnCursor{}
		}
		c.info = file.info
		next[file.path] = c
		if remaining <= 0 || c.offset == file.info.Size() {
			continue
		}
		f, e := paths.Open(file.path, os.O_RDONLY)
		if e != nil {
			continue
		}
		opened, e := f.Stat()
		if e != nil || !os.SameFile(opened, file.info) {
			f.Close()
			continue
		}
		if c.session == "" {
			name := strings.TrimSuffix(filepath.Base(file.path), ".jsonl")
			if len(name) >= 36 {
				c.session, _ = ThreadID(name[len(name)-36:])
			}
		}
		start := c.offset
		limit := min(remaining, 2<<20, file.info.Size()-start)
		reader := bufio.NewReaderSize(io.NewSectionReader(f, start, limit), 256<<10)
		for {
			line, err := reader.ReadSlice('\n')
			if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
				break
			}
			c.offset += int64(len(line))
			if err != nil {
				c.skipping = true
				continue
			}
			if !c.skipping {
				if t := c.parse(line); t != nil && t.At > 0 {
					t.ID = wire.Hash(filepath.Base(file.path) + "|" + strconv.FormatInt(c.offset, 10) + "|" + strconv.FormatInt(t.At, 10))
					out = append(out, *t)
					if len(out) >= 512 {
						slices.SortFunc(out, func(a, b TurnMetric) int { return cmp.Compare(b.At, a.At) })
						out = out[:256]
					}
				}
			}
			c.skipping = false
		}
		f.Close()
		remaining -= limit
	}
	r.files = next
	return out
}

// ProbeMetrics uses the RolloutMetrics parser on one caller-verified file.
// A direct probe is a single turn. Some CLI versions flush token_count
// without a final task_complete. Never infer observed values from turn_context.
func ProbeMetrics(r io.Reader, thread string) metrics.Observation {
	c := turnCursor{session: thread}
	reader := bufio.NewReaderSize(io.LimitReader(r, 8<<20), 256<<10)
	skipping := false
	for {
		line, err := reader.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			skipping = true
			continue
		}
		if !skipping && len(line) > 0 {
			turn := c.parse(line)
			if c.session != thread {
				return metrics.Observation{}
			}
			if turn != nil {
				return turn.Observation
			}
		}
		if err != nil {
			break
		}
		skipping = false
	}
	c.turn.Clean()
	return c.turn
}
