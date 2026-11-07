package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/accounts"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/api"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/contextslot"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/files"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/runs"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store/memory"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/terminals"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/updates"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/usage"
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
	db, ce      error // database and context engine health
	terminals   bool  // register the terminal routes
	files       bool  // register the file browser routes
	contextSlot bool  // register the context slot routes
	contextCfg  contextslot.Config
	// contextRecordErr makes the context slot's ledger events fail.
	contextRecordErr error
	// contextRecordSaw is given the context each ledger event is written with.
	contextRecordSaw func(context.Context)
	// logTo receives the API's logs, down to debug; none without it.
	logTo        io.Writer
	updates      bool     // register the update control routes
	usage        bool     // serve AI usage on the worker read model
	runs         bool     // register the runs routes, over fake worker connections (runs_test.go)
	origins      []string // RO_WEB_ORIGINS
	secureCookie bool
	recheck      time.Duration // how often an open stream re-checks its session
	openSignup   bool          // RO_SIGNUP=open
	// listener serves the API on an address the test chose, for a proxy in
	// front that was configured with it; a loopback port of its own without.
	listener net.Listener
}

type env struct {
	srv     *httptest.Server
	st      *memory.Store
	workers *workers.Service
	terms   *terminals.Service
	files   *files.Service
	context *contextslot.Service
	updates *updates.Service
	usage   *usage.Store
	runs    *runs.Service
	runConn *runConns
	reg     *gateway.Registry
	conns   *disconnects
	accts   *accounts.Service
	ownerID string // the first account, once signIn has run
}

func newEnv(t *testing.T, o envOptions) *env {
	t.Helper()
	logTo := o.logTo
	if logTo == nil {
		logTo = io.Discard
	}
	log := slog.New(slog.NewTextHandler(logTo, &slog.HandlerOptions{Level: slog.LevelDebug}))
	st := memory.New()
	svc, err := workers.NewService(st, clock.Real{}, workers.Config{HeartbeatInterval: time.Second, SessionTimeout: 3 * time.Second}, log)
	if err != nil {
		t.Fatal(err)
	}
	accts, err := accounts.New(context.Background(), st, clock.Real{}, accounts.Config{OpenSignup: o.openSignup}, log)
	if err != nil {
		t.Fatal(err)
	}
	reg := gateway.NewRegistry()
	conns := &disconnects{Registry: reg}
	d := api.Deps{
		Database: probe{o.db}, Workers: svc, ContextEngine: probe{o.ce}, Accounts: accts, Connections: conns,
		WebOrigins: o.origins, SecureCookie: o.secureCookie, SessionRecheck: o.recheck, Log: log,
	}
	var terms *terminals.Service
	if o.terminals {
		terms = terminals.New(st, clock.Real{}, log)
		hub := terminals.NewHub()
		d.Terminals = terminals.NewEndpoints(terms, hub, terminals.NewBridge(terms, hub, reg, log), nil, log)
	}
	var fileBrowser *files.Service
	if o.files {
		fileBrowser = files.New(func(ctx context.Context, workerID, accountID string) error {
			_, err := svc.Get(ctx, workerID, accountID)
			return err
		}, reg, 0, log)
		d.Files = files.NewEndpoints(fileBrowser, log)
	}
	var contextSlots *contextslot.Service
	if o.contextSlot {
		record := svc.RecordWorkerEvent
		if o.contextRecordErr != nil {
			record = func(context.Context, string, events.Type, map[string]any) error { return o.contextRecordErr }
		}
		if saw := o.contextRecordSaw; saw != nil {
			inner := record
			record = func(ctx context.Context, id string, typ events.Type, payload map[string]any) error {
				saw(ctx)
				return inner(ctx, id, typ, payload)
			}
		}
		contextSlots = contextslot.New(func(ctx context.Context, workerID, accountID string) error {
			_, err := svc.Get(ctx, workerID, accountID)
			return err
		}, record, reg, o.contextCfg, log)
		d.ContextSlot = contextslot.NewEndpoints(contextSlots, log)
	}
	var updateControl *updates.Service
	if o.updates {
		updateControl = updates.New(func(ctx context.Context, workerID, accountID string) error {
			_, err := svc.Get(ctx, workerID, accountID)
			return err
		}, svc.RecordWorkerControl, reg, 200*time.Millisecond, log)
		d.Updates = updates.NewEndpoints(updateControl, log)
	}
	var usageStore *usage.Store
	if o.usage {
		usageStore = usage.New(log)
		d.Usage = usageStore
	}
	var runsSvc *runs.Service
	var rc *runConns
	if o.runs {
		rc = newRunConns()
		runsSvc = runs.New(st, rc, &tickClock{}, runs.Config{}, log)
		d.Runs = runs.NewEndpoints(runsSvc, log)
	}
	mux := http.NewServeMux()
	api.Routes(mux, d)
	srv := httptest.NewUnstartedServer(mux)
	if o.listener != nil {
		_ = srv.Listener.Close()
		srv.Listener = o.listener
	}
	srv.Start()
	t.Cleanup(srv.Close)
	return &env{srv: srv, st: st, workers: svc, terms: terms, files: fileBrowser, context: contextSlots, updates: updateControl, usage: usageStore,
		runs: runsSvc, runConn: rc, reg: reg, conns: conns, accts: accts}
}

