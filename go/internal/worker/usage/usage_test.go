package usage

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/prototext"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
)

// reportDoc is `codeburn report -p today --format json` as 0.9.29 writes it,
// with the parts that must never leave the machine: project names and paths,
// model names, activities. The numbers are made up.
const reportDoc = `{
  "generated": "2026-10-29T23:58:41.266Z",
  "currency": "USD",
  "period": "Today (2026-10-29)",
  "periodKey": "today",
  "overview": {
    "cost": 9.5, "proxiedCost": 0, "netCost": 9.5, "savings": 0, "estimatedCost": 0,
    "calls": 220, "sessions": 3, "sessionCountBasis": "partial", "cacheHitPercent": 97.5,
    "tokens": {"input": 444, "output": 157080, "cacheRead": 60783562, "cacheWrite": 508359}
  },
  "daily": [{"date": "2026-10-29", "cost": 9.5, "calls": 220}],
  "projects": [{"name": "SECRET-PROJECT-NAME", "path": "/home/someone/SECRET-PATH", "cost": 9.5}],
  "models": [{"name": "SECRET-MODEL-NAME", "calls": 220}],
  "activities": [{"category": "SECRET-ACTIVITY", "cost": 1}]
}`

const quotaDoc = `{
  "providers": [
    {"id": "claude", "name": "Claude", "available": true, "plan": "Max 5x",
     "windows": [
       {"label": "5-hour", "usedPct": 77.4, "resetsAt": "2026-10-30T03:00:00Z"},
       {"label": "Weekly", "usedPct": 11, "resetsAt": 1793500000}
     ]},
    {"id": "codex", "name": "Codex", "available": false, "windows": []},
    {"id": "gemini", "name": "Gemini", "available": true, "plan": "SECRET-OTHER-PROVIDER",
     "windows": [{"label": "Daily", "usedPct": 5}]}
  ]
}`

// script answers each reader command; an entry per provider or command.
type script struct {
	mu      sync.Mutex
	version string
	reports map[string]string // by provider; a missing one is a failure
	quota   string            // "" is a failure
	calls   [][]string
	started chan struct{}
	release chan struct{}
}

