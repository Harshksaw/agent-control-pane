package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/api"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store/memory"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/terminals"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/clock"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

type probe struct{ err error }

func (p probe) Ping(context.Context) error   { return p.err }
func (p probe) Health(context.Context) error { return p.err }

func newServer(t *testing.T, db, ce error) (*httptest.Server, *workers.Service) {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc, err := workers.NewService(memory.New(), clock.Real{}, workers.Config{HeartbeatInterval: time.Second, SessionTimeout: 3 * time.Second}, log)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	api.Routes(mux, api.Deps{Database: probe{db}, Workers: svc, ContextEngine: probe{ce}, Log: log})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, svc
}

func get(t *testing.T, url string, into any) int {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if into != nil {
		if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
			t.Fatalf("decode %s: %v", url, err)
		}
	}
	return resp.StatusCode
}

func TestHealthAndReady(t *testing.T) {
	srv, _ := newServer(t, nil, nil)
	if code := get(t, srv.URL+"/health", nil); code != 200 {
		t.Errorf("/health = %d", code)
	}
	var ready map[string]any
	if code := get(t, srv.URL+"/ready", &ready); code != 200 || ready["status"] != "ready" {
		t.Errorf("/ready = %d %v", code, ready)
	}

	down, _ := newServer(t, errors.New("down"), nil)
	if code := get(t, down.URL+"/health", nil); code != 200 {
		t.Errorf("/health must not depend on the database, got %d", code)
	}
	if code := get(t, down.URL+"/ready", &ready); code != 503 || ready["status"] != "not_ready" {
		t.Errorf("/ready with db down = %d %v", code, ready)
	}
}

func TestSystemStatusAndWorkers(t *testing.T) {
	srv, svc := newServer(t, nil, errors.New("context engine down"))
	id := ids.New(ids.Worker)
	if _, err := svc.Open(context.Background(), worker.Hello{
		WorkerID: id, WorkerVersion: "0.1.0", SupportedProtocolVersions: []string{worker.ProtocolV1},
		OS: "linux", Architecture: "amd64",
	}); err != nil {
		t.Fatal(err)
	}

	var st struct {
		ContextEngine struct{ Status string } `json:"context_engine"`
		Workers       struct{ Total, Online int }
	}
	get(t, srv.URL+"/api/v1/system/status", &st)
	if st.ContextEngine.Status != "unavailable" || st.Workers.Total != 1 || st.Workers.Online != 1 {
		t.Errorf("system status = %+v", st)
	}

	var list struct {
		Workers []struct{ ID, Status string }
	}
	get(t, srv.URL+"/api/v1/workers", &list)
	if len(list.Workers) != 1 || list.Workers[0].ID != id || list.Workers[0].Status != "online" {
		t.Errorf("workers = %+v", list)
	}
	if code := get(t, srv.URL+"/api/v1/workers/"+id, nil); code != 200 {
		t.Errorf("get worker = %d", code)
	}
	if code := get(t, srv.URL+"/api/v1/workers/"+ids.New(ids.Worker), nil); code != 404 {
		t.Errorf("unknown worker = %d", code)
	}
}

func TestReservedRoutes(t *testing.T) {
	srv, _ := newServer(t, nil, nil)
	for _, p := range []string{"/api/v1/projects", "/api/v1/objectives/obj_x", "/api/v1/executions", "/api/v1/approvals"} {
		if code := get(t, srv.URL+p, nil); code != http.StatusNotImplemented {
			t.Errorf("%s = %d, want 501", p, code)
		}
	}
	if code := get(t, srv.URL+"/api/v1/nope", nil); code != http.StatusNotFound {
		t.Errorf("unknown route = %d", code)
	}
}

func TestTerminalRoutesAreRegistered(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := memory.New()
	svc, err := workers.NewService(st, clock.Real{}, workers.Config{HeartbeatInterval: time.Second, SessionTimeout: 3 * time.Second}, log)
	if err != nil {
		t.Fatal(err)
	}
	terms := terminals.New(st, clock.Real{}, log)
	hub := terminals.NewHub()
	e := terminals.NewEndpoints(terms, hub, terminals.NewBridge(terms, hub, gateway.NewRegistry(), log), nil, log)
	mux := http.NewServeMux()
	api.Routes(mux, api.Deps{Database: probe{}, Workers: svc, ContextEngine: probe{}, Terminals: e, Log: log})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	var list struct {
		Sessions []any `json:"sessions"`
	}
	if code := get(t, srv.URL+"/api/v1/workers/"+ids.New(ids.Worker)+"/sessions", &list); code != 200 || list.Sessions == nil {
		t.Fatalf("sessions route = %d %+v, want 200 and an empty list", code, list)
	}
	var p map[string]any
	if code := get(t, srv.URL+"/api/v1/sessions/tsess_00000000000000000000000000/stream", &p); code != 404 || p["title"] != "Not Found" {
		t.Fatalf("stream of an unknown session = %d %v, want a 404 problem", code, p)
	}
}
