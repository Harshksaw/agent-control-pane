package terminals_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store/memory"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/terminals"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/clock"
)

func serveRoutes(t *testing.T, e *terminals.Endpoints) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/workers/{id}/sessions", e.ListForWorker)
	mux.HandleFunc("GET /api/v1/sessions/{id}/stream", e.ServeStream)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

func getJSON(t *testing.T, url string) (int, string, map[string]any) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode %s: %v", url, err)
	}
	return resp.StatusCode, resp.Header.Get("Content-Type"), body
}

func TestListForWorkerShape(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	seedWorker(t, st, "worker_x")
	clk := clock.NewFake(fixedClock.Now())
	svc := terminals.New(st, clk, quiet)
	older, err := svc.Ensure(ctx, "worker_x", "ro-old", "claude-code", "/srv/a")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.RecordExit(ctx, older.ID); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Minute)
	newer, err := svc.Ensure(ctx, "worker_x", "ro-main", "claude-code", "/srv/b")
	if err != nil {
		t.Fatal(err)
	}

	hub := terminals.NewHub()
	e := terminals.NewEndpoints(svc, hub, terminals.NewBridge(svc, hub, gateway.NewRegistry(), quiet), nil, quiet)
	base := serveRoutes(t, e)

	code, ctype, body := getJSON(t, base+"/api/v1/workers/worker_x/sessions")
	if code != http.StatusOK || ctype != "application/json" {
		t.Fatalf("status %d, content type %q", code, ctype)
	}
	list, ok := body["sessions"].([]any)
	if !ok || len(list) != 2 {
		t.Fatalf("body = %v, want two sessions", body)
	}
	first, second := list[0].(map[string]any), list[1].(map[string]any)
	if first["id"] != newer.ID || second["id"] != older.ID {
		t.Fatalf("order = %v, %v; want newest first", first["id"], second["id"])
	}
	wantKeys := []string{"id", "tmux_name", "agent_type", "status", "started_at", "ended_at"}
	for _, k := range wantKeys {
		if _, ok := first[k]; !ok {
			t.Fatalf("session %v has no %q", first, k)
		}
	}
	if len(first) != len(wantKeys) {
		t.Fatalf("session %v has keys beyond %v; update the OpenAPI schema first", first, wantKeys)
	}
	if first["tmux_name"] != "ro-main" || first["agent_type"] != "claude-code" || first["status"] != "running" || first["ended_at"] != nil {
		t.Fatalf("live session = %v", first)
	}
	if second["status"] != "exited" || second["ended_at"] == nil {
		t.Fatalf("ended session = %v, want status exited and ended_at set", second)
	}
	if _, err := time.Parse(time.RFC3339Nano, first["started_at"].(string)); err != nil {
		t.Fatalf("started_at %v is not RFC 3339: %v", first["started_at"], err)
	}
}

func TestListForUnknownWorkerIsEmpty(t *testing.T) {
	svc := newService(memory.New())
	hub := terminals.NewHub()
	e := terminals.NewEndpoints(svc, hub, terminals.NewBridge(svc, hub, gateway.NewRegistry(), quiet), nil, quiet)
	code, _, body := getJSON(t, serveRoutes(t, e)+"/api/v1/workers/worker_nobody/sessions")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if list, ok := body["sessions"].([]any); !ok || len(list) != 0 {
		t.Fatalf("body = %v, want an empty list, not null", body)
	}
}
