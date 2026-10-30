// Package usage keeps each worker's latest AI usage report in memory and
// serves it on the worker's read model (D-053, spec
// docs/superpowers/specs/2026-10-28-worker-usage-design.md §4.3).
//
// Nothing is stored in the database. A report is checked on arrival, kept
// after the worker disconnects (the plan limits matter most when choosing a
// machine, and collected_at says how old they are) until it is replaced or
// the control plane restarts, and forgotten with the worker.
package usage

import (
	"context"
	"log/slog"
	"math"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
)

// Caps on one report (spec §4.1, §4.3).
const (
	maxAgents      = 8
	maxWindows     = 8
	maxLabelRunes  = 64
	maxShortRunes  = 64
	maxDetailRunes = 200
	maxCount       = 1 << 53
	// maxFuture is how far ahead of the control plane's clock a worker's
	// collected_unix_ms may be before it is replaced by the arrival time.
	maxFuture = 5 * time.Minute
)

var dayPattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// Status is the report's outcome, as the API names it.
type Status string

// The statuses a report can have.
const (
	StatusOK           Status = "ok"
	StatusNotInstalled Status = "not_installed"
	StatusFailed       Status = "failed"
	StatusUnsupported  Status = "unsupported"
	StatusOff          Status = "off"
)

// Report is one worker's validated report.
type Report struct {
	Status        Status
	Reader        string
	ReaderVersion string
	CollectedAt   time.Time
	Day           string
	Detail        string
	Agents        []Agent
}

// Agent is one agent's usage.
type Agent struct {
	AgentType        string
	Today            *Today
	Plan             string
	Quota            []Window
	QuotaUnavailable bool
	// QuotaAsOf is when the plan windows were last reported by their source;
	// zero when they were read live (D-058).
	QuotaAsOf time.Time
}

// Today is the day's figures.
type Today struct {
	CostUSD          float64
	Calls            uint64
	Sessions         uint32
	InputTokens      uint64
	OutputTokens     uint64
	CacheReadTokens  uint64
	CacheWriteTokens uint64
	CacheHitPct      float64
	// CostIncomplete: some calls used a model with no known price (D-058).
	CostIncomplete bool
}

// Window is one plan window.
type Window struct {
	Label    string
	UsedPct  float64
	ResetsAt time.Time // zero when the reader gave no reset time
}

// Store keeps the latest report of each worker.
type Store struct {
	now func() time.Time
	log *slog.Logger

	mu      sync.Mutex
	reports map[string]Report
}

// New returns an empty Store.
func New(log *slog.Logger) *Store {
	return &Store{now: time.Now, log: log, reports: map[string]Report{}}
}

// FromWorker validates a report a worker sent and keeps it, replacing the
// last. agents are the agent_type values the worker listed in its hello: a
// report about any other is dropped, one agent at a time. A report that is
// not usable as a whole is dropped and counted in a log line that names the
// worker and the reason, never the content.
func (s *Store) FromWorker(_ context.Context, workerID string, agents []string, rep *workerv1.UsageReport) {
	r, reason := s.validate(rep, agents)
	if reason != "" {
		s.log.Warn("usage report dropped", slog.String("worker_id", workerID), slog.String("reason", reason))
		return
	}
	s.mu.Lock()
	s.reports[workerID] = r
	s.mu.Unlock()
}

// Forget drops a worker's report: the worker was removed.
func (s *Store) Forget(workerID string) {
	s.mu.Lock()
	delete(s.reports, workerID)
	s.mu.Unlock()
}

// Get returns the worker's latest report, if it sent one since the control
// plane started.
func (s *Store) Get(workerID string) (Report, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.reports[workerID]
	return r, ok
}

