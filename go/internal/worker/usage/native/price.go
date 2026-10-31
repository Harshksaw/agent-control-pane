package native

import (
	"maps"
	"slices"
)

// Price is a model's API price in US dollars per token.
type Price struct {
	Input, Output, CacheRead, CacheWrite float64
	// CacheWrite1h prices cache writes kept for an hour; zero means
	// CacheWrite prices them too.
	CacheWrite1h float64
}

// prices is updated by hand at each release (spec §7.3). The figures are
// LiteLLM's (model_prices_and_context_window.json, MIT), the list CodeBurn
// reads, as of 30 Oct 2026. Anthropic prices a cache write kept for an hour
// at twice the input price; with that, these give CodeBurn's cost for the
// same day's Claude Code calls to the cent (N5). A model missing here is
// never guessed: its tokens count, its cost does not (cost_incomplete).
// OpenCode reports its own cost and is not priced here (spec §7.5).
var prices = map[string]Price{
	"claude-fable-5":    {Input: 10e-6, Output: 50e-6, CacheRead: 1e-6, CacheWrite: 12.5e-6, CacheWrite1h: 20e-6},
	"claude-fable-5-1":  {Input: 10e-6, Output: 50e-6, CacheRead: 0.25e-6, CacheWrite: 12.5e-6, CacheWrite1h: 20e-6},
	"claude-opus-5":     {Input: 5e-6, Output: 25e-6, CacheRead: 0.5e-6, CacheWrite: 6.25e-6, CacheWrite1h: 10e-6},
	"claude-opus-5-5":   {Input: 4e-6, Output: 20e-6, CacheRead: 0.2e-6, CacheWrite: 5e-6, CacheWrite1h: 8e-6},
	"claude-sonnet-5":   {Input: 2e-6, Output: 10e-6, CacheRead: 0.2e-6, CacheWrite: 2.5e-6, CacheWrite1h: 4e-6},
	"claude-sonnet-5-5": {Input: 2e-6, Output: 10e-6, CacheRead: 0.1e-6, CacheWrite: 2.5e-6, CacheWrite1h: 4e-6},
	"claude-haiku-5-5":  {Input: 0.1e-6, Output: 0.5e-6, CacheRead: 0.01e-6, CacheWrite: 0.125e-6, CacheWrite1h: 0.2e-6},
	"gpt-6-astra":       {Input: 10e-6, Output: 50e-6, CacheRead: 1e-6, CacheWrite: 12.5e-6},
	"gpt-6-luna":        {Input: 0.1e-6, Output: 0.5e-6, CacheRead: 0.01e-6, CacheWrite: 0.125e-6},
	"gpt-6-rosalind":    {Input: 15e-6, Output: 75e-6, CacheRead: 1.5e-6, CacheWrite: 18.75e-6},
	"gpt-6-sol":         {Input: 2e-6, Output: 10e-6, CacheRead: 0.2e-6, CacheWrite: 2.5e-6},
	"gpt-6.1-sol":       {Input: 2e-6, Output: 10e-6, CacheRead: 0.1e-6, CacheWrite: 2.5e-6},
	"gpt-6.1-terra":     {Input: 1e-6, Output: 5e-6, CacheRead: 0.05e-6, CacheWrite: 1.25e-6},
}

// Cost prices a day's tokens by model. incomplete is set when a model with
// tokens has no price: those tokens are left out of usd.
func Cost(byModel map[string]Tokens) (usd float64, incomplete bool) {
	// In a fixed order, so the same tokens always give the same sum.
	for _, model := range slices.Sorted(maps.Keys(byModel)) {
		t := byModel[model]
		if t == (Tokens{}) {
			continue
		}
		p, ok := prices[model]
		if !ok {
			incomplete = true
			continue
		}
		hour := p.CacheWrite1h
		if hour == 0 {
			hour = p.CacheWrite
		}
		usd += float64(t.Input)*p.Input + float64(t.Output)*p.Output + float64(t.CacheRead)*p.CacheRead +
			float64(t.CacheWrite-t.CacheWrite1h)*p.CacheWrite + float64(t.CacheWrite1h)*hour
	}
	return usd, incomplete
}

// CacheHitPct is the share of input read from the cache, as CodeBurn counts
// it: cache reads over cache reads and uncached input (N0).
func CacheHitPct(t Tokens) float64 {
	if t.CacheRead+t.Input == 0 {
		return 0
	}
	return 100 * float64(t.CacheRead) / float64(t.CacheRead+t.Input)
}
