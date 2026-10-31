package native

import (
	"bytes"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

const claudeFixture = "testdata/claude-code/today.jsonl"

// dedupe keeps one call per Key, as N4 will; it fails the test when a Key
// comes back with different numbers.
func dedupe(t *testing.T, calls []Call) map[string]Call {
	t.Helper()
	byKey := map[string]Call{}
	for _, c := range calls {
		if prev, ok := byKey[c.Key]; ok && prev.Tokens != c.Tokens {
			t.Fatalf("call %q comes back with %+v and %+v", c.Key, prev.Tokens, c.Tokens)
		}
		byKey[c.Key] = c
	}
	return byKey
}

// The fixture holds 6 calls written on 1–3 lines each, noise entries and one
// rate-limit error Claude Code made itself. The totals were counted apart
// from this code, from the fixture, in N0's way (one per message id and
// request id).
func TestClaudeFixture(t *testing.T) {
	b, err := os.ReadFile(claudeFixture)
	if err != nil {
		t.Fatal(err)
	}
	rd, err := ReadClaude(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if rd.Consumed != int64(len(b)) || rd.Bad != 0 || rd.TooLong != 0 {
		t.Fatalf("consumed %d of %d, bad %d, too long %d", rd.Consumed, len(b), rd.Bad, rd.TooLong)
	}
	if len(rd.Calls) != 12 {
		t.Fatalf("%d usage lines, want 12 (the error entry is not a call)", len(rd.Calls))
	}
	calls := dedupe(t, rd.Calls)
	var sum Tokens
	sessions := map[string]bool{}
	for _, c := range calls {
		sum.Input += c.Tokens.Input
		sum.Output += c.Tokens.Output
		sum.CacheRead += c.Tokens.CacheRead
		sum.CacheWrite += c.Tokens.CacheWrite
		sum.CacheWrite1h += c.Tokens.CacheWrite1h
		sessions[c.Session] = true
		if c.Model != "claude-opus-5-5" || c.At.Format(time.DateOnly) != "2026-01-15" {
			t.Errorf("call %q: model %q at %s", c.Key, c.Model, c.At)
		}
	}
	if want := (Tokens{Input: 12, Output: 2808, CacheRead: 307418, CacheWrite: 43026, CacheWrite1h: 43026}); len(calls) != 6 || sum != want || len(sessions) != 1 {
		t.Fatalf("%d calls, %d sessions, totals %+v; want 6, 1, %+v", len(calls), len(sessions), sum, want)
	}
}

func TestParseClaude(t *testing.T) {
	const ok = `{"type":"assistant","timestamp":"2026-01-15T10:00:00.5Z","requestId":"req_1","sessionId":"s1",` +
		`"message":{"id":"msg_1","model":"claude-x","usage":{"input_tokens":3,"output_tokens":40,"cache_read_input_tokens":500,"cache_creation_input_tokens":60}}}`
	with := func(old, new string) string { return strings.Replace(ok, old, new, 1) }
	for name, tc := range map[string]struct {
		line   string
		ok, bd bool
	}{
		"a call":                            {line: ok, ok: true},
		"unknown fields and id-keyed maps":  {line: with(`"type":"assistant",`, `"type":"assistant","wireIngestContext":{"toolu_1":{"cwd":"/x"}},"cwd":"/home/x",`), ok: true},
		"no request id":                     {line: with(`"requestId":"req_1",`, ``), ok: true},
		"a user line":                       {line: `{"type":"user","message":{"role":"user","content":"assistant"}}`},
		"no assistant at all":               {line: `{"type":"attachment"}`},
		"an empty line":                     {line: ``},
		"assistant in a user's text":        {line: `{"type":"user","message":{"content":"\"assistant\""}}`},
		"no usage":                          {line: with(`,"usage":{"input_tokens":3,"output_tokens":40,"cache_read_input_tokens":500,"cache_creation_input_tokens":60}`, ``)},
		"made by Claude Code":               {line: with(`"claude-x"`, `"<synthetic>"`)},
		"not JSON":                          {line: `{"type":"assistant",`, bd: true},
		"a JSON array":                      {line: `["assistant"]`, bd: true},
		"no message id":                     {line: with(`"id":"msg_1",`, ``), bd: true},
		"no timestamp":                      {line: with(`"timestamp":"2026-01-15T10:00:00.5Z",`, ``), bd: true},
		"a bad timestamp":                   {line: with(`2026-01-15T10:00:00.5Z`, `yesterday`), bd: true},
		"a negative count":                  {line: with(`"output_tokens":40`, `"output_tokens":-40`), bd: true},
		"a fractional count":                {line: with(`"output_tokens":40`, `"output_tokens":4.5`), bd: true},
		"a count as a string":               {line: with(`"output_tokens":40`, `"output_tokens":"40"`), bd: true},
		"a count out of range":              {line: with(`"output_tokens":40`, `"output_tokens":9007199254740993`), bd: true},
		"an id far too long":                {line: with(`"msg_1"`, `"`+strings.Repeat("m", 300)+`"`), bd: true},
		"more hour-long writes than writes": {line: with(`"cache_creation_input_tokens":60}`, `"cache_creation_input_tokens":60,"cache_creation":{"ephemeral_1h_input_tokens":61}}`), bd: true},
	} {
		t.Run(name, func(t *testing.T) {
			c, got, err := ParseClaude([]byte(tc.line))
			if got != tc.ok || (err != nil) != tc.bd {
				t.Fatalf("ParseClaude = %+v, %v, %v; want ok %v, unreadable %v", c, got, err, tc.ok, tc.bd)
			}
			if err != nil && !errors.Is(err, errUnreadable) {
				t.Errorf("err = %v, want errUnreadable", err)
			}
		})
	}
	if c, ok, _ := ParseClaude([]byte(with(`"cache_creation_input_tokens":60}`, `"cache_creation_input_tokens":60,"cache_creation":{"ephemeral_5m_input_tokens":20,"ephemeral_1h_input_tokens":40}}`))); !ok || c.Tokens.CacheWrite != 60 || c.Tokens.CacheWrite1h != 40 {
		t.Fatalf("the hour-long part of the cache writes: %+v", c.Tokens)
	}
	c, _, _ := ParseClaude([]byte(ok))
	want := Call{Key: "msg_1\x00req_1", Model: "claude-x", Session: "s1",
		At: time.Date(2026, 1, 15, 10, 0, 0, 5e8, time.UTC), Tokens: Tokens{Input: 3, Output: 40, CacheRead: 500, CacheWrite: 60}}
	if !reflect.DeepEqual(c, want) {
		t.Fatalf("ParseClaude = %+v, want %+v", c, want)
	}
}

// A last line with no newline may still be being written: it is left, and a
// read from Consumed picks it up once it is whole.
func TestClaudeLeavesAPartialLastLineForTheNextRead(t *testing.T) {
	b, err := os.ReadFile(claudeFixture)
	if err != nil {
		t.Fatal(err)
	}
	whole, err := ReadClaude(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	// Cut inside the line of the fourth usage line.
	cut := 0
	for i, n := 0, 0; i < len(b); i++ {
		if b[i] == '\n' {
			if _, ok, _ := ParseClaude(b[cut:i]); ok {
				if n++; n == 4 {
					cut = (cut + i) / 2
					break
				}
			}
			cut = i + 1
		}
	}
	first, err := ReadClaude(bytes.NewReader(b[:cut]))
	if err != nil {
		t.Fatal(err)
	}
	if first.Consumed == 0 || b[first.Consumed-1] != '\n' || bytes.IndexByte(b[first.Consumed:cut], '\n') >= 0 {
		t.Fatalf("consumed %d of %d: not the end of the last whole line", first.Consumed, cut)
	}
	if len(first.Calls) != 3 || first.Bad != 0 {
		t.Fatalf("first read: %d calls, %d bad; want 3, 0 (the cut line is not read)", len(first.Calls), first.Bad)
	}
	rest, err := ReadClaude(bytes.NewReader(b[first.Consumed:]))
	if err != nil {
		t.Fatal(err)
	}
	if got := append(first.Calls, rest.Calls...); !reflect.DeepEqual(got, whole.Calls) || first.Consumed+rest.Consumed != int64(len(b)) {
		t.Fatalf("two reads found %d calls over %d bytes; one read, %d over %d", len(got), first.Consumed+rest.Consumed, len(whole.Calls), len(b))
	}
}

// A line longer than the limit is skipped whole and counted; the lines after
// it are read, and Consumed moves past it.
func TestClaudeSkipsALineTooLong(t *testing.T) {
	call := func(id string) string {
		return `{"type":"assistant","timestamp":"2026-01-15T10:00:00Z","requestId":"r","sessionId":"s","message":{"id":"` +
			id + `","model":"m","usage":{"input_tokens":1,"output_tokens":2}}}`
	}
	long := call("long")[:len(call("long"))-1] + `,"pad":"` + strings.Repeat("x", 4000) + `"}`
	in := call("a") + "\n" + long + "\n" + call("b") + "\n"
	rd, err := readClaude(strings.NewReader(in), 512)
	if err != nil {
		t.Fatal(err)
	}
	if len(rd.Calls) != 2 || rd.Calls[0].Key != "a\x00r" || rd.Calls[1].Key != "b\x00r" || rd.TooLong != 1 || rd.Consumed != int64(len(in)) {
		t.Fatalf("read %+v", rd)
	}

	// At the real limit too, and a line exactly at it is still read.
	pad := func(n int) string {
		s := call("p")
		return s[:len(s)-1] + `,"pad":"` + strings.Repeat("x", n-len(s)-9) + `"}`
	}
	exact, over := pad(MaxLine), pad(MaxLine+1)
	if len(exact) != MaxLine || len(over) != MaxLine+1 {
		t.Fatalf("pad: %d, %d", len(exact), len(over))
	}
	rd, err = ReadClaude(strings.NewReader(exact + "\n" + over + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(rd.Calls) != 1 || rd.TooLong != 1 {
		t.Fatalf("at the limit: %d calls, %d too long; want 1, 1", len(rd.Calls), rd.TooLong)
	}
}

// Bad lines are counted and skipped; the read goes on.
func TestClaudeCountsBadLinesAndGoesOn(t *testing.T) {
	b, err := os.ReadFile(claudeFixture)
	if err != nil {
		t.Fatal(err)
	}
	in := "{\"type\":\"assistant\",\n\x00\xff \"assistant\"\n" + string(b)
	rd, err := ReadClaude(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if rd.Bad != 2 || len(rd.Calls) != 12 || rd.Consumed != int64(len(in)) {
		t.Fatalf("bad %d, calls %d, consumed %d of %d", rd.Bad, len(rd.Calls), rd.Consumed, len(in))
	}
}

// Privacy by type (spec §4): a Call has room for ids, a model, a session, a
// time and counts, nothing else. A new field fails this test, so whoever adds
// one has to look at what it could carry.
func TestCallHoldsOnlyUsage(t *testing.T) {
	var fields []string
	ct := reflect.TypeFor[Call]()
	for i := range ct.NumField() {
		fields = append(fields, ct.Field(i).Name+" "+ct.Field(i).Type.String())
	}
	want := []string{"Key string", "Model string", "Session string", "At time.Time", "Tokens native.Tokens"}
	if !reflect.DeepEqual(fields, want) {
		t.Fatalf("Call fields = %q, want %q", fields, want)
	}
	tt := reflect.TypeFor[Tokens]()
	for i := range tt.NumField() {
		if tt.Field(i).Type.Kind() != reflect.Uint64 {
			t.Fatalf("Tokens.%s is %s, want uint64", tt.Field(i).Name, tt.Field(i).Type)
		}
	}
}

func FuzzParseClaude(f *testing.F) {
	b, err := os.ReadFile(claudeFixture)
	if err != nil {
		f.Fatal(err)
	}
	for _, line := range bytes.Split(b, []byte("\n")) {
		f.Add(line)
	}
	f.Add([]byte(`{"type":"assistant","message":{"usage":{}}}`))
	f.Fuzz(func(t *testing.T, line []byte) {
		c, ok, err := ParseClaude(line)
		if ok && err != nil {
			t.Fatal("ok with an error")
		}
		if !ok {
			return
		}
		if c.Key == "" || len(c.Key) > 2*maxID+1 || len(c.Model) > maxID || len(c.Session) > maxID || c.At.IsZero() || c.Model == synthetic {
			t.Fatalf("call %+v", c)
		}
		for _, n := range []uint64{c.Tokens.Input, c.Tokens.Output, c.Tokens.CacheRead, c.Tokens.CacheWrite} {
			if n > maxTokens {
				t.Fatalf("count %d out of range", n)
			}
		}
	})
}

func FuzzReadClaude(f *testing.F) {
	b, err := os.ReadFile(claudeFixture)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(b)
	f.Add(b[:len(b)/2])
	f.Add([]byte("\n\n{\"type\":\"assistant\"\n"))
	f.Fuzz(func(t *testing.T, in []byte) {
		rd, err := readClaude(bytes.NewReader(in), 256)
		if err != nil {
			t.Fatal(err)
		}
		// Consumed ends on a newline, and only a line with none is left.
		if rd.Consumed < 0 || rd.Consumed > int64(len(in)) || (rd.Consumed > 0 && in[rd.Consumed-1] != '\n') ||
			bytes.IndexByte(in[rd.Consumed:], '\n') >= 0 {
			t.Fatalf("consumed %d of %d", rd.Consumed, len(in))
		}
		lines := bytes.Count(in[:rd.Consumed], []byte("\n"))
		if len(rd.Calls)+rd.Bad+rd.TooLong > lines {
			t.Fatalf("%d calls, %d bad, %d too long from %d lines", len(rd.Calls), rd.Bad, rd.TooLong, lines)
		}
	})
}
