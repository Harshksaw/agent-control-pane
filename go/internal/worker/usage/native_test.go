package usage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/usage/native"
)

// nativeNow is the tests' clock: 22:30 local, as in usage_test.go.
var nativeNow = time.Date(2026, 10, 29, 22, 30, 0, 0, time.Local)

// scanned is a scan of the agents' files on nativeNow's day: Claude Code's 30
// Oct calls (priced to CodeBurn's $23.3638), Codex's 28 Oct calls (one model
// unpriced) and Codex's plan windows from its file.
func scanned() native.Report {
	opus := native.Tokens{Input: 604, Output: 273685, CacheRead: 70193021, CacheWrite: 481131, CacheWrite1h: 481131}
	terra := native.Tokens{Input: 59584, Output: 4280, CacheRead: 498432}
	review := native.Tokens{Input: 21036, Output: 1129, CacheRead: 91392}
	codex := terra
	codex.Input += review.Input
	codex.Output += review.Output
	codex.CacheRead += review.CacheRead
	return native.Report{Date: nativeNow.Format(time.DateOnly), Agents: map[string]native.Day{
		native.AgentClaudeCode: {Calls: 275, Sessions: 2, Tokens: opus, ByModel: map[string]native.Tokens{"claude-opus-5-5": opus}},
		native.AgentCodex: {Calls: 27, Sessions: 2, Tokens: codex, ByModel: map[string]native.Tokens{"gpt-6.1-terra": terra, "codex-auto-review": review},
			Windows: &native.PlanWindows{At: nativeNow.Add(-3 * time.Hour), Plan: "Plus", Windows: []native.Window{
				{Label: "5-hour", UsedPct: 8, ResetsAt: nativeNow.Add(-time.Hour)}, // already reset
				{Label: "Weekly", UsedPct: 1, ResetsAt: nativeNow.Add(72 * time.Hour)},
			}}},
	}}
}

// openCodeStats is `opencode stats` for nativeNow's day.
func openCodeStats(day time.Time) string {
	y, m, d := day.Date()
	from := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	return fmt.Sprintf(`{"range":{"from":%d,"to":%d},"sessions":1,"steps":28,"tokens":{"input":156638,"output":7078,"reasoning":7009,"cache":{"read":1075328,"write":0}},"cost":0}`,
		from.UnixMilli(), day.UnixMilli())
}

type nativeSetup struct {
	scan        native.Report
	openCode    func(context.Context, ...string) ([]byte, error)
	openCodeRun [][]string
	codeBurn    *script // nil: not installed
}

