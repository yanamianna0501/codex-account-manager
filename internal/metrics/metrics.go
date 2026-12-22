// Package metrics defines the closed set of observations shared by the
// rollout, dispatch and Canary readers. A missing count differs from zero.
package metrics

import (
	"regexp"
	"strings"
)

type Usage struct {
	Input     *int64 `json:"input_tokens,omitempty"`
	Cached    *int64 `json:"cached_input_tokens,omitempty"`
	Output    *int64 `json:"output_tokens,omitempty"`
	Reasoning *int64 `json:"reasoning_tokens,omitempty"`
	Total     *int64 `json:"total_tokens,omitempty"`
}

type Observation struct {
	At             int64  `json:"at"` // Unix milliseconds
	Session        string `json:"session_id,omitempty"`
	Model          string `json:"requested_model,omitempty"`
	Observed       string `json:"observed_model,omitempty"`
	Effort         string `json:"requested_effort,omitempty"`
	ObservedEffort string `json:"observed_effort,omitempty"`
	Tier           string `json:"service_tier,omitempty"`
	Provider       string `json:"provider,omitempty"`
	Usage
	Completed      *bool  `json:"turn_completed,omitempty"`
	Duration       *int64 `json:"duration_ms,omitempty"`
	TTFT           *int64 `json:"ttft_ms,omitempty"`
	Retries        int    `json:"retry_count,omitempty"`
	HTTP           int    `json:"http_status,omitempty"`
	Class          string `json:"classification,omitempty"`
	Outcome        string `json:"outcome,omitempty"`
	Mode           string `json:"mode,omitempty"`
	Evidence       string `json:"evidence_source,omitempty"`
	ModelMismatch  bool   `json:"model_mismatch,omitempty"`
	EffortMismatch bool   `json:"effort_mismatch,omitempty"`
	Fallback       bool   `json:"fallback_detected,omitempty"`
}

var word = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,47}$`)
var secret = regexp.MustCompile(`(?i)(^sk[-_]|^eyJ|^gh[pousr]_|bearer|password|secret|token|[a-z0-9]{24})`)
var uuid = regexp.MustCompile(`^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$`)

func Label(s string) string {
	if !word.MatchString(s) || secret.MatchString(s) {
		return ""
	}
	return s
}

func Rank(s string) int {
	switch s {
	case "none":
		return 1
	case "minimal":
		return 2
	case "low":
		return 3
	case "medium":
		return 4
	case "high":
		return 5
	case "xhigh":
		return 6
	case "max":
		return 7
	}
	return 0
}

func (m *Observation) Clean() {
	m.Session = strings.ToLower(m.Session)
	if !uuid.MatchString(m.Session) {
		m.Session = ""
	}
	m.Model, m.Observed = Label(m.Model), Label(m.Observed)
	m.Tier, m.Provider = Label(m.Tier), Label(m.Provider)
	if Rank(m.Effort) == 0 {
		m.Effort = ""
	}
	if Rank(m.ObservedEffort) == 0 {
		m.ObservedEffort = ""
	}
	m.Class, m.Evidence = Label(m.Class), Label(m.Evidence)
	switch m.Outcome {
	case "ok", "failed", "timeout", "interrupted", "cancelled", "error":
	default:
		m.Outcome = ""
	}
	switch m.Mode {
	case "ro", "write", "worktree", "direct", "dispatch":
	default:
		m.Mode = ""
	}
	if m.HTTP < 100 || m.HTTP > 599 {
		m.HTTP = 0
	}
	if m.Retries < 0 || m.Retries > 10000 {
		m.Retries = 0
	}
	for _, p := range []**int64{&m.Input, &m.Cached, &m.Output, &m.Reasoning, &m.Total, &m.Duration, &m.TTFT} {
		if *p != nil && (**p < 0 || **p > 1<<40) {
			*p = nil
		}
	}
}

func (m Observation) Mismatch() bool {
	return m.ModelMismatch || m.EffortMismatch || m.Fallback || m.Model != "" && m.Observed != "" && m.Model != m.Observed ||
		Rank(m.ObservedEffort) > 0 && Rank(m.ObservedEffort) < Rank(m.Effort)
}