func (s *Store) validate(rep *workerv1.UsageReport, listed []string) (Report, string) {
	var st Status
	switch rep.GetStatus() {
	case workerv1.UsageReport_STATUS_OK:
		st = StatusOK
	case workerv1.UsageReport_STATUS_NOT_INSTALLED:
		st = StatusNotInstalled
	case workerv1.UsageReport_STATUS_FAILED:
		st = StatusFailed
	case workerv1.UsageReport_STATUS_UNSUPPORTED:
		st = StatusUnsupported
	case workerv1.UsageReport_STATUS_OFF:
		st = StatusOff
	default:
		return Report{}, "unknown status"
	}
	if len(rep.GetAgents()) > maxAgents {
		return Report{}, "too many agents"
	}
	now := s.now()
	collected := time.UnixMilli(rep.GetCollectedUnixMs())
	if rep.GetCollectedUnixMs() <= 0 || collected.After(now.Add(maxFuture)) {
		collected = now // a worker's clock is its own
	}
	out := Report{
		Status: st, Reader: clean(rep.GetReader(), maxShortRunes), ReaderVersion: clean(rep.GetReaderVersion(), maxShortRunes),
		CollectedAt: collected.UTC(), Detail: clean(rep.GetDetail(), maxDetailRunes),
	}
	if dayPattern.MatchString(rep.GetDay()) {
		out.Day = rep.GetDay()
	}
	seen := map[string]bool{}
	for _, a := range rep.GetAgents() {
		if !slices.Contains(listed, a.GetAgentType()) || seen[a.GetAgentType()] {
			continue // not an agent this worker has, or twice
		}
		seen[a.GetAgentType()] = true
		if len(a.GetQuota()) > maxWindows {
			return Report{}, "too many quota windows"
		}
		ag := Agent{AgentType: a.GetAgentType(), Plan: clean(a.GetPlan(), maxShortRunes), QuotaUnavailable: a.GetQuotaUnavailable()}
		if t := a.GetToday(); t != nil {
			ag.Today = &Today{
				CostUSD: money(t.GetCostUsd()), Calls: min(t.GetCalls(), maxCount), Sessions: t.GetSessions(),
				InputTokens: min(t.GetInputTokens(), maxCount), OutputTokens: min(t.GetOutputTokens(), maxCount),
				CacheReadTokens: min(t.GetCacheReadTokens(), maxCount), CacheWriteTokens: min(t.GetCacheWriteTokens(), maxCount),
				CacheHitPct: percent(t.GetCacheHitPct()), CostIncomplete: t.GetCostIncomplete(),
			}
		}
		ag.QuotaAsOf = asOf(a.GetQuotaAsOfUnixMs(), collected, now)
		for _, w := range a.GetQuota() {
			win := Window{Label: clean(w.GetLabel(), maxLabelRunes), UsedPct: percent(w.GetUsedPct())}
			if ms := w.GetResetsAtUnixMs(); ms > 0 && ms < 1e15 {
				win.ResetsAt = time.UnixMilli(ms).UTC()
			}
			ag.Quota = append(ag.Quota, win)
		}
		out.Agents = append(out.Agents, ag)
	}
	slices.SortFunc(out.Agents, func(a, b Agent) int { return strings.Compare(a.AgentType, b.AgentType) })
	return out, ""
}

// asOf reads a quota_as_of_unix_ms: 0 or less is "read live"; a time that
// cannot be right (ahead of the control plane's clock) is the report's own
// time, so the windows never pass for live.
func asOf(ms int64, collected, now time.Time) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	if ms >= 1e15 {
		return collected.UTC()
	}
	t := time.UnixMilli(ms)
	if t.After(now.Add(maxFuture)) {
		return collected.UTC()
	}
	return t.UTC()
}

func finite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

func money(f float64) float64 {
	if !finite(f) || f < 0 {
		return 0
	}
	return math.Min(f, maxCount)
}

func percent(f float64) float64 {
	if !finite(f) {
		return 0
	}
	return math.Max(0, math.Min(f, 100))
}

// clean makes s valid UTF-8 without control characters, at most n runes.
func clean(s string, n int) string {
	s = strings.ToValidUTF8(s, string(utf8.RuneError))
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return utf8.RuneError
		}
		return r
	}, s)
	if utf8.RuneCountInString(s) > n {
		s = string([]rune(s)[:n])
	}
	return s
}
