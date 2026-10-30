package native

import (
	"bytes"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

var codexFixtures = []string{"testdata/codex/parent.jsonl", "testdata/codex/subagent.jsonl"}

func readCodexFile(t *testing.T, path string) CodexRead {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f CodexFile
	rd, err := f.Read(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if rd.Consumed != int64(len(b)) || rd.Bad != 0 || rd.TooLong != 0 {
		t.Fatalf("%s: consumed %d of %d, bad %d, too long %d", path, rd.Consumed, len(b), rd.Bad, rd.TooLong)
	}
	return rd
}

// The fixtures are a thread and its subagent, each call recorded twice. The
// totals were counted apart from this code, from the fixtures (N0's rules:
// one per thread and running total, input less the cached tokens).
func TestCodexFixtures(t *testing.T) {
	var all []Call
	var windows []*PlanWindows
	for _, p := range codexFixtures {
		rd := readCodexFile(t, p)
		all = append(all, rd.Calls...)
		windows = append(windows, rd.Windows)
	}
	if len(all) != 28 {
		t.Fatalf("%d records, want 28 (14 calls, each twice)", len(all))
	}
	calls := dedupe(t, all)
	var sum Tokens
	sessions, models := map[string]bool{}, map[string]bool{}
	for _, c := range calls {
		sum.Input += c.Tokens.Input
		sum.Output += c.Tokens.Output
		sum.CacheRead += c.Tokens.CacheRead
		sum.CacheWrite += c.Tokens.CacheWrite
		sessions[c.Session], models[c.Model] = true, true
		if c.At.Format(time.DateOnly) != "2026-01-15" {
			t.Errorf("call %q at %s", c.Key, c.At)
		}
	}
	if want := (Tokens{Input: 33456, Output: 2982, CacheRead: 309248}); len(calls) != 14 || sum != want {
		t.Fatalf("%d calls, totals %+v; want 14, %+v", len(calls), sum, want)
	}
	// The subagent's tokens count; its session is its thread's root.
	if len(sessions) != 1 || !models["gpt-6.1-terra"] || !models["codex-auto-review"] || len(models) != 2 {
		t.Fatalf("sessions %v, models %v", sessions, models)
	}
	want := &PlanWindows{
		At:   time.Date(2026, 1, 15, 4, 37, 52, 443e6, time.UTC),
		Plan: "Plus",
		Windows: []Window{
			{Label: "5-hour", UsedPct: 8, ResetsAt: time.Unix(1793248965, 0)},
			{Label: "Weekly", UsedPct: 1, ResetsAt: time.Unix(1793835765, 0)},
		},
	}
	if !reflect.DeepEqual(windows[0], want) {
		t.Fatalf("parent's latest windows = %+v, want %+v", windows[0], want)
	}
	if windows[1] == nil || len(windows[1].Windows) != 2 {
		t.Fatalf("subagent's windows = %+v", windows[1])
	}
}

const (
	codexMeta    = `{"timestamp":"2026-01-15T10:00:00Z","type":"session_meta","payload":{"id":"th1","session_id":"root","cwd":"/home/x","source":{"subagent":{}}}}`
	codexContext = `{"timestamp":"2026-01-15T10:00:01Z","type":"turn_context","payload":{"model":"gpt-x","cwd":"/home/x"}}`
	codexUse     = `{"input_tokens":100,"cached_input_tokens":60,"cache_write_input_tokens":5,"output_tokens":7,"total_tokens":107}`
	codexCount   = `{"timestamp":"2026-01-15T10:00:02Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":` + codexUse +
		`,"total_token_usage":{"input_tokens":100,"cached_input_tokens":60,"output_tokens":7,"total_tokens":107}},` +
		`"rate_limits":{"primary":{"used_percent":12.5,"window_minutes":300,"resets_at":1800000000},"secondary":null,"plan_type":"plus","credits":{"balance":"9"}}}}`
	codexRecord = `{"timestamp":"2026-01-15T10:00:02Z","type":"token_usage_record","payload":{"thread_id":"th1","session_id":"root","response_id":"resp1","usage":` +
		codexUse + `,"thread_token_usage":{"total_tokens":107}}}`
)

func readCodexLines(t *testing.T, lines ...string) CodexRead {
	t.Helper()
	var f CodexFile
	rd, err := f.Read(strings.NewReader(strings.Join(lines, "\n") + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	return rd
}

func TestCodexLines(t *testing.T) {
	one := Call{Key: "th1\x00107", Model: "gpt-x", Session: "root", At: time.Date(2026, 1, 15, 10, 0, 2, 0, time.UTC),
		Tokens: Tokens{Input: 40, Output: 7, CacheRead: 60, CacheWrite: 5}}

	// Both records of a call are the same call; so is a repeated event.
	rd := readCodexLines(t, codexMeta, codexContext, codexRecord, codexCount, codexCount)
	if len(rd.Calls) != 3 || rd.Bad != 0 {
		t.Fatalf("read %+v", rd)
	}
	if calls := dedupe(t, rd.Calls); len(calls) != 1 || !reflect.DeepEqual(calls[one.Key], one) {
		t.Fatalf("calls %+v, want only %+v", calls, one)
	}

	// An older Codex writes only token_count.
	if rd := readCodexLines(t, codexMeta, codexContext, codexCount); len(rd.Calls) != 1 || !reflect.DeepEqual(rd.Calls[0], one) {
		t.Fatalf("token_count only: %+v", rd.Calls)
	}
	// A session_meta without a session id is its own root.
	if rd := readCodexLines(t, strings.Replace(codexMeta, `"session_id":"root",`, ``, 1), codexCount); len(rd.Calls) != 1 || rd.Calls[0].Session != "th1" {
		t.Fatalf("no session id: %+v", rd.Calls)
	}

	for name, tc := range map[string]struct {
		lines []string
		calls int
		bad   int
	}{
		"a call before the session_meta": {lines: []string{codexCount}, bad: 1},
		"more cached input than input": {lines: []string{codexMeta, strings.Replace(codexCount, `"cached_input_tokens":60,"cache_write`,
			`"cached_input_tokens":600,"cache_write`, 1)}, bad: 1},
		"a negative count":             {lines: []string{codexMeta, strings.Replace(codexCount, `"output_tokens":7,"total_tokens":107}`, `"output_tokens":-7,"total_tokens":107}`, 1)}, bad: 1},
		"not JSON":                     {lines: []string{codexMeta, `{"type":"token_count"`}, bad: 1},
		"a record without usage":       {lines: []string{codexMeta, `{"timestamp":"2026-01-15T10:00:02Z","type":"token_usage_record","payload":{"thread_id":"th1"}}`}, bad: 1},
		"a bad timestamp":              {lines: []string{codexMeta, strings.Replace(codexCount, `2026-01-15T10:00:02Z`, `soon`, 1)}, bad: 1},
		"other events are not calls":   {lines: []string{codexMeta, `{"type":"event_msg","payload":{"type":"agent_message","message":"token_count"}}`}},
		"response items are not read":  {lines: []string{codexMeta, `{"type":"response_item","payload":{"type":"message","content":[{"text":"token_count session_meta"}]}}`}},
		"a model that is not a string": {lines: []string{codexMeta, `{"type":"turn_context","payload":{"model":{"id":"m"}}}`, codexCount}, calls: 1},
		"a session_meta without an id": {lines: []string{`{"type":"session_meta","payload":{"session_id":"root"}}`, codexCount}, bad: 2},
	} {
		t.Run(name, func(t *testing.T) {
			rd := readCodexLines(t, tc.lines...)
			if len(rd.Calls) != tc.calls || rd.Bad != tc.bad {
				t.Fatalf("calls %d, bad %d; want %d, %d", len(rd.Calls), rd.Bad, tc.calls, tc.bad)
			}
		})
	}
}

// Plan limits that cannot be read leave the windows out and the call in;
// limits on an event without usage still count as limits.
func TestCodexPlanWindows(t *testing.T) {
	rd := readCodexLines(t, codexMeta, codexCount)
	want := &PlanWindows{At: time.Date(2026, 1, 15, 10, 0, 2, 0, time.UTC), Plan: "Plus",
		Windows: []Window{{Label: "5-hour", UsedPct: 12.5, ResetsAt: time.Unix(1800000000, 0)}}}
	if !reflect.DeepEqual(rd.Windows, want) {
		t.Fatalf("windows = %+v, want %+v", rd.Windows, want)
	}
	odd := strings.Replace(codexCount, `"rate_limits":{"primary":{"used_percent":12.5`, `"rate_limits":{"primary":{"used_percent":"lots"`, 1)
	if rd := readCodexLines(t, codexMeta, odd); rd.Windows != nil || len(rd.Calls) != 1 || rd.Bad != 0 {
		t.Fatalf("odd limits: windows %+v, %d calls, %d bad", rd.Windows, len(rd.Calls), rd.Bad)
	}
	limitsOnly := `{"timestamp":"2026-01-15T11:00:00Z","type":"event_msg","payload":{"type":"token_count","info":null,` +
		`"rate_limits":{"primary":{"used_percent":140,"window_minutes":10080,"resets_at":1800000000}}}}`
	rd = readCodexLines(t, codexMeta, codexCount, limitsOnly)
	if len(rd.Calls) != 1 || rd.Windows == nil || !rd.Windows.At.Equal(time.Date(2026, 1, 15, 11, 0, 0, 0, time.UTC)) ||
		rd.Windows.Windows[0].Label != "Weekly" || rd.Windows.Windows[0].UsedPct != 100 || rd.Windows.Plan != "" {
		t.Fatalf("limits only: %+v, windows %+v", rd.Calls, rd.Windows)
	}
}

func TestWindowLabelsAndPlanNames(t *testing.T) {
	for minutes, want := range map[uint64]string{300: "5-hour", 10080: "Weekly", 60: "1-hour", 1440: "1-day", 43200: "30-day", 90: "90-minute"} {
		if got := windowLabel(minutes); got != want {
			t.Errorf("windowLabel(%d) = %q, want %q", minutes, got, want)
		}
	}
	for in, want := range map[string]string{"plus": "Plus", "pro": "Pro", "team_plus": "Team plus", "": "", "x/y": "", "<b>": "", strings.Repeat("p", 40): ""} {
		if got := planName(in); got != want {
			t.Errorf("planName(%q) = %q, want %q", in, got, want)
		}
	}
	now := time.Unix(1800000000, 0)
	p := PlanWindows{Windows: []Window{{Label: "a", ResetsAt: now.Add(-time.Second)}, {Label: "b", ResetsAt: now}, {Label: "c", ResetsAt: now.Add(time.Second)}, {Label: "d"}}}
	if live := p.Live(now); len(live) != 2 || live[0].Label != "c" || live[1].Label != "d" {
		t.Fatalf("Live = %+v, want c and d", live)
	}
}

// A read that continues where the last stopped still knows the thread, its
// session and the model.
func TestCodexFileKeepsItsContextAcrossReads(t *testing.T) {
	b, err := os.ReadFile(codexFixtures[1])
	if err != nil {
		t.Fatal(err)
	}
	whole := readCodexFile(t, codexFixtures[1])
	var f CodexFile
	cut := len(b) / 2
	first, err := f.Read(bytes.NewReader(b[:cut]))
	if err != nil {
		t.Fatal(err)
	}
	rest, err := f.Read(bytes.NewReader(b[first.Consumed:]))
	if err != nil {
		t.Fatal(err)
	}
	if got := append(first.Calls, rest.Calls...); !reflect.DeepEqual(got, whole.Calls) || first.Consumed+rest.Consumed != int64(len(b)) {
		t.Fatalf("two reads found %d calls over %d bytes; one read, %d over %d", len(got), first.Consumed+rest.Consumed, len(whole.Calls), len(b))
	}
}

// Privacy by type, as for Call: plan limits hold a time, a plan word and
// numbers, with labels made here.
func TestPlanWindowsHoldOnlyLimits(t *testing.T) {
	fields := func(v any) []string {
		var out []string
		ty := reflect.TypeOf(v)
		for i := range ty.NumField() {
			out = append(out, ty.Field(i).Name+" "+ty.Field(i).Type.String())
		}
		return out
	}
	if got, want := fields(PlanWindows{}), []string{"At time.Time", "Plan string", "Windows []native.Window"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("PlanWindows fields = %q, want %q", got, want)
	}
	if got, want := fields(Window{}), []string{"Label string", "UsedPct float64", "ResetsAt time.Time"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Window fields = %q, want %q", got, want)
	}
	if got, want := fields(CodexFile{}), []string{"thread string", "session string", "model string"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("CodexFile fields = %q, want %q", got, want)
	}
}

func FuzzCodexFile(f *testing.F) {
	for _, p := range codexFixtures {
		b, err := os.ReadFile(p)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b[:min(len(b), 6000)])
	}
	f.Add([]byte(codexMeta + "\n" + codexContext + "\n" + codexRecord + "\n" + codexCount + "\n"))
	f.Fuzz(func(t *testing.T, in []byte) {
		var cf CodexFile
		rd, err := cf.read(bytes.NewReader(in), 4096)
		if err != nil {
			t.Fatal(err)
		}
		if rd.Consumed < 0 || rd.Consumed > int64(len(in)) || (rd.Consumed > 0 && in[rd.Consumed-1] != '\n') {
			t.Fatalf("consumed %d of %d", rd.Consumed, len(in))
		}
		for _, c := range rd.Calls {
			if c.Key == "" || strings.HasPrefix(c.Key, "\x00") || c.At.IsZero() || len(c.Model) > maxID || len(c.Session) > maxID {
				t.Fatalf("call %+v", c)
			}
			for _, n := range []uint64{c.Tokens.Input, c.Tokens.Output, c.Tokens.CacheRead, c.Tokens.CacheWrite} {
				if n > maxTokens {
					t.Fatalf("count %d out of range", n)
				}
			}
		}
		if w := rd.Windows; w != nil {
			if len(w.Windows) == 0 || len(w.Windows) > 2 || len([]rune(w.Plan)) > maxPlanRunes {
				t.Fatalf("windows %+v", w)
			}
			for _, x := range w.Windows {
				if x.UsedPct < 0 || x.UsedPct > 100 || x.Label == "" {
					t.Fatalf("window %+v", x)
				}
			}
		}
	})
}
