package e2e

import (
	"encoding/json"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The native reader's fixtures (N0): real files, scrubbed by an allow-list.
const nativeFixtures = "../worker/usage/native/testdata"

var (
	fixtureTimestamp = regexp.MustCompile(`"timestamp":"([^"]+)"`)
	fixtureResetsAt  = regexp.MustCompile(`"resets_at":(\d+)`)
)

// nativeHome makes a home folder holding the fixtures as the agents write
// them, with every call moved into today, and a PATH holding only fake
// claude, codex and opencode programs (opencode answers with its fixture)
// and, when codeburn is not empty, that CodeBurn script.
func nativeHome(t *testing.T, codeburn string) {
	t.Helper()
	now := time.Now()
	y, m, d := now.Date()
	if next := time.Date(y, m, d+1, 0, 0, 0, 0, time.Local); next.Sub(now) < time.Minute {
		// So that today's calls are still today's when the worker reads them.
		time.Sleep(time.Until(next) + time.Second)
		now = time.Now()
		y, m, d = now.Date()
	}
	midnight := time.Date(y, m, d, 0, 0, 0, 0, time.Local)

	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(nativeFixtures, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	files := map[string]string{
		".claude/projects/proj/sess.jsonl":       read("claude-code/today.jsonl"),
		".codex/sessions/rollout-parent.jsonl":   read("codex/parent.jsonl"),
		".codex/sessions/rollout-subagent.jsonl": read("codex/subagent.jsonl"),
	}

	// The calls keep their order and spread between midnight and now; the
	// plan windows keep their lengths and reset in the future.
	var first, last time.Time
	minReset := int64(math.MaxInt64)
	for _, text := range files {
		for _, s := range fixtureTimestamp.FindAllStringSubmatch(text, -1) {
			at, err := time.Parse(time.RFC3339Nano, s[1])
			if err != nil {
				t.Fatal(err)
			}
			if first.IsZero() || at.Before(first) {
				first = at
			}
			last = later(last, at)
		}
		for _, s := range fixtureResetsAt.FindAllStringSubmatch(text, -1) {
			n, _ := strconv.ParseInt(s[1], 10, 64)
			minReset = min(minReset, n)
		}
	}
	span := float64(now.Sub(midnight)) * 0.9
	home := t.TempDir()
	for name, text := range files {
		text = fixtureTimestamp.ReplaceAllStringFunc(text, func(s string) string {
			at, _ := time.Parse(time.RFC3339Nano, fixtureTimestamp.FindStringSubmatch(s)[1])
			at = midnight.Add(time.Duration(float64(at.Sub(first)) / float64(last.Sub(first)) * span))
			return `"timestamp":"` + at.UTC().Format(time.RFC3339Nano) + `"`
		})
		text = fixtureResetsAt.ReplaceAllStringFunc(text, func(s string) string {
			n, _ := strconv.ParseInt(fixtureResetsAt.FindStringSubmatch(s)[1], 10, 64)
			return `"resets_at":` + strconv.FormatInt(now.Unix()+3600+n-minReset, 10)
		})
		writeFile(t, filepath.Join(home, name), text, 0o644)
	}

	// OpenCode's own report, for today.
	var stats map[string]any
	if err := json.Unmarshal([]byte(read("opencode/stats-today.json")), &stats); err != nil {
		t.Fatal(err)
	}
	stats["range"] = map[string]int64{"from": midnight.UnixMilli(), "to": now.UnixMilli()}
	b, err := json.Marshal(stats)
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	writeFile(t, filepath.Join(bin, "opencode-stats.json"), string(b), 0o644)
	writeFile(t, filepath.Join(bin, "opencode"), "#!/bin/sh\nexec /bin/cat '"+filepath.Join(bin, "opencode-stats.json")+"'\n", 0o755)
	for _, prog := range []string{"claude", "codex"} {
		writeFile(t, filepath.Join(bin, prog), "#!/bin/sh\nexit 0\n", 0o755)
	}
	if codeburn != "" {
		writeFile(t, filepath.Join(bin, "codeburn"), codeburn, 0o755)
	}

	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("PATH", bin)
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func writeFile(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

// startNativeWorker joins and starts a worker with the default reader (auto)
// and returns its usage report as the owner's browser gets it, by agent and
// as JSON.
func startNativeWorker(t *testing.T) (map[string]agentUsage, string) {
	t.Helper()
	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)
	cfg := joinWorker(t, cp, owner.joinCode())
	cfg.UsageFirstRead, cfg.UsageInterval = 20*time.Millisecond, time.Hour
	w := startWorker(t, cfg)

	u, _ := waitForUsage(t, owner, w.ID, "ok")
	if u.Reader != "native" {
		t.Fatalf("reader = %q", u.Reader)
	}
	agents := map[string]agentUsage{}
	for _, a := range u.Agents {
		agents[a.AgentType] = a
	}
	var raw map[string]any
	if code := owner.call(http.MethodGet, "/api/v1/workers/"+w.ID, nil, &raw); code != http.StatusOK {
		t.Fatalf("GET worker = %d", code)
	}
	return agents, toJSONString(t, raw["usage"])
}

// checkNativeToday checks today's figures for each agent against the
// fixtures, which N1 to N5 checked against CodeBurn on the same real files.
func checkNativeToday(t *testing.T, agents map[string]agentUsage) {
	t.Helper()
	near := func(a, b float64) bool { return math.Abs(a-b) < 0.0001 }
	// Claude Code: 6 calls, every cache write kept for an hour, priced.
	if c := agents["claude-code"].Today; c == nil || c.Calls != 6 || c.Sessions != 1 || c.InputTokens != 12 || c.OutputTokens != 2808 ||
		c.CacheReadTokens != 307418 || !near(c.CostUSD, 0.4619) || c.CostIncomplete {
		t.Errorf("claude-code today = %+v", c)
	}
	// Codex: 14 calls in a thread and its subagent; codex-auto-review has no
	// price, so the cost is incomplete.
	if c := agents["codex"].Today; c == nil || c.Calls != 14 || c.Sessions != 1 || c.InputTokens != 33456 || c.OutputTokens != 2982 ||
		c.CacheReadTokens != 309248 || c.CostUSD <= 0 || !c.CostIncomplete {
		t.Errorf("codex today = %+v", c)
	}
	// OpenCode: its own figures and cost; output includes reasoning.
	if c := agents["opencode"].Today; c == nil || c.Calls != 28 || c.Sessions != 1 || c.InputTokens != 156638 || c.OutputTokens != 7078+7009 ||
		c.CostUSD != 0 || c.CostIncomplete {
		t.Errorf("opencode today = %+v", c)
	}
}

// checkCodexWindows checks that Codex's plan windows are its own file's,
// with the time they are as of.
func checkCodexWindows(t *testing.T, a agentUsage) {
	t.Helper()
	if a.Plan == nil || *a.Plan != "Plus" || len(a.Quota) != 2 || a.Quota[0].Label != "5-hour" || a.Quota[0].UsedPct != 8 ||
		a.Quota[1].Label != "Weekly" || a.Quota[1].UsedPct != 1 || a.Quota[0].ResetsAt == nil || !a.Quota[0].ResetsAt.After(time.Now()) {
		t.Errorf("codex plan %v quota %+v", a.Plan, a.Quota)
	}
	y, m, d := time.Now().Date()
	if a.QuotaAsOf == nil || a.QuotaAsOf.Before(time.Date(y, m, d, 0, 0, 0, 0, time.Local)) || a.QuotaAsOf.After(time.Now()) || a.QuotaUnavailable {
		t.Errorf("codex quota as of %v, unavailable %v", a.QuotaAsOf, a.QuotaUnavailable)
	}
}

// checkNamesStayHome: the usage JSON holds numbers, never a model name or a
// path from the files the reader read (D-058).
func checkNamesStayHome(t *testing.T, raw string) {
	t.Helper()
	for _, s := range []string{"claude-opus-5-5", "gpt-6.1-terra", "codex-auto-review", "nemotron", os.Getenv("HOME"), "sess.jsonl", "rollout"} {
		if strings.Contains(raw, s) {
			t.Errorf("the usage JSON holds %q: %s", s, raw)
		}
	}
}

// TestAWorkerReadsItsAIUsageItself: with the default reader and no CodeBurn,
// a real worker reads today's usage from the agents' own files and
// OpenCode's own report, and Codex's plan windows from its files (D-058).
func TestAWorkerReadsItsAIUsageItself(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agents")
	}
	nativeHome(t, "")
	agents, raw := startNativeWorker(t)
	if len(agents) != 3 {
		t.Fatalf("agents = %+v, want claude-code, codex and opencode", agents)
	}
	checkNativeToday(t, agents)
	checkCodexWindows(t, agents["codex"])
	// Claude Code's plan windows need CodeBurn.
	if a := agents["claude-code"]; !a.QuotaUnavailable || len(a.Quota) != 0 || a.QuotaAsOf != nil {
		t.Errorf("claude-code quota %+v unavailable %v", a.Quota, a.QuotaUnavailable)
	}
	checkNamesStayHome(t, raw)
}

// With CodeBurn installed, its plan windows are used, read live, and only
// those: today's figures are still the reader's own (CodeBurn's report says
// 12 calls and $4.50). CodeBurn knows no Codex windows here, so Codex's
// come from its files.
func TestAWorkerReadsPlanWindowsFromCodeBurnWhenInstalled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agents")
	}
	nativeHome(t, fakeCodeburnScript)
	agents, raw := startNativeWorker(t)
	checkNativeToday(t, agents)
	if a := agents["claude-code"]; a.Plan == nil || *a.Plan != "Pro" || len(a.Quota) != 2 || a.Quota[0].Label != "5-hour" ||
		a.Quota[0].UsedPct != 61.5 || a.QuotaAsOf != nil || a.QuotaUnavailable {
		t.Errorf("claude-code plan %v quota %+v as of %v", a.Plan, a.Quota, a.QuotaAsOf)
	}
	checkCodexWindows(t, agents["codex"])
	checkNamesStayHome(t, raw)
	if strings.Contains(strings.ToLower(raw), "secret") {
		t.Errorf("the usage JSON holds something CodeBurn knew beyond the numbers: %s", raw)
	}
}
