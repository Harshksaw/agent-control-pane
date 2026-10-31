package usage

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"os"
	"strings"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/usage/native"
)

// openCodeProgram is OpenCode's command; it reports its own usage (D-058).
const openCodeProgram = "opencode"

// homeScanner reads the agents' files under the worker user's home. Without a
// home it finds nothing, and says so once.
func homeScanner(log *slog.Logger) func() native.Report {
	home, err := os.UserHomeDir()
	if err != nil {
		log.Warn("usage: no home folder, so no agent files to read", slog.Any("error", err))
		return func() native.Report { return native.Report{} }
	}
	claude, codex := native.Dirs(home, os.Getenv)
	return native.NewScanner(native.ScanConfig{ClaudeDirs: claude, CodexDirs: codex}).Scan
}

// collectNative reads today's figures from the agents' own files and
// OpenCode's own report, and plan windows from CodeBurn when it is installed
// (ModeAuto) or from Codex's files (spec §2, D-058). A machine where no agent
// has been used yet is ok, not failed: there is nothing to count.
func (r *Reader) collectNative(ctx context.Context, rep *workerv1.UsageReport) *workerv1.UsageReport {
	agents := r.installed()
	scan := r.cfg.Scan()
	if scan.Date != "" {
		rep.Day = scan.Date
	}
	if scan.Truncated || scan.Unreadable > 0 {
		r.cfg.Log.Info("usage: the agents' files were not all read", slog.Bool("truncated", scan.Truncated),
			slog.Int("unreadable", scan.Unreadable), slog.Int("bad_lines", scan.Bad))
	}

	today := map[string]*workerv1.UsageReport_Today{}
	var lastErr error
	for _, a := range agents {
		switch a {
		case native.AgentClaudeCode, native.AgentCodex:
			// An agent with files has figures for today, zeros included.
			if d, ok := scan.Agents[a]; ok {
				today[a] = nativeToday(d)
			}
		case "opencode":
			t, err := r.openCodeToday(ctx, rep.Day)
			if err != nil {
				lastErr = err
				r.cfg.Log.Info("usage report skipped", slog.String("agent_type", a), slog.String("error", err.Error()))
				continue
			}
			today[a] = t
		}
	}

	// Plan windows: CodeBurn's, read live, when it is installed; else
	// Codex's own, with the time they are as of.
	var live map[string]quotaPlan
	if r.cfg.Mode == ModeAuto && !r.cfg.QuotaOff {
		live = r.codeBurnQuota(ctx)
	}
	now := r.cfg.Now()
	for _, a := range agents {
		u := &workerv1.UsageReport_AgentUsage{AgentType: a, Today: today[a]}
		if hasQuota[providerOf[a]] {
			if p, ok := live[a]; ok && !r.cfg.QuotaOff {
				u.Plan, u.Quota = p.name, p.windows
			} else if w := scan.Agents[a].Windows; a == native.AgentCodex && w != nil && !r.cfg.QuotaOff && len(w.Live(now)) > 0 {
				u.Plan, u.QuotaAsOfUnixMs = cleanString(w.Plan, maxLabelRunes), w.At.UnixMilli()
				for _, win := range w.Live(now) {
					q := &workerv1.UsageReport_QuotaWindow{Label: cleanString(win.Label, maxLabelRunes), UsedPct: percent(win.UsedPct)}
					if !win.ResetsAt.IsZero() {
						q.ResetsAtUnixMs = win.ResetsAt.UnixMilli()
					}
					u.Quota = append(u.Quota, q)
				}
			} else {
				u.QuotaUnavailable = true
			}
		}
		if u.Today == nil && len(u.Quota) == 0 && !u.QuotaUnavailable {
			continue
		}
		rep.Agents = append(rep.Agents, u)
	}
	usable := false
	for _, u := range rep.Agents {
		usable = usable || u.Today != nil || len(u.Quota) > 0
	}
	if lastErr != nil && !usable {
		rep.Status, rep.Detail = workerv1.UsageReport_STATUS_FAILED, failure(lastErr, "report failed")
		rep.Agents = nil
		return rep
	}
	rep.Status = workerv1.UsageReport_STATUS_OK
	return rep
}