func (s *script) run(ctx context.Context, args ...string) ([]byte, error) {
	s.mu.Lock()
	s.calls = append(s.calls, args)
	s.mu.Unlock()
	if s.started != nil {
		s.started <- struct{}{}
		select {
		case <-s.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	switch args[0] {
	case "--version":
		return []byte(s.version + "\n"), nil
	case "report":
		if doc, ok := s.reports[args[4]]; ok {
			return []byte(doc), nil
		}
		return nil, errors.New("exit status 1")
	case "quota":
		if s.quota == "" {
			return nil, errors.New("exit status 1")
		}
		return []byte(s.quota), nil
	}
	return nil, errors.New("an unexpected command: " + args[0])
}

func allAgents() []string { return []string{"claude-code", "codex", "opencode"} }

func newReader(s *script, mutate ...func(*Config)) *Reader {
	cfg := Config{
		Mode:     ModeCodeBurn, // D-053's reader; the native modes are in native_test.go
		Agents:   allAgents,
		LookPath: func(string) (string, error) { return "/usr/bin/codeburn", nil },
		Run:      s.run,
		Now:      func() time.Time { return time.Date(2026, 10, 29, 22, 30, 0, 0, time.Local) },
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	for _, m := range mutate {
		m(&cfg)
	}
	return NewReader(cfg)
}

func healthy() *script {
	return &script{version: "0.9.29", reports: map[string]string{"claude": reportDoc, "codex": reportDoc, "opencode": reportDoc}, quota: quotaDoc}
}

func agent(t *testing.T, rep *workerv1.UsageReport, name string) *workerv1.UsageReport_AgentUsage {
	t.Helper()
	for _, a := range rep.GetAgents() {
		if a.GetAgentType() == name {
			return a
		}
	}
	t.Fatalf("no %s in %v", name, rep)
	return nil
}

func TestCollectReadsNumbersOnly(t *testing.T) {
	rep := newReader(healthy()).Collect(context.Background())
	if rep.GetStatus() != workerv1.UsageReport_STATUS_OK || rep.GetReader() != "codeburn" || rep.GetReaderVersion() != "0.9.29" {
		t.Fatalf("report = %v", rep)
	}
	if rep.GetDay() != "2026-10-29" || rep.GetCollectedUnixMs() == 0 {
		t.Errorf("day %q collected %d", rep.GetDay(), rep.GetCollectedUnixMs())
	}
	if len(rep.GetAgents()) != 3 {
		t.Fatalf("agents = %v", rep.GetAgents())
	}
	c := agent(t, rep, "claude-code")
	today := c.GetToday()
	if today.GetCostUsd() != 9.5 || today.GetCalls() != 220 || today.GetSessions() != 3 || today.GetInputTokens() != 444 ||
		today.GetOutputTokens() != 157080 || today.GetCacheReadTokens() != 60783562 || today.GetCacheWriteTokens() != 508359 ||
		today.GetCacheHitPct() != 97.5 {
		t.Errorf("today = %v", today)
	}
	if c.GetPlan() != "Max 5x" || len(c.GetQuota()) != 2 || c.GetQuotaUnavailable() {
		t.Fatalf("claude plan %q quota %v unavailable %v", c.GetPlan(), c.GetQuota(), c.GetQuotaUnavailable())
	}
	if w := c.GetQuota()[0]; w.GetLabel() != "5-hour" || w.GetUsedPct() != 77.4 || w.GetResetsAtUnixMs() != time.Date(2026, 10, 30, 3, 0, 0, 0, time.UTC).UnixMilli() {
		t.Errorf("window = %v", w)
	}
	if w := c.GetQuota()[1]; w.GetResetsAtUnixMs() != 1793500000*1000 {
		t.Errorf("a reset time given in seconds = %d", w.GetResetsAtUnixMs())
	}
	// Codex is logged out; OpenCode has no plan windows to read.
	if x := agent(t, rep, "codex"); !x.GetQuotaUnavailable() || len(x.GetQuota()) != 0 || x.GetToday() == nil {
		t.Errorf("codex = %v", x)
	}
	if x := agent(t, rep, "opencode"); x.GetQuotaUnavailable() || len(x.GetQuota()) != 0 {
		t.Errorf("opencode = %v", x)
	}

	// Nothing the document held beyond the allow-list is in the message.
	text := prototext.Format(rep)
	for _, secret := range []string{"SECRET", "/home/", "someone"} {
		if strings.Contains(text, secret) {
			t.Errorf("the report holds %q: %s", secret, text)
		}
	}
}

func TestCollectRunsOnlyTheAllowedCommands(t *testing.T) {
	s := healthy()
	newReader(s).Collect(context.Background())
	var got []string
	for _, c := range s.calls {
		got = append(got, strings.Join(c, " "))
	}
	want := []string{
		"--version",
		"report -p today --provider claude --format json",
		"report -p today --provider codex --format json",
		"report -p today --provider opencode --format json",
		"quota --format json",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("ran\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestCollectOnlyReadsInstalledAgents(t *testing.T) {
	s := healthy()
	rep := newReader(s, func(c *Config) { c.Agents = func() []string { return []string{"codex", "shell", "codex"} } }).Collect(context.Background())
	if len(rep.GetAgents()) != 1 || rep.GetAgents()[0].GetAgentType() != "codex" {
		t.Fatalf("agents = %v", rep.GetAgents())
	}
	for _, c := range s.calls {
		if c[0] == "report" && c[4] != "codex" {
			t.Errorf("read %s", c[4])
		}
	}
}

func TestCollectStates(t *testing.T) {
	for name, tc := range map[string]struct {
		build  func() *script
		mutate func(*Config)
		want   workerv1.UsageReport_Status
		detail string
		agents int
	}{
		"not installed": {
			build:  healthy,
			mutate: func(c *Config) { c.LookPath = func(string) (string, error) { return "", errors.New("not found") } },
			want:   workerv1.UsageReport_STATUS_NOT_INSTALLED, detail: "not on this machine's PATH",
		},
		"another version": {
			build: func() *script { s := healthy(); s.version = "0.10.0"; return s },
			want:  workerv1.UsageReport_STATUS_UNSUPPORTED, detail: "0.9.x",
		},
		"one provider fails": {
			build:  func() *script { s := healthy(); delete(s.reports, "codex"); return s },
			want:   workerv1.UsageReport_STATUS_OK,
			agents: 3, // codex keeps its plan windows, if it had any; here the entry says quota is unavailable
		},
		"all reports fail but quota works": {
			build:  func() *script { s := healthy(); s.reports = map[string]string{}; return s },
			want:   workerv1.UsageReport_STATUS_OK,
			agents: 2, // claude-code has windows; codex says quota unavailable; opencode has nothing
		},
		"everything fails": {
			build: func() *script { s := healthy(); s.reports, s.quota = map[string]string{}, ""; return s },
			want:  workerv1.UsageReport_STATUS_FAILED, detail: "report failed",
		},
		"unreadable json": {
			build: func() *script {
				s := healthy()
				s.reports = map[string]string{"claude": "<html>", "codex": "{}", "opencode": `{"overview": null}`}
				s.quota = "nope"
				return s
			},
			want: workerv1.UsageReport_STATUS_FAILED, detail: "unreadable output",
		},
		"quota fails": {
			build:  func() *script { s := healthy(); s.quota = ""; return s },
			want:   workerv1.UsageReport_STATUS_OK,
			agents: 3,
		},
		"quota switched off": {
			build:  healthy,
			mutate: func(c *Config) { c.QuotaOff = true },
			want:   workerv1.UsageReport_STATUS_OK,
			agents: 3,
		},
		"switched off": {
			build:  healthy,
			mutate: func(c *Config) { c.Off = true },
			want:   workerv1.UsageReport_STATUS_OFF, detail: "RO_USAGE=off",
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := tc.build()
			var mutate []func(*Config)
			if tc.mutate != nil {
				mutate = append(mutate, tc.mutate)
			}
			rep := newReader(s, mutate...).Collect(context.Background())
			if rep.GetStatus() != tc.want || !strings.Contains(rep.GetDetail(), tc.detail) || len(rep.GetAgents()) != tc.agents {
				t.Fatalf("status %v detail %q agents %d, want %v %q %d", rep.GetStatus(), rep.GetDetail(), len(rep.GetAgents()), tc.want, tc.detail, tc.agents)
			}
			if tc.want == workerv1.UsageReport_STATUS_OFF || tc.want == workerv1.UsageReport_STATUS_NOT_INSTALLED {
				if len(s.calls) != 0 {
					t.Errorf("ran %v", s.calls)
				}
			}
		})
	}
}

func TestQuotaFailingKeepsToday(t *testing.T) {
	s := healthy()
	s.quota = ""
	rep := newReader(s).Collect(context.Background())
	for _, name := range []string{"claude-code", "codex"} {
		a := agent(t, rep, name)
		if !a.GetQuotaUnavailable() || a.GetToday() == nil || len(a.GetQuota()) != 0 {
			t.Errorf("%s = %v", name, a)
		}
	}
	if a := agent(t, rep, "opencode"); a.GetQuotaUnavailable() {
		t.Error("opencode has no windows to lose")
	}
}

func TestSwitchesRunNothingTheyShouldNot(t *testing.T) {
	s := healthy()
	newReader(s, func(c *Config) { c.QuotaOff = true }).Collect(context.Background())
	for _, c := range s.calls {
		if c[0] == "quota" {
			t.Fatal("RO_USAGE_QUOTA=off still read the plan windows")
		}
	}
}

func TestNumbersAreChecked(t *testing.T) {
	doc := `{"overview": {"cost": -3, "calls": -1, "sessions": 5e20, "cacheHitPercent": 250,
	  "tokens": {"input": -7, "output": 12.9, "cacheRead": 1e30, "cacheWrite": 0}}}`
	today, err := decodeReport([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if today.GetCostUsd() != 0 || today.GetCalls() != 0 || today.GetInputTokens() != 0 || today.GetOutputTokens() != 12 {
		t.Errorf("today = %v", today)
	}
	if today.GetSessions() != 4294967295 || today.GetCacheReadTokens() != 1<<53 || today.GetCacheHitPct() != 100 {
		t.Errorf("clamped = %v", today)
	}
	// JSON cannot carry NaN or infinity; a document that tries is unreadable.
	for _, bad := range []string{`{"overview": {"cost": NaN}}`, `{"overview": {"cost": Infinity}}`, `{"overview": {"cost": 1e999}}`} {
		if _, err := decodeReport([]byte(bad)); !errors.Is(err, errUnreadable) {
			t.Errorf("%s: err = %v", bad, err)
		}
	}
	q, err := decodeQuota([]byte(`{"providers":[{"id":"claude","available":true,"windows":[
	  {"label":"a","usedPct":180},{"label":"b","usedPct":-5},{"label":"no number"},{"label":"c","usedPct":1,"resetsAt":"not a time"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	w := q["claude"].windows
	if len(w) != 3 || w[0].GetUsedPct() != 100 || w[1].GetUsedPct() != 0 || w[2].GetResetsAtUnixMs() != 0 {
		t.Errorf("windows = %v", w)
	}
}

func TestLabelsAndPlansAreCleaned(t *testing.T) {
	long := strings.Repeat("é", 200)
	doc := `{"providers":[{"id":"claude","available":true,"plan":"Pro\u0007\u0000plan","windows":[
	  {"label":"5\u001b[31mhour\n` + long + `","usedPct":10}]}]}`
	q, err := decodeQuota([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	p := q["claude"]
	if p.name != "Pro��plan" {
		t.Errorf("plan = %q", p.name)
	}
	label := p.windows[0].GetLabel()
	if n := len([]rune(label)); n != 64 || strings.ContainsFunc(label, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		t.Errorf("label has %d characters: %q", n, label)
	}
	if got := cleanString("caf\xe9\xe8", 10); got != "caf�" {
		t.Errorf("invalid UTF-8 became %q", got)
	}
}

func TestOnlyCodexAndClaudeWindowsAreKept(t *testing.T) {
	q, err := decodeQuota([]byte(quotaDoc))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := q["gemini"]; ok {
		t.Error("another provider's windows were kept")
	}
	if _, ok := q["codex"]; ok {
		t.Error("a provider that is not available was kept")
	}
}

func TestATickDuringARunningReadIsSkipped(t *testing.T) {
	s := healthy()
	s.started, s.release = make(chan struct{}, 16), make(chan struct{})
	r := newReader(s)
	done := make(chan *workerv1.UsageReport, 1)
	go func() { done <- r.Collect(context.Background()) }()
	<-s.started
	if rep := r.Collect(context.Background()); rep != nil {
		t.Fatalf("a second read ran at the same time: %v", rep)
	}
	close(s.release)
	if rep := <-done; rep.GetStatus() != workerv1.UsageReport_STATUS_OK {
		t.Fatalf("the first read = %v", rep)
	}
	if rep := r.Collect(context.Background()); rep == nil {
		t.Fatal("the next read was skipped too")
	}
}

func TestACancelledReadStopsAtOnce(t *testing.T) {
	s := healthy()
	s.started, s.release = make(chan struct{}, 16), make(chan struct{})
	r := newReader(s)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan *workerv1.UsageReport, 1)
	go func() { done <- r.Collect(ctx) }()
	<-s.started
	cancel()
	select {
	case rep := <-done:
		if rep.GetStatus() == workerv1.UsageReport_STATUS_OK {
			t.Fatalf("a cancelled read reported OK: %v", rep)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the read did not stop")
	}
}
