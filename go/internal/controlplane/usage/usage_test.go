package usage

import (
	"context"
	"io"
	"log/slog"
	"math"
	"strings"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
)

func newStore() *Store {
	s := New(slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.now = func() time.Time { return time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC) }
	return s
}

func okReport() *workerv1.UsageReport {
	return &workerv1.UsageReport{
		Status: workerv1.UsageReport_STATUS_OK, Reader: "codeburn", ReaderVersion: "0.9.29",
		CollectedUnixMs: time.Date(2026, 10, 30, 11, 58, 0, 0, time.UTC).UnixMilli(), Day: "2026-10-30",
		Agents: []*workerv1.UsageReport_AgentUsage{
			{
				AgentType: "codex", Plan: "Plus",
				Today: &workerv1.UsageReport_Today{CostUsd: 2.5, Calls: 10, Sessions: 2, InputTokens: 1, OutputTokens: 2, CacheReadTokens: 3, CacheWriteTokens: 4, CacheHitPct: 50},
			},
			{
				AgentType: "claude-code", Plan: "Max 5x",
				Quota: []*workerv1.UsageReport_QuotaWindow{{Label: "5-hour", UsedPct: 77, ResetsAtUnixMs: time.Date(2026, 10, 30, 15, 0, 0, 0, time.UTC).UnixMilli()}},
			},
		},
	}
}

var listed = []string{"claude-code", "codex", "opencode"}

func TestAReportIsKeptAndShown(t *testing.T) {
	s := newStore()
	if s.View("w1") != nil {
		t.Fatal("a worker that never reported has usage")
	}
	s.FromWorker(context.Background(), "w1", listed, okReport())
	v := s.View("w1")
	if v == nil || v.Status != "ok" || v.Reader != "codeburn" || *v.ReaderVersion != "0.9.29" || *v.Day != "2026-10-30" || v.Detail != nil {
		t.Fatalf("view = %+v", v)
	}
	if len(v.Agents) != 2 || v.Agents[0].AgentType != "claude-code" || v.Agents[1].AgentType != "codex" {
		t.Fatalf("agents are not sorted: %+v", v.Agents)
	}
	c, x := v.Agents[0], v.Agents[1]
	if c.Today != nil || len(c.Quota) != 1 || c.Quota[0].ResetsAt == nil || c.Quota[0].UsedPct != 77 || *c.Plan != "Max 5x" {
		t.Errorf("claude = %+v", c)
	}
	if x.Today == nil || x.Today.CostUSD != 2.5 || x.Today.CacheHitPct != 50 || len(x.Quota) != 0 || x.Quota == nil {
		t.Errorf("codex = %+v (an empty quota is [], not null)", x)
	}
	// A later report replaces it, and Forget removes it.
	s.FromWorker(context.Background(), "w1", listed, &workerv1.UsageReport{Status: workerv1.UsageReport_STATUS_NOT_INSTALLED, Detail: "CodeBurn is not on this machine's PATH"})
	if v := s.View("w1"); v.Status != "not_installed" || len(v.Agents) != 0 || *v.Detail == "" {
		t.Fatalf("replaced: %+v", v)
	}
	s.Forget("w1")
	if s.View("w1") != nil {
		t.Fatal("a removed worker kept its report")
	}
}

func TestAnUnknownAgentIsDroppedAndTheRestKept(t *testing.T) {
	s := newStore()
	rep := okReport()
	rep.Agents = append(rep.Agents,
		&workerv1.UsageReport_AgentUsage{AgentType: "gemini"},
		&workerv1.UsageReport_AgentUsage{AgentType: "codex", Plan: "duplicate"})
	s.FromWorker(context.Background(), "w1", []string{"claude-code", "codex"}, rep)
	v := s.View("w1")
	if v == nil || len(v.Agents) != 2 {
		t.Fatalf("view = %+v", v)
	}
	if v.Agents[1].Plan == nil || *v.Agents[1].Plan != "Plus" {
		t.Errorf("a second entry for codex replaced the first: %+v", v.Agents[1])
	}
	// An agent the worker never listed.
	s.FromWorker(context.Background(), "w2", []string{"opencode"}, okReport())
	if v := s.View("w2"); v == nil || len(v.Agents) != 0 {
		t.Fatalf("w2 = %+v", v)
	}
}

func TestAReportThatFailsAsAWholeIsDropped(t *testing.T) {
	s := newStore()
	s.FromWorker(context.Background(), "w1", listed, okReport())
	before := s.View("w1")

	tooMany := okReport()
	for range 9 {
		tooMany.Agents = append(tooMany.Agents, &workerv1.UsageReport_AgentUsage{AgentType: "codex"})
	}
	tooManyWindows := okReport()
	for range 9 {
		tooManyWindows.Agents[1].Quota = append(tooManyWindows.Agents[1].Quota, &workerv1.UsageReport_QuotaWindow{Label: "x"})
	}
	for name, rep := range map[string]*workerv1.UsageReport{
		"unspecified status": {},
		"too many agents":    tooMany,
		"too many windows":   tooManyWindows,
	} {
		s.FromWorker(context.Background(), "w1", listed, rep)
		if got := s.View("w1"); got == nil || got.CollectedAt != before.CollectedAt || got.Status != "ok" {
			t.Errorf("%s replaced the last good report: %+v", name, got)
		}
	}
}