// tickClock is the real clock, made strictly increasing by at least a
// millisecond a reading, so runs created one after another sort by their
// creation time as they would on a real install.
type tickClock struct {
	mu   sync.Mutex
	last time.Time
}

func (c *tickClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := time.Now().UTC()
	if n.Before(c.last.Add(time.Millisecond)) {
		n = c.last.Add(time.Millisecond)
	}
	c.last = n
	return n
}

// disconnects records the workers the API disconnects, then disconnects them.
type disconnects struct {
	*gateway.Registry
	mu  sync.Mutex
	ids []string
}

func (d *disconnects) Disconnect(workerID string) {
	d.mu.Lock()
	d.ids = append(d.ids, workerID)
	d.mu.Unlock()
	d.Registry.Disconnect(workerID)
}

func (d *disconnects) list() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.ids)
}

// signIn creates the first account, or signs in to it, and returns a
// session token.
func (e *env) signIn(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	var a accounts.Account
	var s accounts.Session
	var err error
	if tok := e.accts.SetupToken(); tok != "" {
		a, s, err = e.accts.Setup(ctx, tok, testEmail, testPassword)
	} else {
		a, s, err = e.accts.Login(ctx, testEmail, testPassword, "192.0.2.1")
	}
	if err != nil {
		t.Fatal(err)
	}
	e.ownerID = a.ID
	return s.Token
}

