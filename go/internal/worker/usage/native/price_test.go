package native

import (
	"bytes"
	"math"
	"os"
	"strings"
	"testing"
)

func near(a, b float64) bool { return math.Abs(a-b) < 0.00005 }

// The table gives CodeBurn's cost for the same real calls (N5): Claude Code on
// 30 Oct, every cache write kept for an hour; Codex on 28 Oct, where
// codex-auto-review has no price, so CodeBurn's $0.1133 is an estimate this
// reader does not make.
func TestCostMatchesCodeBurnOnRealDays(t *testing.T) {
	usd, incomplete := Cost(map[string]Tokens{
		"claude-opus-5-5": {Input: 604, Output: 273685, CacheRead: 70193021, CacheWrite: 481131, CacheWrite1h: 481131},
	})
	if !near(usd, 23.3638) || incomplete {
		t.Fatalf("Claude Code, 30 Oct: $%.4f incomplete %v; CodeBurn $23.3638", usd, incomplete)
	}
	usd, incomplete = Cost(map[string]Tokens{
		"gpt-6.1-terra":     {Input: 59584, Output: 4280, CacheRead: 498432},
		"codex-auto-review": {Input: 21036, Output: 1129, CacheRead: 91392},
	})
	if !near(usd, 0.1059) || !incomplete {
		t.Fatalf("Codex, 28 Oct: $%.4f incomplete %v; want $0.1059 and incomplete", usd, incomplete)
	}
}

func TestCost(t *testing.T) {
	p := prices["claude-opus-5-5"]
	usd, _ := Cost(map[string]Tokens{"claude-opus-5-5": {CacheWrite: 100, CacheWrite1h: 40}})
	if !near(usd*1e6, (60*p.CacheWrite+40*p.CacheWrite1h)*1e6) {
		t.Fatalf("five-minute and hour-long writes priced apart: %v", usd)
	}
	if usd, incomplete := Cost(map[string]Tokens{"unknown": {}}); usd != 0 || incomplete {
		t.Fatalf("a model without tokens: $%v incomplete %v", usd, incomplete)
	}
	if usd, incomplete := Cost(nil); usd != 0 || incomplete {
		t.Fatalf("nothing: $%v incomplete %v", usd, incomplete)
	}
	// A model without an hour price prices those writes as the others.
	usd, _ = Cost(map[string]Tokens{"gpt-6.1-terra": {CacheWrite: 10, CacheWrite1h: 10}})
	if !near(usd*1e6, 10*prices["gpt-6.1-terra"].CacheWrite*1e6) {
		t.Fatalf("an hour-long write without an hour price: %v", usd)
	}
}

// Anthropic's rule holds for every Claude row: a cache write costs 1.25 times
// the input, one kept for an hour twice. A mistyped figure fails here.
func TestClaudePricesFollowAnthropicsCacheRule(t *testing.T) {
	for model, p := range prices {
		if !strings.HasPrefix(model, "claude-") {
			if p.CacheWrite1h != 0 {
				t.Errorf("%s: an hour price outside Claude", model)
			}
			continue
		}
		if !near(p.CacheWrite*1e6, 1.25*p.Input*1e6) || !near(p.CacheWrite1h*1e6, 2*p.Input*1e6) {
			t.Errorf("%s: cache write %v and hour write %v for input %v", model, p.CacheWrite, p.CacheWrite1h, p.Input)
		}
		if p.Output <= p.Input || p.CacheRead >= p.Input {
			t.Errorf("%s: output %v, cache read %v for input %v", model, p.Output, p.CacheRead, p.Input)
		}
	}
}

// unpriced lists models the fixtures use that have no published price. A new
// model in a fixture fails this test until it is priced or listed here.
var unpriced = map[string]bool{"codex-auto-review": true}

func TestEveryFixtureModelIsPriced(t *testing.T) {
	models := map[string]bool{}
	rd, err := ReadClaude(bytes.NewReader(must(os.ReadFile(claudeFixture))))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range rd.Calls {
		models[c.Model] = true
	}
	for _, p := range codexFixtures {
		var f CodexFile
		rd, err := f.Read(bytes.NewReader(must(os.ReadFile(p))))
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range rd.Calls {
			models[c.Model] = true
		}
	}
	if len(models) < 3 {
		t.Fatalf("models %v: the fixtures were not read", models)
	}
	for m := range models {
		if _, ok := prices[m]; !ok && !unpriced[m] {
			t.Errorf("model %q in the fixtures has no price", m)
		}
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

func TestCacheHitPct(t *testing.T) {
	for _, tc := range []struct {
		t    Tokens
		want float64
	}{
		{Tokens{}, 0},
		{Tokens{Input: 344, CacheRead: 27643019, CacheWrite: 292364}, 100 * 27643019 / float64(27643019+344)},
		{Tokens{Input: 80620, CacheRead: 589824}, 100 * 589824 / float64(589824+80620)},
		{Tokens{Input: 10}, 0},
	} {
		if got := CacheHitPct(tc.t); !near(got, tc.want) {
			t.Errorf("CacheHitPct(%+v) = %v, want %v", tc.t, got, tc.want)
		}
	}
	// CodeBurn shows 88 for the Codex day.
	if got := CacheHitPct(Tokens{Input: 80620, CacheRead: 589824}); math.Round(got) != 88 {
		t.Errorf("Codex, 28 Oct: %v, CodeBurn 88", got)
	}
}