func newNativeReader(t *testing.T, mode Mode, n *nativeSetup, mutate ...func(*Config)) *Reader {
	t.Helper()
	if n.openCode == nil {
		n.openCode = func(_ context.Context, args ...string) ([]byte, error) {
			return []byte(openCodeStats(nativeNow)), nil
		}
	}
	cfg := Config{
		Mode: mode, Version: "v0.6.0", Agents: allAgents,
		LookPath: func(name string) (string, error) {
			if name == program && n.codeBurn != nil {
				return "/usr/bin/codeburn", nil
			}
			return "", errors.New("not found")
		},
		Scan: func() native.Report { return n.scan },
		OpenCode: func(ctx context.Context, args ...string) ([]byte, error) {
			n.openCodeRun = append(n.openCodeRun, args)
			return n.openCode(ctx, args...)
		},
		Now: func() time.Time { return nativeNow },
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if n.codeBurn != nil {
		cfg.Run = n.codeBurn.run
	} else {
		cfg.Run = func(context.Context, ...string) ([]byte, error) {
			t.Error("CodeBurn ran though it is not installed")
			return nil, errors.New("no")
		}
	}
	for _, m := range mutate {
		m(&cfg)
	}
	return NewReader(cfg)
}

func near(a, b float64) bool { return a-b < 0.00005 && b-a < 0.00005 }

// ModeNative: today's figures from the agents' files and OpenCode's own
// report, priced by the table; Codex's windows from its file, with the time
// they are as of; Claude Code's unavailable; CodeBurn never runs.
func TestNativeReadsTheAgentsOwnFiles(t *testing.T) {
	n := &nativeSetup{scan: scanned()}
	rep := newNativeReader(t, ModeNative, n).Collect(context.Background())
	if rep.GetStatus() != workerv1.UsageReport_STATUS_OK || rep.GetReader() != "native" || rep.GetReaderVersion() != "v0.6.0" || rep.GetDay() != "2026-10-29" {
		t.Fatalf("report %v", rep)
	}
	cc := agent(t, rep, "claude-code")
	if !near(cc.GetToday().GetCostUsd(), 23.3638) || cc.GetToday().GetCostIncomplete() || cc.GetToday().GetCalls() != 275 ||
		cc.GetToday().GetCacheWriteTokens() != 481131 || !cc.GetQuotaUnavailable() || len(cc.GetQuota()) != 0 || cc.GetQuotaAsOfUnixMs() != 0 {
		t.Fatalf("claude-code %v", cc)
	}
	cx := agent(t, rep, "codex")
	if !near(cx.GetToday().GetCostUsd(), 0.1059) || !cx.GetToday().GetCostIncomplete() || cx.GetToday().GetInputTokens() != 80620 {
		t.Fatalf("codex today %v", cx.GetToday())
	}
	if cx.GetQuotaUnavailable() || cx.GetPlan() != "Plus" || len(cx.GetQuota()) != 1 || cx.GetQuota()[0].GetLabel() != "Weekly" ||
		cx.GetQuotaAsOfUnixMs() != nativeNow.Add(-3*time.Hour).UnixMilli() {
		t.Fatalf("codex windows %v (the reset 5-hour window dropped, as of the file's time)", cx)
	}
	oc := agent(t, rep, "opencode")
	if oc.GetToday().GetCalls() != 28 || oc.GetToday().GetOutputTokens() != 7078+7009 || oc.GetToday().GetCostUsd() != 0 || oc.GetToday().GetCostIncomplete() ||
		oc.GetQuotaUnavailable() || len(oc.GetQuota()) != 0 {
		t.Fatalf("opencode %v", oc)
	}
	if len(n.openCodeRun) != 1 || !slices.Equal(n.openCodeRun[0], native.OpenCodeArgs) {
		t.Fatalf("opencode ran %q", n.openCodeRun)
	}
}

// ModeAuto with CodeBurn installed: plan windows from CodeBurn, read live;
// Codex, which CodeBurn has not got here, falls back to its file. CodeBurn
// runs only --version and quota, never report.
func TestAutoTakesPlanWindowsFromCodeBurn(t *testing.T) {
	cb := healthy()
	n := &nativeSetup{scan: scanned(), codeBurn: cb}
	rep := newNativeReader(t, ModeAuto, n).Collect(context.Background())
	cc := agent(t, rep, "claude-code")
	if cc.GetPlan() != "Max 5x" || len(cc.GetQuota()) != 2 || cc.GetQuotaUnavailable() || cc.GetQuotaAsOfUnixMs() != 0 || !near(cc.GetToday().GetCostUsd(), 23.3638) {
		t.Fatalf("claude-code %v, want CodeBurn's live windows and native figures", cc)
	}
	if cx := agent(t, rep, "codex"); cx.GetQuotaAsOfUnixMs() == 0 || len(cx.GetQuota()) != 1 {
		t.Fatalf("codex %v, want its file's windows", cx)
	}
	for _, c := range cb.calls {
		if c[0] != "--version" && c[0] != "quota" {
			t.Fatalf("CodeBurn ran %q", c)
		}
	}
	if len(cb.calls) != 2 {
		t.Fatalf("CodeBurn ran %q, want --version and quota", cb.calls)
	}

	// When CodeBurn has Codex's windows, they win: they are the account's.
	cb = healthy()
	cb.quota = strings.Replace(quotaDoc, `{"id": "codex", "name": "Codex", "available": false, "windows": []}`,
		`{"id": "codex", "name": "Codex", "available": true, "plan": "Plus", "windows": [{"label": "5-hour", "usedPct": 8}, {"label": "Weekly", "usedPct": 2}]}`, 1)
	rep = newNativeReader(t, ModeAuto, &nativeSetup{scan: scanned(), codeBurn: cb}).Collect(context.Background())
	if cx := agent(t, rep, "codex"); cx.GetQuotaAsOfUnixMs() != 0 || len(cx.GetQuota()) != 2 || cx.GetQuota()[1].GetUsedPct() != 2 {
		t.Fatalf("codex %v, want CodeBurn's live windows", cx)
	}
}

// ModeAuto without CodeBurn is ok, not not_installed: the figures are
// native. A CodeBurn this worker cannot read is skipped the same way.
func TestAutoWithoutCodeBurn(t *testing.T) {
	for name, cb := range map[string]*script{"not installed": nil, "an unknown version": {version: "1.4.0"}} {
		t.Run(name, func(t *testing.T) {
			rep := newNativeReader(t, ModeAuto, &nativeSetup{scan: scanned(), codeBurn: cb}).Collect(context.Background())
			if rep.GetStatus() != workerv1.UsageReport_STATUS_OK || rep.GetReader() != "native" {
				t.Fatalf("report %v", rep)
			}
			if cc := agent(t, rep, "claude-code"); !cc.GetQuotaUnavailable() || cc.GetToday() == nil {
				t.Fatalf("claude-code %v", cc)
			}
			if cx := agent(t, rep, "codex"); cx.GetQuotaAsOfUnixMs() == 0 || len(cx.GetQuota()) != 1 {
				t.Fatalf("codex %v", cx)
			}
		})
	}
}

// RO_USAGE_QUOTA=off reads no windows at all, Codex's file included.
func TestNativeQuotaOff(t *testing.T) {
	cb := healthy()
	rep := newNativeReader(t, ModeAuto, &nativeSetup{scan: scanned(), codeBurn: cb}, func(c *Config) { c.QuotaOff = true }).Collect(context.Background())
	for _, a := range []string{"claude-code", "codex"} {
		if u := agent(t, rep, a); !u.GetQuotaUnavailable() || len(u.GetQuota()) != 0 || u.GetQuotaAsOfUnixMs() != 0 {
			t.Fatalf("%s %v", a, u)
		}
	}
	if len(cb.calls) != 0 {
		t.Fatalf("CodeBurn ran %q", cb.calls)
	}
}

// Windows that have all reset are not shown.
func TestNativeWindowsThatHaveResetAreDropped(t *testing.T) {
	scan := scanned()
	cx := scan.Agents[native.AgentCodex]
	w := *cx.Windows
	w.Windows = []native.Window{{Label: "Weekly", UsedPct: 1, ResetsAt: nativeNow.Add(-time.Minute)}}
	cx.Windows = &w
	scan.Agents[native.AgentCodex] = cx
	rep := newNativeReader(t, ModeNative, &nativeSetup{scan: scan}).Collect(context.Background())
	if u := agent(t, rep, "codex"); !u.GetQuotaUnavailable() || len(u.GetQuota()) != 0 || u.GetPlan() != "" {
		t.Fatalf("codex %v", u)
	}
}

// OpenCode failing, or reporting another day, leaves it out; the others
// still count. When it is the only agent and fails, the report fails.
func TestNativeOpenCodeProblems(t *testing.T) {
	for name, run := range map[string]func(context.Context, ...string) ([]byte, error){
		"it fails":     func(context.Context, ...string) ([]byte, error) { return nil, errTimedOut },
		"not its JSON": func(context.Context, ...string) ([]byte, error) { return []byte("Error: no database"), nil },
		"another day's figures": func(context.Context, ...string) ([]byte, error) {
			return []byte(openCodeStats(nativeNow.Add(-48 * time.Hour))), nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			rep := newNativeReader(t, ModeNative, &nativeSetup{scan: scanned(), openCode: run}).Collect(context.Background())
			if rep.GetStatus() != workerv1.UsageReport_STATUS_OK || len(rep.GetAgents()) != 2 {
				t.Fatalf("report %v, want the two others", rep)
			}
			only := newNativeReader(t, ModeNative, &nativeSetup{openCode: run}, func(c *Config) { c.Agents = func() []string { return []string{"opencode"} } }).Collect(context.Background())
			if only.GetStatus() != workerv1.UsageReport_STATUS_FAILED || only.GetDetail() == "" || len(only.GetAgents()) != 0 {
				t.Fatalf("OpenCode alone: %v", only)
			}
		})
	}
}

