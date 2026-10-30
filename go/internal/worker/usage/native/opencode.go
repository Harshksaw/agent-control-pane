package native

import (
	"encoding/json"
	"fmt"
	"time"
)

// OpenCodeArgs are what ro-worker runs `opencode` with: today's statistics
// as JSON, with costs, on a private server, so a worker without OpenCode's
// background service does not start one that stays (N0). The caller runs it
// bounded, like CodeBurn: a timeout, the process group killed, and stdout
// capped.
var OpenCodeArgs = []string{"stats", "--days", "0", "--json", "--cost", "--standalone"}

const (
	// maxStats bounds the JSON read; OpenCode's is about 1.5 KB.
	maxStats = 4 << 20
	// maxCost bounds a day's cost in US dollars; a larger figure is not real.
	maxCost = 1e6
)

// OpenCodeDay is today's usage as OpenCode reports it.
type OpenCodeDay struct {
	// From and To are the range OpenCode covered; From is local midnight.
	From, To time.Time
	// Calls counts OpenCode's steps, one per model call.
	Calls    uint64
	Sessions uint64
	// Tokens.Output includes reasoning, as for the other agents (N0).
	Tokens Tokens
	// CostUSD is OpenCode's own figure, which knows its providers' prices
	// and its free models (spec §7.5).
	CostUSD float64
	// CostIncomplete is set when OpenCode gave no cost.
	CostIncomplete bool
}

// openCodeStats is the part of `opencode stats --json` the usage needs. The
// models, tools and activity lists are never decoded.
type openCodeStats struct {
	Range *struct {
		From *int64 `json:"from"`
		To   *int64 `json:"to"`
	} `json:"range"`
	Sessions *uint64 `json:"sessions"`
	Steps    *uint64 `json:"steps"`
	Tokens   *struct {
		Input     *uint64 `json:"input"`
		Output    *uint64 `json:"output"`
		Reasoning uint64  `json:"reasoning"`
		Cache     *struct {
			Read  *uint64 `json:"read"`
			Write uint64  `json:"write"`
		} `json:"cache"`
	} `json:"tokens"`
	Cost *float64 `json:"cost"`
}

// ParseOpenCodeStats reads the output of `opencode stats` run with
// OpenCodeArgs. Every count must be a whole number in range; a missing
// range, step count, session count or token count makes it unreadable, since
// a zero would be a guess. A missing reasoning or cache write count is 0, and
// a missing cost leaves the cost incomplete.
func ParseOpenCodeStats(b []byte) (OpenCodeDay, error) {
	if len(b) > maxStats {
		return OpenCodeDay{}, fmt.Errorf("%w: more than %d bytes", errUnreadable, maxStats)
	}
	var s openCodeStats
	if err := json.Unmarshal(b, &s); err != nil {
		return OpenCodeDay{}, fmt.Errorf("%w: not the JSON of opencode stats", errUnreadable)
	}
	t := s.Tokens
	if s.Range == nil || s.Range.From == nil || s.Range.To == nil || s.Sessions == nil || s.Steps == nil ||
		t == nil || t.Input == nil || t.Output == nil || t.Cache == nil || t.Cache.Read == nil {
		return OpenCodeDay{}, fmt.Errorf("%w: a field is missing", errUnreadable)
	}
	if *s.Range.From <= 0 || *s.Range.To < *s.Range.From {
		return OpenCodeDay{}, fmt.Errorf("%w: not a time range", errUnreadable)
	}
	d := OpenCodeDay{
		From: time.UnixMilli(*s.Range.From), To: time.UnixMilli(*s.Range.To),
		Calls: *s.Steps, Sessions: *s.Sessions,
		Tokens: Tokens{Input: *t.Input, Output: *t.Output, CacheRead: *t.Cache.Read, CacheWrite: t.Cache.Write},
	}
	for _, n := range []uint64{d.Calls, d.Sessions, d.Tokens.Input, d.Tokens.Output, t.Reasoning, d.Tokens.CacheRead, d.Tokens.CacheWrite} {
		if n > maxTokens {
			return OpenCodeDay{}, fmt.Errorf("%w: a count is out of range", errUnreadable)
		}
	}
	if d.Tokens.Output += t.Reasoning; d.Tokens.Output > maxTokens {
		return OpenCodeDay{}, fmt.Errorf("%w: a count is out of range", errUnreadable)
	}
	switch {
	case s.Cost == nil:
		d.CostIncomplete = true
	case *s.Cost < 0 || *s.Cost > maxCost:
		return OpenCodeDay{}, fmt.Errorf("%w: the cost is out of range", errUnreadable)
	default:
		d.CostUSD = *s.Cost
	}
	return d, nil
}