func TestNumbersAndTextAreCheckedOnArrival(t *testing.T) {
	s := newStore()
	rep := okReport()
	rep.Reader, rep.ReaderVersion, rep.Detail = strings.Repeat("r", 500), "0.9\x00.27", "line\nbreak"+strings.Repeat("é", 500)
	rep.Day = "yesterday"
	rep.Agents[0].Today.CostUsd = math.NaN()
	rep.Agents[0].Today.CacheHitPct = 900
	rep.Agents[1].Quota[0].UsedPct = math.Inf(1)
	rep.Agents[1].Quota[0].Label = "a\tb" + strings.Repeat("x", 200)
	rep.Agents[1].Quota[0].ResetsAtUnixMs = -5
	s.FromWorker(context.Background(), "w1", listed, rep)
	v := s.View("w1")
	if len([]rune(v.Reader)) != 64 || *v.ReaderVersion != "0.9�.27" || len([]rune(*v.Detail)) != 200 || strings.ContainsAny(*v.Detail, "\n") {
		t.Errorf("text = %q %q %q", v.Reader, *v.ReaderVersion, *v.Detail)
	}
	if v.Day != nil {
		t.Errorf("day = %q, want none for a value that is not a date", *v.Day)
	}
	x := v.Agents[1]
	if x.Today.CostUSD != 0 || x.Today.CacheHitPct != 100 {
		t.Errorf("today = %+v", x.Today)
	}
	w := v.Agents[0].Quota[0]
	if w.UsedPct != 0 || len([]rune(w.Label)) != 64 || strings.Contains(w.Label, "\t") || w.ResetsAt != nil {
		t.Errorf("window = %+v", w)
	}
}

func TestACollectedTimeFromTheFutureIsReplaced(t *testing.T) {
	s := newStore()
	for _, ms := range []int64{0, -1, time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()} {
		rep := okReport()
		rep.CollectedUnixMs = ms
		s.FromWorker(context.Background(), "w1", listed, rep)
		if got := s.View("w1").CollectedAt; !got.Equal(s.now()) {
			t.Errorf("collected_unix_ms %d gave %v, want the arrival time", ms, got)
		}
	}
	rep := okReport()
	s.FromWorker(context.Background(), "w1", listed, rep)
	if got := s.View("w1").CollectedAt; !got.Equal(time.UnixMilli(rep.CollectedUnixMs)) {
		t.Errorf("a plausible time was replaced: %v", got)
	}
}

// D-058's two fields: a CodeBurn report, and every older worker's, reads as
// complete and live; a native reader's flags pass through. An "as of" time
// that cannot be right becomes the report's own time, never "live".
func TestCostIncompleteAndQuotaAsOfPassThrough(t *testing.T) {
	s := newStore()
	s.FromWorker(context.Background(), "w1", listed, okReport())
	v := s.View("w1")
	if v.Agents[1].Today.CostIncomplete || v.Agents[0].QuotaAsOf != nil || v.Agents[1].QuotaAsOf != nil {
		t.Fatalf("a CodeBurn report: %+v", v.Agents)
	}

	asOf := time.Date(2026, 10, 30, 11, 0, 0, 0, time.UTC)
	rep := okReport()
	rep.Reader = "native"
	rep.Agents[0].Today.CostIncomplete = true
	rep.Agents[0].QuotaAsOfUnixMs = asOf.UnixMilli()
	s.FromWorker(context.Background(), "w1", listed, rep)
	x := s.View("w1").Agents[1] // codex, after sorting
	if !x.Today.CostIncomplete || x.QuotaAsOf == nil || !x.QuotaAsOf.Equal(asOf) {
		t.Fatalf("a native report: %+v", x)
	}

	collected := time.UnixMilli(okReport().CollectedUnixMs).UTC()
	for name, ms := range map[string]int64{
		"from the future": time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli(),
		"far too large":   math.MaxInt64,
	} {
		rep := okReport()
		rep.Agents[0].QuotaAsOfUnixMs = ms
		s.FromWorker(context.Background(), "w1", listed, rep)
		if got := s.View("w1").Agents[1].QuotaAsOf; got == nil || !got.Equal(collected) {
			t.Errorf("%s: quota_as_of = %v, want the report's time %v", name, got, collected)
		}
	}
	rep = okReport()
	rep.Agents[0].QuotaAsOfUnixMs = -5
	s.FromWorker(context.Background(), "w1", listed, rep)
	if got := s.View("w1").Agents[1].QuotaAsOf; got != nil {
		t.Errorf("a negative time: quota_as_of = %v, want live", got)
	}
}