// nativeToday turns a scanned day into the report's figures, priced from the
// table in package native.
func nativeToday(d native.Day) *workerv1.UsageReport_Today {
	usd, incomplete := native.Cost(d.ByModel)
	return &workerv1.UsageReport_Today{
		CostUsd: money(usd), Calls: min(d.Calls, maxCount), Sessions: uint32(min(d.Sessions, math.MaxUint32)),
		InputTokens: min(d.Tokens.Input, maxCount), OutputTokens: min(d.Tokens.Output, maxCount),
		CacheReadTokens: min(d.Tokens.CacheRead, maxCount), CacheWriteTokens: min(d.Tokens.CacheWrite, maxCount),
		CacheHitPct: percent(native.CacheHitPct(d.Tokens)), CostIncomplete: incomplete,
	}
}

var errOtherDay = errors.New("OpenCode reported another day")

// openCodeToday runs `opencode stats` for today, bounded like CodeBurn, and
// reads its figures and its own cost. day is the report's local date.
func (r *Reader) openCodeToday(ctx context.Context, day string) (*workerv1.UsageReport_Today, error) {
	run := r.cfg.OpenCode
	if run == nil {
		path, err := r.cfg.LookPath(openCodeProgram)
		if err != nil {
			return nil, errors.New("OpenCode is not on this machine's PATH")
		}
		run = execRunner(path, r.cfg.Timeout, r.cfg.Log)
	}
	out, err := run(ctx, native.OpenCodeArgs...)
	if err != nil {
		return nil, err
	}
	d, err := native.ParseOpenCodeStats(out)
	if err != nil {
		return nil, errUnreadable
	}
	if d.From.In(time.Local).Format(time.DateOnly) != day {
		return nil, errOtherDay
	}
	return &workerv1.UsageReport_Today{
		CostUsd: money(d.CostUSD), Calls: min(d.Calls, maxCount), Sessions: uint32(min(d.Sessions, math.MaxUint32)),
		InputTokens: min(d.Tokens.Input, maxCount), OutputTokens: min(d.Tokens.Output, maxCount),
		CacheReadTokens: min(d.Tokens.CacheRead, maxCount), CacheWriteTokens: min(d.Tokens.CacheWrite, maxCount),
		CacheHitPct: percent(native.CacheHitPct(d.Tokens)), CostIncomplete: d.CostIncomplete,
	}, nil
}

// codeBurnQuota reads the plan windows from CodeBurn, when a version this
// worker knows is installed; nil otherwise. Only `--version` and `quota` run.
func (r *Reader) codeBurnQuota(ctx context.Context) map[string]quotaPlan {
	path, err := r.cfg.LookPath(program)
	if err != nil {
		return nil // not installed: Codex's own windows, if any
	}
	run := r.cfg.Run
	if run == nil {
		run = execRunner(path, r.cfg.Timeout, r.cfg.Log)
	}
	out, err := run(ctx, "--version")
	if err != nil || !strings.HasPrefix(strings.TrimSpace(string(out)), supportedPrefix) {
		r.cfg.Log.Info("usage: CodeBurn's plan windows skipped: an unknown version or no answer")
		return nil
	}
	out, err = run(ctx, "quota", "--format", "json")
	if err != nil {
		r.cfg.Log.Info("usage quota skipped", slog.String("error", err.Error()))
		return nil
	}
	q, err := decodeQuota(out)
	if err != nil {
		r.cfg.Log.Info("usage quota skipped", slog.String("error", err.Error()))
		return nil
	}
	plans := map[string]quotaPlan{}
	for _, a := range r.installed() {
		if p, ok := q[providerOf[a]]; ok {
			plans[a] = p
		}
	}
	return plans
}