// A machine where no agent has been used yet is ok: there is nothing to count.
func TestNativeWithNothingUsedYet(t *testing.T) {
	rep := newNativeReader(t, ModeNative, &nativeSetup{}, func(c *Config) { c.Agents = func() []string { return []string{"claude-code", "codex"} } }).Collect(context.Background())
	if rep.GetStatus() != workerv1.UsageReport_STATUS_OK {
		t.Fatalf("report %v", rep)
	}
	for _, u := range rep.GetAgents() {
		if u.GetToday() != nil || !u.GetQuotaUnavailable() {
			t.Fatalf("agent %v", u)
		}
	}
}

func TestNativeOff(t *testing.T) {
	n := &nativeSetup{scan: scanned()}
	rep := newNativeReader(t, ModeAuto, n, func(c *Config) {
		c.Off = true
		c.Scan = func() native.Report { t.Error("scanned with RO_USAGE=off"); return native.Report{} }
	}).Collect(context.Background())
	if rep.GetStatus() != workerv1.UsageReport_STATUS_OFF || rep.GetReader() != "native" || len(n.openCodeRun) != 0 {
		t.Fatalf("report %v, opencode ran %q", rep, n.openCodeRun)
	}
}

func TestParseMode(t *testing.T) {
	for in, want := range map[string]Mode{"": ModeAuto, "auto": ModeAuto, " Native ": ModeNative, "codeburn": ModeCodeBurn, "CODEBURN": ModeCodeBurn} {
		if got, ok := ParseMode(in); !ok || got != want {
			t.Errorf("ParseMode(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	if got, ok := ParseMode("both"); ok || got != ModeAuto {
		t.Errorf("ParseMode(both) = %q, %v; want auto, not ok", got, ok)
	}
}
