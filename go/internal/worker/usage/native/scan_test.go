package native

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The fixtures' calls are on 2026-01-15 (UTC).
var (
	fixtureNoon = time.Date(2026, 1, 15, 20, 0, 0, 0, time.UTC)
	fixtureDay  = time.Date(2026, 1, 15, 19, 0, 0, 0, time.UTC) // a file time on that day
	claudeToday = Tokens{Input: 12, Output: 2808, CacheRead: 307418, CacheWrite: 43026, CacheWrite1h: 43026}
	codexToday  = Tokens{Input: 33456, Output: 2982, CacheRead: 309248}
)

type scanHome struct {
	t             *testing.T
	claude, codex string
	now           time.Time
	scanner       *Scanner
	maxFiles      int
	maxBytes      int64
}

func newScanHome(t *testing.T) *scanHome {
	t.Helper()
	root := t.TempDir()
	h := &scanHome{t: t, claude: filepath.Join(root, "claude", "projects"), codex: filepath.Join(root, "codex", "sessions"), now: fixtureNoon}
	return h
}

func (h *scanHome) scan() Report {
	h.t.Helper()
	if h.scanner == nil {
		h.scanner = NewScanner(ScanConfig{
			ClaudeDirs: []string{h.claude}, CodexDirs: []string{h.codex},
			MaxFiles: h.maxFiles, MaxBytes: h.maxBytes,
			Now: func() time.Time { return h.now }, Location: time.UTC,
		})
	}
	return h.scanner.Scan()
}

// put writes b at dir/name with the file time at.
func (h *scanHome) put(dir, name string, b []byte, at time.Time) string {
	h.t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		h.t.Fatal(err)
	}
	h.touch(p, at)
	return p
}

func (h *scanHome) touch(p string, at time.Time) {
	h.t.Helper()
	if err := os.Chtimes(p, at, at); err != nil {
		h.t.Fatal(err)
	}
}

func (h *scanHome) fixture(path string) []byte {
	h.t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		h.t.Fatal(err)
	}
	return b
}

func (h *scanHome) putFixtures() {
	h.put(h.claude, "proj/sess.jsonl", h.fixture(claudeFixture), fixtureDay)
	h.put(h.codex, "2026/01/15/rollout-parent.jsonl", h.fixture(codexFixtures[0]), fixtureDay)
	h.put(h.codex, "2026/01/15/rollout-sub.jsonl", h.fixture(codexFixtures[1]), fixtureDay)
}

