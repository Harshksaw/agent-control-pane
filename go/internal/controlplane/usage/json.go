package usage

import "time"

// JSON is WorkerUsage in the OpenAPI document.
type JSON struct {
	Status        string      `json:"status"`
	Reader        string      `json:"reader"`
	ReaderVersion *string     `json:"reader_version"`
	CollectedAt   time.Time   `json:"collected_at"`
	Day           *string     `json:"day"`
	Detail        *string     `json:"detail"`
	Agents        []AgentJSON `json:"agents"`
}

// AgentJSON is one agent's usage.
type AgentJSON struct {
	AgentType        string       `json:"agent_type"`
	Plan             *string      `json:"plan"`
	Today            *TodayJSON   `json:"today"`
	Quota            []WindowJSON `json:"quota"`
	QuotaUnavailable bool         `json:"quota_unavailable"`
	// QuotaAsOf is null when the windows were read live.
	QuotaAsOf *time.Time `json:"quota_as_of"`
}

// TodayJSON is AgentUsageToday.
type TodayJSON struct {
	CostUSD          float64 `json:"cost_usd"`
	Calls            uint64  `json:"calls"`
	Sessions         uint32  `json:"sessions"`
	InputTokens      uint64  `json:"input_tokens"`
	OutputTokens     uint64  `json:"output_tokens"`
	CacheReadTokens  uint64  `json:"cache_read_tokens"`
	CacheWriteTokens uint64  `json:"cache_write_tokens"`
	CacheHitPct      float64 `json:"cache_hit_pct"`
	CostIncomplete   bool    `json:"cost_incomplete"`
}

// WindowJSON is one plan window.
type WindowJSON struct {
	Label    string     `json:"label"`
	UsedPct  float64    `json:"used_pct"`
	ResetsAt *time.Time `json:"resets_at"`
}

// View is the worker's usage for the API: nil when it has never reported
// since the control plane started.
func (s *Store) View(workerID string) *JSON {
	r, ok := s.Get(workerID)
	if !ok {
		return nil
	}
	out := &JSON{
		Status: string(r.Status), Reader: r.Reader, CollectedAt: r.CollectedAt,
		ReaderVersion: nilIfEmpty(r.ReaderVersion), Day: nilIfEmpty(r.Day), Detail: nilIfEmpty(r.Detail),
		Agents: make([]AgentJSON, 0, len(r.Agents)),
	}
	for _, a := range r.Agents {
		aj := AgentJSON{AgentType: a.AgentType, Plan: nilIfEmpty(a.Plan), QuotaUnavailable: a.QuotaUnavailable, Quota: make([]WindowJSON, 0, len(a.Quota))}
		if !a.QuotaAsOf.IsZero() {
			at := a.QuotaAsOf
			aj.QuotaAsOf = &at
		}
		if t := a.Today; t != nil {
			tj := TodayJSON(*t)
			aj.Today = &tj
		}
		for _, w := range a.Quota {
			wj := WindowJSON{Label: w.Label, UsedPct: w.UsedPct}
			if !w.ResetsAt.IsZero() {
				at := w.ResetsAt
				wj.ResetsAt = &at
			}
			aj.Quota = append(aj.Quota, wj)
		}
		out.Agents = append(out.Agents, aj)
	}
	return out
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
