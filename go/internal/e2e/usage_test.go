package e2e

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeCodeburnScript answers the three commands the worker runs with output
// shaped like CodeBurn 0.9.27's, project names and paths included, which
// must never reach the control plane.
const fakeCodeburnScript = `#!/bin/sh
case "$1" in
  --version) echo "0.9.27" ;;
  report) echo '{"overview": {"cost": 4.5, "calls": 12, "sessions": 2, "cacheHitPercent": 88, "tokens": {"input": 100, "output": 200, "cacheRead": 300, "cacheWrite": 400}}, "projects": [{"name": "E2E-SECRET-PROJECT", "path": "/home/e2e/E2E-SECRET-PATH"}], "models": [{"name": "E2E-SECRET-MODEL"}]}' ;;
  quota) echo '{"providers": [{"id": "claude", "available": true, "plan": "Pro", "windows": [{"label": "5-hour", "usedPct": 61.5, "resetsAt": "2026-10-30T18:00:00Z"}, {"label": "Weekly", "usedPct": 9}]}]}' ;;
esac
`

type workerUsage struct {
	Status        string       `json:"status"`
	Reader        string       `json:"reader"`
	ReaderVersion *string      `json:"reader_version"`
	Detail        *string      `json:"detail"`
	Agents        []agentUsage `json:"agents"`
}

type agentUsage struct {
	AgentType string  `json:"agent_type"`
	Plan      *string `json:"plan"`
	Today     *struct {
		CostUSD         float64 `json:"cost_usd"`
		CostIncomplete  bool    `json:"cost_incomplete"`
		Calls           uint64  `json:"calls"`
		Sessions        uint32  `json:"sessions"`
		InputTokens     uint64  `json:"input_tokens"`
		OutputTokens    uint64  `json:"output_tokens"`
		CacheReadTokens uint64  `json:"cache_read_tokens"`
		CacheHitPct     float64 `json:"cache_hit_pct"`
	} `json:"today"`
	Quota []struct {
		Label    string     `json:"label"`
		UsedPct  float64    `json:"used_pct"`
		ResetsAt *time.Time `json:"resets_at"`
	} `json:"quota"`
	QuotaUnavailable bool       `json:"quota_unavailable"`
	QuotaAsOf        *time.Time `json:"quota_as_of"`
}

// waitForUsage polls the owner's worker list until the worker has a usage
// report with status, and returns it with the raw JSON of the list.
func waitForUsage(t *testing.T, owner *user, workerID, status string) (workerUsage, string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		var list struct {
			Workers []struct {
				ID    string       `json:"id"`
				Usage *workerUsage `json:"usage"`
			} `json:"workers"`
		}
		if code := owner.call(http.MethodGet, "/api/v1/workers", nil, &list); code != http.StatusOK {
			t.Fatalf("GET workers = %d", code)
		}
		for _, w := range list.Workers {
			if w.ID == workerID && w.Usage != nil && w.Usage.Status == status {
				return *w.Usage, ""
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no usage with status %q for %s: %+v", status, workerID, list)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// TestAWorkerReportsItsAIUsageToTheDashboard: a real worker with a CodeBurn on
// its PATH reaches GET /api/v1/workers with status ok and the figures, and
// nothing CodeBurn knew beyond the numbers (D-053).
func TestAWorkerReportsItsAIUsageToTheDashboard(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell-script CodeBurn")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "codeburn"), []byte(fakeCodeburnScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)
	cfg := joinWorker(t, cp, owner.joinCode())
	cfg.UsageFirstRead, cfg.UsageInterval = 20*time.Millisecond, time.Hour
	cfg.UsageReader = "codeburn" // D-053's reader; the native one is in usage_native_test.go
	w := startWorker(t, cfg)

	u, _ := waitForUsage(t, owner, w.ID, "ok")
	if u.Reader != "codeburn" || u.ReaderVersion == nil || *u.ReaderVersion != "0.9.27" {
		t.Fatalf("reader = %q %v", u.Reader, u.ReaderVersion)
	}
	var claude *int
	for i, a := range u.Agents {
		if a.AgentType == "claude-code" {
			claude = &i
		}
	}
	if claude == nil {
		t.Fatalf("no claude-code in %+v", u.Agents)
	}
	a := u.Agents[*claude]
	if a.Today == nil || a.Today.CostUSD != 4.5 || a.Today.Calls != 12 || a.Today.InputTokens != 100 || a.Today.OutputTokens != 200 || a.Today.CacheHitPct != 88 {
		t.Errorf("today = %+v", a.Today)
	}
	if a.Plan == nil || *a.Plan != "Pro" || len(a.Quota) != 2 || a.Quota[0].Label != "5-hour" || a.Quota[0].UsedPct != 61.5 ||
		a.Quota[0].ResetsAt == nil || a.Quota[1].ResetsAt != nil {
		t.Errorf("plan %v quota %+v", a.Plan, a.Quota)
	}

	// The whole worker JSON, as the owner's browser gets it, holds no name.
	var raw map[string]any
	if code := owner.call(http.MethodGet, "/api/v1/workers/"+w.ID, nil, &raw); code != http.StatusOK {
		t.Fatalf("GET worker = %d", code)
	}
	if text := strings.ToLower(toJSONString(t, raw)); strings.Contains(text, "secret") {
		t.Errorf("the worker JSON holds something CodeBurn knew beyond the numbers: %s", text)
	}
}

// Without CodeBurn the worker says so, and keeps running.
func TestAWorkerWithoutCodeBurnSaysSo(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // nothing on it, not even codeburn
	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)
	cfg := joinWorker(t, cp, owner.joinCode())
	cfg.UsageFirstRead, cfg.UsageInterval = 20*time.Millisecond, time.Hour
	cfg.UsageReader = "codeburn" // D-053's reader; the native one is in usage_native_test.go
	w := startWorker(t, cfg)
	u, _ := waitForUsage(t, owner, w.ID, "not_installed")
	if len(u.Agents) != 0 || u.Detail == nil || *u.Detail == "" {
		t.Fatalf("usage = %+v", u)
	}
	owner.waitForSession(w.ID) // its terminal works as before
}

// RO_USAGE=off says so at once, and runs nothing.
func TestAWorkerWithUsageOffSaysSo(t *testing.T) {
	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)
	cfg := joinWorker(t, cp, owner.joinCode())
	cfg.UsageOff = true
	w := startWorker(t, cfg)
	waitForUsage(t, owner, w.ID, "off")
}

func toJSONString(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
