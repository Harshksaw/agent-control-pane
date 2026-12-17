package api_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
)

func usageOf(t *testing.T, e *env, token, id string) (value any, present bool) {
	t.Helper()
	var w map[string]any
	if code := e.get(t, token, "/api/v1/workers/"+id, &w); code != http.StatusOK {
		t.Fatalf("GET worker = %d", code)
	}
	value, present = w["usage"]
	return value, present
}

func sampleReport() *workerv1.UsageReport {
	return &workerv1.UsageReport{
		Status: workerv1.UsageReport_STATUS_OK, Reader: "codeburn", ReaderVersion: "0.9.29",
		CollectedUnixMs: time.Now().UnixMilli(), Day: time.Now().Format("2006-01-02"),
		Agents: []*workerv1.UsageReport_AgentUsage{{
			AgentType: "claude-code", Plan: "Max 5x",
			Today: &workerv1.UsageReport_Today{CostUsd: 3.25, Calls: 40, Sessions: 2, InputTokens: 5, OutputTokens: 6, CacheReadTokens: 7, CacheWriteTokens: 8, CacheHitPct: 99},
			Quota: []*workerv1.UsageReport_QuotaWindow{{Label: "5-hour", UsedPct: 40}},
		}},
	}
}

func TestWorkerShowsItsUsage(t *testing.T) {
	e := newEnv(t, envOptions{usage: true})
	token := e.signIn(t)
	id := e.openWorker(t, e.ownerID)

	if v, ok := usageOf(t, e, token, id); !ok || v != nil {
		t.Fatalf("before any report: usage = %v (present %v), want null", v, ok)
	}
	e.usage.FromWorker(context.Background(), id, []string{"claude-code"}, sampleReport())

	check := func(w map[string]any) {
		t.Helper()
		u, _ := w["usage"].(map[string]any)
		if u == nil || u["status"] != "ok" || u["reader"] != "codeburn" || u["reader_version"] != "0.9.29" || u["detail"] != nil {
			t.Fatalf("usage = %v", w["usage"])
		}
		agents := u["agents"].([]any)
		a := agents[0].(map[string]any)
		today := a["today"].(map[string]any)
		quota := a["quota"].([]any)[0].(map[string]any)
		if a["agent_type"] != "claude-code" || a["plan"] != "Max 5x" || today["cost_usd"] != 3.25 || today["calls"] != float64(40) ||
			today["cache_hit_pct"] != float64(99) || quota["label"] != "5-hour" || quota["used_pct"] != float64(40) || quota["resets_at"] != nil {
			t.Fatalf("agent = %v", a)
		}
		// D-058's fields are always sent: a CodeBurn report is complete and
		// its windows are live.
		if v, ok := today["cost_incomplete"]; !ok || v != false {
			t.Fatalf("cost_incomplete = %v (present %v), want false", v, ok)
		}
		if v, ok := a["quota_as_of"]; !ok || v != nil {
			t.Fatalf("quota_as_of = %v (present %v), want null", v, ok)
		}
	}
	var one map[string]any
	e.get(t, token, "/api/v1/workers/"+id, &one)
	check(one)
	// The cards need it too: the list carries it.
	var list struct {
		Workers []map[string]any `json:"workers"`
	}
	e.get(t, token, "/api/v1/workers", &list)
	if len(list.Workers) != 1 {
		t.Fatalf("workers = %v", list.Workers)
	}
	check(list.Workers[0])
}

func TestUsageIsOnlyForTheWorkersOwner(t *testing.T) {
	e := newEnv(t, envOptions{usage: true})
	e.signIn(t)
	id := e.openWorker(t, e.ownerID)
	e.usage.FromWorker(context.Background(), id, []string{"claude-code"}, sampleReport())
	other, _ := e.addAccount(t, "other@example.com")

	if code := e.get(t, other, "/api/v1/workers/"+id, nil); code != http.StatusNotFound {
		t.Errorf("another account's GET = %d, want 404", code)
	}
	var list struct {
		Workers []map[string]any `json:"workers"`
	}
	if code := e.get(t, other, "/api/v1/workers", &list); code != http.StatusOK || len(list.Workers) != 0 {
		t.Errorf("another account's list = %d %v, want none", code, list.Workers)
	}
	if code := e.get(t, "", "/api/v1/workers/"+id, nil); code != http.StatusUnauthorized {
		t.Errorf("without a session = %d, want 401", code)
	}
}

func TestUsageIsKeptAfterDisconnectAndForgottenWithTheWorker(t *testing.T) {
	e := newEnv(t, envOptions{usage: true})
	token := e.signIn(t)
	id := e.openWorker(t, e.ownerID)
	e.usage.FromWorker(context.Background(), id, []string{"claude-code"}, sampleReport())
	// The worker is not connected at all: the report is still shown.
	if v, _ := usageOf(t, e, token, id); v == nil {
		t.Fatal("a disconnected worker lost its usage")
	}
	if code := e.revoke(t, token, id); code != http.StatusNoContent {
		t.Fatalf("revoke = %d", code)
	}
	if _, ok := e.usage.Get(id); ok {
		t.Fatal("a revoked worker kept its report")
	}
}

func TestUsageIsAbsentWhenNotServed(t *testing.T) {
	e := newEnv(t, envOptions{})
	token := e.signIn(t)
	id := e.openWorker(t, e.ownerID)
	if _, ok := usageOf(t, e, token, id); ok {
		t.Fatal("usage is present without the usage store")
	}
}
