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

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/accounts"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/api"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store/memory"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/terminals"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/clock"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

const (
	testEmail    = "owner@example.com"
	testPassword = "correct horse battery"
)

type probe struct{ err error }

func (p probe) Ping(context.Context) error   { return p.err }
func (p probe) Health(context.Context) error { return p.err }

type envOptions struct {
	db, ce       error    // database and context engine health
	terminals    bool     // register the terminal routes
	origins      []string // RO_WEB_ORIGINS
	secureCookie bool
	recheck      time.Duration // how often an open stream re-checks its session
}

type env struct {
	srv     *httptest.Server
	workers *workers.Service
	accts   *accounts.Service
	store   *memory.Store
	terms   *terminals.Service
}

func newEnv(t *testing.T, o envOptions) *env {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := memory.New()
	svc, err := workers.NewService(st, clock.Real{}, workers.Config{HeartbeatInterval: time.Second, SessionTimeout: 3 * time.Second}, log)
	if err != nil {
		t.Fatal(err)
	}
	accts, err := accounts.New(context.Background(), st, clock.Real{}, accounts.Config{}, log)
	if err != nil {
		t.Fatal(err)
	}
	d := api.Deps{
		Database: probe{o.db}, Workers: svc, ContextEngine: probe{o.ce}, Accounts: accts,
		WebOrigins: o.origins, SecureCookie: o.secureCookie, SessionRecheck: o.recheck, Log: log,
	}
	var terms *terminals.Service
	if o.terminals {
		terms = terminals.New(st, clock.Real{}, log)
		hub := terminals.NewHub()
		d.Terminals = terminals.NewEndpoints(terms, hub, terminals.NewBridge(terms, hub, gateway.NewRegistry(), log), nil, log)
	}
	mux := http.NewServeMux()
	api.Routes(mux, d)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &env{srv: srv, workers: svc, accts: accts, store: st, terms: terms}
}

// signIn creates the first account, or signs in to it, and returns a
// session token.
func (e *env) signIn(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	var s accounts.Session
	var err error
	if tok := e.accts.SetupToken(); tok != "" {
		_, s, err = e.accts.Setup(ctx, tok, testEmail, testPassword)
	} else {
		_, s, err = e.accts.Login(ctx, testEmail, testPassword, "192.0.2.1")
	}
	if err != nil {
		t.Fatal(err)
	}
	return s.Token
}

// get makes a signed-in GET with the session cookie.
func (e *env) get(t *testing.T, token, path string, into any) int {
	t.Helper()
	req, err := http.NewRequest("GET", e.srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: "ro_session", Value: token})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if into != nil {
		if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
	}
	return resp.StatusCode
}

func TestHealthAndReady(t *testing.T) {
	e := newEnv(t, envOptions{})
	if code := e.get(t, "", "/health", nil); code != 200 {
		t.Errorf("/health = %d", code)
	}
	var ready map[string]any
	if code := e.get(t, "", "/ready", &ready); code != 200 || ready["status"] != "ready" {
		t.Errorf("/ready = %d %v", code, ready)
	}

	down := newEnv(t, envOptions{db: errors.New("down")})
	if code := down.get(t, "", "/health", nil); code != 200 {
		t.Errorf("/health must not depend on the database, got %d", code)
	}
	if code := down.get(t, "", "/ready", &ready); code != 503 || ready["status"] != "not_ready" {
		t.Errorf("/ready with db down = %d %v", code, ready)
	}
}

func TestSystemStatusAndWorkers(t *testing.T) {
	e := newEnv(t, envOptions{ce: errors.New("context engine down")})
	tok := e.signIn(t)
	id := ids.New(ids.Worker)
	if _, err := e.workers.Open(context.Background(), worker.Hello{
		WorkerID: id, WorkerVersion: "0.1.0", SupportedProtocolVersions: []string{worker.ProtocolV1},
		OS: "linux", Architecture: "amd64",
	}); err != nil {
		t.Fatal(err)
	}

	var st struct {
		ContextEngine struct{ Status string } `json:"context_engine"`
		Workers       struct{ Total, Online int }
	}
	e.get(t, tok, "/api/v1/system/status", &st)
	if st.ContextEngine.Status != "unavailable" || st.Workers.Total != 1 || st.Workers.Online != 1 {
		t.Errorf("system status = %+v", st)
	}

	var list struct {
		Workers []struct{ ID, Status string }
	}
	e.get(t, tok, "/api/v1/workers", &list)
	if len(list.Workers) != 1 || list.Workers[0].ID != id || list.Workers[0].Status != "online" {
		t.Errorf("workers = %+v", list)
	}
	if code := e.get(t, tok, "/api/v1/workers/"+id, nil); code != 200 {
		t.Errorf("get worker = %d", code)
	}
	if code := e.get(t, tok, "/api/v1/workers/"+ids.New(ids.Worker), nil); code != 404 {
		t.Errorf("unknown worker = %d", code)
	}
}

func TestReservedRoutes(t *testing.T) {
	e := newEnv(t, envOptions{})
	tok := e.signIn(t)
	for _, p := range []string{"/api/v1/projects", "/api/v1/objectives/obj_x", "/api/v1/executions", "/api/v1/approvals"} {
		if code := e.get(t, tok, p, nil); code != http.StatusNotImplemented {
			t.Errorf("%s = %d, want 501", p, code)
		}
	}
	if code := e.get(t, tok, "/api/v1/nope", nil); code != http.StatusNotFound {
		t.Errorf("unknown route = %d", code)
	}
}

func TestTerminalRoutesAreRegistered(t *testing.T) {
	e := newEnv(t, envOptions{terminals: true})
	tok := e.signIn(t)

	var list struct {
		Sessions []any `json:"sessions"`
	}
	if code := e.get(t, tok, "/api/v1/workers/"+ids.New(ids.Worker)+"/sessions", &list); code != 200 || list.Sessions == nil {
		t.Fatalf("sessions route = %d %+v, want 200 and an empty list", code, list)
	}
	var p map[string]any
	if code := e.get(t, tok, "/api/v1/sessions/tsess_00000000000000000000000000/stream", &p); code != 404 || p["title"] != "Not Found" {
		t.Fatalf("stream of an unknown session = %d %v, want a 404 problem", code, p)
	}
}