// addAccount creates another account, signs in to it, and returns its
// session token and id.
func (e *env) addAccount(t *testing.T, email string) (token, id string) {
	t.Helper()
	ctx := context.Background()
	if _, err := e.accts.CreateAccount(ctx, email, testPassword); err != nil {
		t.Fatal(err)
	}
	a, s, err := e.accts.Login(ctx, email, testPassword, "192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	return s.Token, a.ID
}

// openWorker connects a new worker and, unless accountID is empty, makes
// that account its owner, as a join would.
func (e *env) openWorker(t *testing.T, accountID string) string {
	t.Helper()
	ctx := context.Background()
	id := ids.New(ids.Worker)
	if _, err := e.workers.Open(ctx, worker.Hello{
		WorkerID: id, WorkerVersion: "0.1.0", SupportedProtocolVersions: []string{worker.ProtocolV1},
		OS: "linux", Architecture: "amd64",
	}); err != nil {
		t.Fatal(err)
	}
	if accountID != "" {
		if err := e.st.InTx(ctx, func(tx store.Tx) error { return tx.ClaimWorker(ctx, id, accountID) }); err != nil {
			t.Fatal(err)
		}
	}
	return id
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
	id := e.openWorker(t, e.ownerID)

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
	id := e.openWorker(t, e.ownerID)
	if code := e.get(t, tok, "/api/v1/workers/"+id+"/sessions", &list); code != 200 || list.Sessions == nil {
		t.Fatalf("sessions route = %d %+v, want 200 and an empty list", code, list)
	}
	var p map[string]any
	if code := e.get(t, tok, "/api/v1/workers/"+ids.New(ids.Worker)+"/sessions", &p); code != 404 || p["title"] != "Not Found" {
		t.Fatalf("sessions of an unknown worker = %d %v, want a 404 problem", code, p)
	}
	if code := e.get(t, tok, "/api/v1/sessions/tsess_00000000000000000000000000/stream", &p); code != 404 || p["title"] != "Not Found" {
		t.Fatalf("stream of an unknown session = %d %v, want a 404 problem", code, p)
	}

	// D-035: the worker read model carries the terminal state, empty while
	// the worker is offline, and starting an agent then is a 409 with a code.
	var w map[string]any
	if code := e.get(t, tok, "/api/v1/workers/"+id, &w); code != 200 {
		t.Fatalf("GET worker = %d", code)
	}
	if reqs, ok := w["terminal_requests"].([]any); !ok || len(reqs) != 0 || w["projects"] != nil || w["max_terminal_sessions"] != nil {
		t.Fatalf("worker terminal fields = %v %v %v", w["terminal_requests"], w["projects"], w["max_terminal_sessions"])
	}
	for _, k := range []string{"projects", "max_terminal_sessions"} {
		if _, ok := w[k]; !ok {
			t.Fatalf("worker has no %q; it is null, not absent", k)
		}
	}
	resp := send(t, http.DefaultClient, "POST", e.srv.URL+"/api/v1/workers/"+id+"/terminals", e.srv.URL,
		map[string]string{"agent_type": "codex", "directory": "~/web"}, &p, "Cookie", "ro_session="+tok)
	if resp.StatusCode != 409 || p["code"] != "worker_offline" {
		t.Fatalf("start on an offline worker = %d %v, want 409 worker_offline", resp.StatusCode, p)
	}
	resp = send(t, http.DefaultClient, "POST", e.srv.URL+"/api/v1/sessions/tsess_00000000000000000000000000/end", e.srv.URL,
		nil, &p, "Cookie", "ro_session="+tok)
	if resp.StatusCode != 404 || p["code"] != "not_found" {
		t.Fatalf("end of an unknown session = %d %v, want 404 not_found", resp.StatusCode, p)
	}
	for _, answer := range []string{"allow", "deny"} {
		resp = send(t, http.DefaultClient, "POST", e.srv.URL+"/api/v1/terminal-requests/treq_00000000000000000000000000/"+answer, e.srv.URL,
			nil, &p, "Cookie", "ro_session="+tok)
		if resp.StatusCode != 404 || p["code"] != "not_found" {
			t.Fatalf("%s of an unknown request = %d %v, want 404 not_found", answer, resp.StatusCode, p)
		}
	}
}

// TestAnotherAccountsWorkersAreHidden checks ownership on every read: a
// worker another account owns, or that nobody has claimed, looks exactly like
// one that does not exist.
func TestAnotherAccountsWorkersAreHidden(t *testing.T) {
	e := newEnv(t, envOptions{terminals: true})
	a := e.signIn(t)
	b, bID := e.addAccount(t, "second@example.com")
	aWorker := e.openWorker(t, e.ownerID)
	unclaimed := e.openWorker(t, "")
	bWorker := e.openWorker(t, bID)
	sess, err := e.terms.Ensure(context.Background(), aWorker, "ro-main", "claude-code", "/srv/a")
	if err != nil {
		t.Fatal(err)
	}

	type list struct {
		Workers []struct{ ID string }
	}
	type status struct {
		Workers struct{ Total, Online int }
	}
	for _, c := range []struct {
		name, token, mine string
	}{{"A", a, aWorker}, {"B", b, bWorker}} {
		var l list
		if code := e.get(t, c.token, "/api/v1/workers", &l); code != 200 || len(l.Workers) != 1 || l.Workers[0].ID != c.mine {
			t.Errorf("%s lists %d %+v, want only %s", c.name, code, l, c.mine)
		}
		var st status
		e.get(t, c.token, "/api/v1/system/status", &st)
		if st.Workers.Total != 1 || st.Workers.Online != 1 {
			t.Errorf("%s system status workers = %+v, want 1 of 1", c.name, st.Workers)
		}
	}

	for _, path := range []string{
		"/api/v1/workers/" + aWorker,
		"/api/v1/workers/" + aWorker + "/sessions",
		"/api/v1/workers/" + unclaimed,
		"/api/v1/workers/" + unclaimed + "/sessions",
		"/api/v1/sessions/" + sess.ID + "/stream",
	} {
		var p map[string]any
		if code := e.get(t, b, path, &p); code != 404 || p["title"] != "Not Found" {
			t.Errorf("B: %s = %d %v, want a 404 problem", path, code, p)
		}
	}

	if code := e.get(t, a, "/api/v1/workers/"+aWorker+"/sessions", nil); code != 200 {
		t.Errorf("A: own sessions = %d", code)
	}
	// A plain GET passes the ownership check and then fails the upgrade.
	if code := e.get(t, a, "/api/v1/sessions/"+sess.ID+"/stream", nil); code != http.StatusUpgradeRequired {
		t.Errorf("A: own stream without an upgrade = %d, want 426", code)
	}
}