// claudeCall is a Claude Code line for one call on the fixtures' day.
func claudeCall(id string, at time.Time, out uint64) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"requestId":"r-%s","sessionId":"s-new","message":{"id":%q,"model":"claude-x","usage":{"input_tokens":1,"output_tokens":%d}}}`,
		at.Format(time.RFC3339Nano), id, id, out) + "\n"
}

func TestScanFixtures(t *testing.T) {
	h := newScanHome(t)
	h.putFixtures()
	rep := h.scan()
	if rep.Date != "2026-01-15" || rep.Truncated || rep.Bad != 0 || rep.TooLong != 0 || rep.Unreadable != 0 {
		t.Fatalf("report %+v", rep)
	}
	var size int64
	for _, p := range append([]string{claudeFixture}, codexFixtures...) {
		size += int64(len(h.fixture(p)))
	}
	if rep.BytesRead != size {
		t.Fatalf("read %d bytes, want all %d", rep.BytesRead, size)
	}
	cc := rep.Agents[AgentClaudeCode]
	if cc.Calls != 6 || cc.Sessions != 1 || cc.Tokens != claudeToday || !reflect.DeepEqual(cc.ByModel, map[string]Tokens{"claude-opus-5-5": claudeToday}) || cc.Windows != nil {
		t.Fatalf("claude-code: %+v", cc)
	}
	cx := rep.Agents[AgentCodex]
	if cx.Calls != 14 || cx.Sessions != 1 || cx.Tokens != codexToday || len(cx.ByModel) != 2 {
		t.Fatalf("codex: %+v", cx)
	}
	if sum := cx.ByModel["gpt-6.1-terra"].add(cx.ByModel["codex-auto-review"]); sum != codexToday {
		t.Fatalf("codex by model adds up to %+v, want %+v", sum, codexToday)
	}
	if w := cx.Windows; w == nil || !w.At.Equal(time.Date(2026, 1, 15, 4, 37, 52, 443e6, time.UTC)) || w.Plan != "Plus" || len(w.Windows) != 2 {
		t.Fatalf("codex windows %+v, want the parent's latest", w)
	}
}

// A second scan reads only what is new; a repeated line adds nothing.
func TestScanReadsOnlyWhatIsNew(t *testing.T) {
	h := newScanHome(t)
	h.putFixtures()
	h.scan()
	if rep := h.scan(); rep.BytesRead != 0 || rep.Agents[AgentClaudeCode].Calls != 6 || rep.Agents[AgentCodex].Calls != 14 {
		t.Fatalf("an unchanged rescan: read %d, %+v", rep.BytesRead, rep.Agents)
	}
	p := filepath.Join(h.claude, "proj/sess.jsonl")
	line := claudeCall("msg_new", fixtureDay, 100)
	appendTo(t, p, line+line) // written twice, as Claude Code does
	h.touch(p, fixtureDay.Add(time.Minute))
	rep := h.scan()
	cc := rep.Agents[AgentClaudeCode]
	if rep.BytesRead != int64(2*len(line)) || cc.Calls != 7 || cc.Sessions != 2 || cc.Tokens.Output != claudeToday.Output+100 {
		t.Fatalf("after an append: read %d, %+v", rep.BytesRead, cc)
	}
}

func appendTo(t *testing.T, p, s string) {
	t.Helper()
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

// A file replaced (a new inode) or cut is read again from the start, and
// what it held before is forgotten.
func TestScanRereadsAReplacedOrCutFile(t *testing.T) {
	h := newScanHome(t)
	p := h.put(h.claude, "proj/a.jsonl", []byte(claudeCall("m1", fixtureDay, 10)+claudeCall("m2", fixtureDay, 20)), fixtureDay)
	if rep := h.scan(); rep.Agents[AgentClaudeCode].Calls != 2 {
		t.Fatalf("first scan: %+v", rep.Agents)
	}
	// Replaced by rename, longer than before.
	next := claudeCall("m3", fixtureDay, 30) + claudeCall("m4", fixtureDay, 40) + claudeCall("m5", fixtureDay, 50)
	tmp := h.put(h.claude, "proj/a.jsonl.tmp", []byte(next), fixtureDay)
	if err := os.Rename(tmp, p); err != nil {
		t.Fatal(err)
	}
	rep := h.scan()
	if cc := rep.Agents[AgentClaudeCode]; rep.BytesRead != int64(len(next)) || cc.Calls != 3 || cc.Tokens.Output != 120 {
		t.Fatalf("after a replace: read %d, %+v", rep.BytesRead, cc)
	}
	// Cut in place to one call.
	one := claudeCall("m6", fixtureDay, 60)
	if err := os.WriteFile(p, []byte(one), 0o644); err != nil {
		t.Fatal(err)
	}
	h.touch(p, fixtureDay)
	if cc := h.scan().Agents[AgentClaudeCode]; cc.Calls != 1 || cc.Tokens.Output != 60 {
		t.Fatalf("after a cut: %+v", cc)
	}
}

// A resumed session can repeat calls in a new file: they count once.
func TestScanDedupesAcrossFiles(t *testing.T) {
	h := newScanHome(t)
	h.put(h.claude, "proj/one.jsonl", h.fixture(claudeFixture), fixtureDay)
	h.put(h.claude, "other/two.jsonl", h.fixture(claudeFixture), fixtureDay)
	if cc := h.scan().Agents[AgentClaudeCode]; cc.Calls != 6 || cc.Tokens != claudeToday {
		t.Fatalf("%+v, want the fixture's 6 calls once", cc)
	}
}

// Only today's calls count; a file last changed before midnight is not read.
func TestScanKeepsOnlyToday(t *testing.T) {
	h := newScanHome(t)
	yesterday := fixtureDay.Add(-24 * time.Hour)
	h.put(h.claude, "proj/old.jsonl", []byte(claudeCall("old", yesterday, 5)), yesterday)
	h.put(h.claude, "proj/mixed.jsonl", []byte(claudeCall("y", yesterday, 7)+claudeCall("t", fixtureDay, 11)), fixtureDay)
	rep := h.scan()
	if cc := rep.Agents[AgentClaudeCode]; cc.Calls != 1 || cc.Tokens.Output != 11 {
		t.Fatalf("%+v, want only today's call", cc)
	}
	if want := int64(len(claudeCall("y", yesterday, 7) + claudeCall("t", fixtureDay, 11))); rep.BytesRead != want {
		t.Fatalf("read %d bytes, want %d (yesterday's file is not opened)", rep.BytesRead, want)
	}
}

// At midnight the figures start again; today's files are read afresh.
func TestScanStartsAfreshAtMidnight(t *testing.T) {
	h := newScanHome(t)
	p := h.put(h.claude, "proj/a.jsonl", []byte(claudeCall("d1", fixtureDay, 10)), fixtureDay)
	if cc := h.scan().Agents[AgentClaudeCode]; cc.Calls != 1 {
		t.Fatalf("day one: %+v", cc)
	}
	h.now = fixtureNoon.Add(24 * time.Hour)
	if rep := h.scan(); len(rep.Agents) != 0 || rep.Date != "2026-01-16" {
		t.Fatalf("day two, nothing new: %+v", rep)
	}
	dayTwo := fixtureDay.Add(24 * time.Hour)
	appendTo(t, p, claudeCall("d2", dayTwo, 20))
	h.touch(p, dayTwo)
	if cc := h.scan().Agents[AgentClaudeCode]; cc.Calls != 1 || cc.Tokens.Output != 20 {
		t.Fatalf("day two: %+v, want only its own call", cc)
	}
}

// Bounds: too many files leaves out the oldest; too many bytes stops a file
// part way, and later scans catch up.
func TestScanBounds(t *testing.T) {
	h := newScanHome(t)
	h.maxFiles = 1
	h.put(h.claude, "proj/older.jsonl", []byte(claudeCall("o", fixtureDay, 1)), fixtureDay)
	h.put(h.claude, "proj/newer.jsonl", []byte(claudeCall("n", fixtureDay, 2)), fixtureDay.Add(time.Minute))
	rep := h.scan()
	if cc := rep.Agents[AgentClaudeCode]; !rep.Truncated || cc.Calls != 1 || cc.Tokens.Output != 2 {
		t.Fatalf("one file allowed: truncated %v, %+v", rep.Truncated, cc)
	}

	h = newScanHome(t)
	h.maxBytes = 4096
	h.putFixtures()
	var last Report
	scans := 0
	for last = h.scan(); last.Truncated; last = h.scan() {
		if scans++; scans > 50 {
			t.Fatal("never caught up")
		}
		if last.BytesRead > h.maxBytes {
			t.Fatalf("read %d bytes in one scan, bound %d", last.BytesRead, h.maxBytes)
		}
	}
	if scans == 0 || last.Agents[AgentClaudeCode].Tokens != claudeToday || last.Agents[AgentCodex].Tokens != codexToday {
		t.Fatalf("after %d bounded scans: %+v", scans, last.Agents)
	}
}

func TestScanSkipsSymlinksAndCountsUnreadableFiles(t *testing.T) {
	h := newScanHome(t)
	real := h.put(t.TempDir(), "outside.jsonl", h.fixture(claudeFixture), fixtureDay)
	if err := os.MkdirAll(filepath.Join(h.claude, "proj"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(h.claude, "proj", "link.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(real), filepath.Join(h.claude, "linkdir")); err != nil {
		t.Fatal(err)
	}
	h.put(h.claude, "proj/notes.txt", h.fixture(claudeFixture), fixtureDay)
	if rep := h.scan(); len(rep.Agents) != 0 || rep.BytesRead != 0 {
		t.Fatalf("symlinks and other files read: %+v", rep)
	}

	if os.Geteuid() == 0 {
		t.Skip("root reads any file")
	}
	p := h.put(h.claude, "proj/locked.jsonl", h.fixture(claudeFixture), fixtureDay)
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	d := filepath.Join(h.claude, "lockeddir")
	h.put(d, "x.jsonl", h.fixture(claudeFixture), fixtureDay)
	if err := os.Chmod(d, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(d, 0o755); _ = os.Chmod(p, 0o644) })
	if rep := h.scan(); rep.Unreadable != 2 || len(rep.Agents) != 0 {
		t.Fatalf("unreadable %d, agents %+v; want 2 and none", rep.Unreadable, rep.Agents)
	}
}

// Codex's plan windows come from its newest rollout even when Codex was not
// used today; its calls from that day do not count.
func TestScanCodexWindowsFromAnOlderRollout(t *testing.T) {
	h := newScanHome(t)
	yesterday := fixtureDay.Add(-24 * time.Hour)
	on := func(day, line string) string { return strings.ReplaceAll(line, "2026-01-15", day) }
	h.put(h.codex, "2026/01/13/rollout-older.jsonl", []byte(on("2026-01-13", codexMeta)+"\n"+on("2026-01-13", strings.Replace(codexCount, "12.5", "3", 1))+"\n"), yesterday.Add(-24*time.Hour))
	h.put(h.codex, "2026/01/14/rollout-newer.jsonl", []byte(on("2026-01-14", codexMeta)+"\n"+on("2026-01-14", codexCount)+"\n"), yesterday)
	cx, ok := h.scan().Agents[AgentCodex]
	if !ok || cx.Calls != 0 || cx.Windows == nil || cx.Windows.Windows[0].UsedPct != 12.5 {
		t.Fatalf("codex %+v, want no calls and the newer rollout's windows", cx)
	}
}

func TestScanWithoutFolders(t *testing.T) {
	h := newScanHome(t) // nothing created
	if rep := h.scan(); len(rep.Agents) != 0 || rep.Unreadable != 0 || rep.Truncated {
		t.Fatalf("report %+v, want empty", rep)
	}
}

func TestDirs(t *testing.T) {
	env := map[string]string{}
	getenv := func(k string) string { return env[k] }
	claude, codex := Dirs("/home/u", getenv)
	if !slices.Equal(claude, []string{"/home/u/.claude/projects", "/home/u/.config/claude/projects"}) || !slices.Equal(codex, []string{"/home/u/.codex/sessions"}) {
		t.Fatalf("defaults: %q, %q", claude, codex)
	}
	env["CLAUDE_CONFIG_DIR"], env["CODEX_HOME"] = "/srv/claude", "/srv/codex"
	claude, codex = Dirs("/home/u", getenv)
	if !slices.Contains(claude, "/srv/claude/projects") || !slices.Equal(codex, []string{"/srv/codex/sessions"}) {
		t.Fatalf("from the environment: %q, %q", claude, codex)
	}
	env["CLAUDE_CONFIG_DIR"], env["CODEX_HOME"] = "/home/u/.claude", "relative/codex"
	claude, codex = Dirs("/home/u", getenv)
	if len(claude) != 2 || !slices.Equal(codex, []string{"/home/u/.codex/sessions"}) {
		t.Fatalf("a repeat and a relative path: %q, %q", claude, codex)
	}
}

// Scans and appends on other goroutines, under the race detector.
func TestScanIsRaceFree(t *testing.T) {
	h := newScanHome(t)
	h.putFixtures()
	h.scan() // build the scanner before the goroutines share it
	p := filepath.Join(h.claude, "proj/sess.jsonl")
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			for j := range 10 {
				if i == 0 {
					appendTo(t, p, claudeCall(fmt.Sprintf("race-%d", j), fixtureDay, 1))
				}
				_ = h.scanner.Scan()
			}
		})
	}
	wg.Wait()
	if cc := h.scanner.Scan().Agents[AgentClaudeCode]; cc.Calls != 16 {
		t.Fatalf("%d calls, want 6 + 10", cc.Calls)
	}
}
