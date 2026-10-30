package native

import (
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const openCodeFixture = "testdata/opencode/stats-today.json"

// The fixture is a real `opencode stats` output (N0), scrubbed. Its numbers
// match CodeBurn's for the same day once reasoning is added to output.
func TestOpenCodeFixture(t *testing.T) {
	b, err := os.ReadFile(openCodeFixture)
	if err != nil {
		t.Fatal(err)
	}
	d, err := ParseOpenCodeStats(b)
	if err != nil {
		t.Fatal(err)
	}
	want := OpenCodeDay{
		From: time.UnixMilli(1793343600000), To: time.UnixMilli(1793397111802),
		Calls: 28, Sessions: 1,
		Tokens: Tokens{Input: 156638, Output: 7078 + 7009, CacheRead: 1075328},
	}
	if !reflect.DeepEqual(d, want) {
		t.Fatalf("ParseOpenCodeStats = %+v, want %+v", d, want)
	}
}

func TestParseOpenCodeStats(t *testing.T) {
	const ok = `{"range":{"from":1793343600000,"to":1793397111802},"sessions":2,"subagents":1,"steps":5,` +
		`"tokens":{"input":100,"output":20,"reasoning":3,"cache":{"read":400,"write":7}},"cost":0.25,` +
		`"models":[{"model":{"id":"m","providerID":"p"}}],"tools":{"usage":[{"name":"bash"}]}}`
	with := func(old, new string) string {
		if !strings.Contains(ok, old) {
			t.Fatalf("%q is not in the sample", old)
		}
		return strings.Replace(ok, old, new, 1)
	}
	full := OpenCodeDay{From: time.UnixMilli(1793343600000), To: time.UnixMilli(1793397111802), Calls: 5, Sessions: 2,
		Tokens: Tokens{Input: 100, Output: 23, CacheRead: 400, CacheWrite: 7}, CostUSD: 0.25}
	for name, tc := range map[string]struct {
		in   string
		want *OpenCodeDay // nil: unreadable
	}{
		"a day": {in: ok, want: &full},
		"no cost": {in: with(`,"cost":0.25`, ``), want: func() *OpenCodeDay {
			d := full
			d.CostUSD, d.CostIncomplete = 0, true
			return &d
		}()},
		"no reasoning or cache write": {in: with(`"reasoning":3,"cache":{"read":400,"write":7}`, `"cache":{"read":400}`), want: func() *OpenCodeDay {
			d := full
			d.Tokens.Output, d.Tokens.CacheWrite = 20, 0
			return &d
		}()},
		"odd models and tools are not read": {in: with(`"models":[{"model":{"id":"m","providerID":"p"}}]`, `"models":"x","tools":7`), want: &full},
		"not JSON":                          {in: `opencode: command not found`},
		"a JSON array":                      {in: `[]`},
		"no range":                          {in: with(`"range":{"from":1793343600000,"to":1793397111802},`, ``)},
		"a range backwards":                 {in: with(`"to":1793397111802`, `"to":1`)},
		"no steps":                          {in: with(`"steps":5,`, ``)},
		"no sessions":                       {in: with(`"sessions":2,`, ``)},
		"no input count":                    {in: with(`"input":100,`, ``)},
		"no cache read":                     {in: with(`"read":400,`, ``)},
		"a negative count":                  {in: with(`"output":20`, `"output":-20`)},
		"a fractional count":                {in: with(`"steps":5`, `"steps":5.5`)},
		"a count as a string":               {in: with(`"input":100`, `"input":"100"`)},
		"a count out of range":              {in: with(`"input":100`, `"input":9007199254740993`)},
		"output and reasoning too large":    {in: with(`"output":20,"reasoning":3`, `"output":9007199254740000,"reasoning":9000`)},
		"a negative cost":                   {in: with(`"cost":0.25`, `"cost":-1`)},
		"a cost out of range":               {in: with(`"cost":0.25`, `"cost":1e9`)},
		"far too long":                      {in: ok[:len(ok)-1] + `,"pad":"` + strings.Repeat("x", maxStats) + `"}`},
	} {
		t.Run(name, func(t *testing.T) {
			d, err := ParseOpenCodeStats([]byte(tc.in))
			if tc.want == nil {
				if !errors.Is(err, errUnreadable) {
					t.Fatalf("ParseOpenCodeStats = %+v, %v; want errUnreadable", d, err)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(d, *tc.want) {
				t.Fatalf("ParseOpenCodeStats = %+v, %v; want %+v", d, err, *tc.want)
			}
		})
	}
}

// --days 0 is today, from local midnight (N0); --standalone keeps a worker
// without OpenCode's service from starting one that stays.
func TestOpenCodeArgs(t *testing.T) {
	want := []string{"stats", "--days", "0", "--json", "--cost", "--standalone"}
	if !slices.Equal(OpenCodeArgs, want) {
		t.Fatalf("OpenCodeArgs = %q, want %q", OpenCodeArgs, want)
	}
}

// Privacy by type, as for Call: numbers and times only.
func TestOpenCodeDayHoldsOnlyNumbers(t *testing.T) {
	var fields []string
	ty := reflect.TypeFor[OpenCodeDay]()
	for i := range ty.NumField() {
		fields = append(fields, ty.Field(i).Name+" "+ty.Field(i).Type.String())
	}
	want := []string{"From time.Time", "To time.Time", "Calls uint64", "Sessions uint64", "Tokens native.Tokens", "CostUSD float64", "CostIncomplete bool"}
	if !reflect.DeepEqual(fields, want) {
		t.Fatalf("OpenCodeDay fields = %q, want %q", fields, want)
	}
}

func FuzzParseOpenCodeStats(f *testing.F) {
	b, err := os.ReadFile(openCodeFixture)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(b)
	f.Add([]byte(`{"range":{"from":1,"to":2},"sessions":0,"steps":0,"tokens":{"input":0,"output":0,"cache":{"read":0}}}`))
	f.Fuzz(func(t *testing.T, in []byte) {
		d, err := ParseOpenCodeStats(in)
		if err != nil {
			if !errors.Is(err, errUnreadable) {
				t.Fatalf("err = %v, want errUnreadable", err)
			}
			return
		}
		if d.From.After(d.To) || d.CostUSD < 0 || d.CostUSD > maxCost || (d.CostIncomplete && d.CostUSD != 0) {
			t.Fatalf("day %+v", d)
		}
		for _, n := range []uint64{d.Calls, d.Sessions, d.Tokens.Input, d.Tokens.Output, d.Tokens.CacheRead, d.Tokens.CacheWrite} {
			if n > maxTokens {
				t.Fatalf("count %d out of range", n)
			}
		}
	})
}
