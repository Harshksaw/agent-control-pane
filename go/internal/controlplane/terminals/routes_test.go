package terminals_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/accounts"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store/memory"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/terminals"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/clock"
)

// owner is the account the endpoint tests are signed in as.
const owner = "acct_owner"

// signedIn serves h as if the API's session check had let accountID in. An
// empty accountID puts no account in the context at all.
func signedIn(accountID string, h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if accountID != "" {
			r = r.WithContext(accounts.WithAccount(r.Context(), accounts.Account{ID: accountID}))
		}
		h(w, r)
	})
}

// claim makes accountID, created if need be, the owner of the worker, as a
// join would.
func claim(t *testing.T, st store.Store, workerID, accountID string) {
	t.Helper()
	ctx := context.Background()
	err := st.InTx(ctx, func(tx store.Tx) error {
		err := tx.CreateAccount(ctx, store.Account{ID: accountID, Email: accountID + "@example.com", CreatedAt: fixedClock.Now()})
		if err != nil && !errors.Is(err, store.ErrConflict) {
			return err
		}
		return tx.ClaimWorker(ctx, workerID, accountID)
	})
	if err != nil {
		t.Fatalf("claim worker: %v", err)
	}
}

func serveRoutes(t *testing.T, e *terminals.Endpoints, accountID string) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle("GET /api/v1/workers/{id}/sessions", signedIn(accountID, e.ListForWorker))
	mux.Handle("GET /api/v1/sessions/{id}/stream", signedIn(accountID, e.ServeStream))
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
	claim(t, st, "worker_x", owner)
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
	base := serveRoutes(t, e, owner)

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
	wantKeys := []string{"id", "tmux_name", "slot", "agent_type", "workspace_dir", "status", "start_request_id", "title", "started_at", "ended_at"}
	for _, k := range wantKeys {
		if _, ok := first[k]; !ok {
			t.Fatalf("session %v has no %q", first, k)
		}
	}
	if len(first) != len(wantKeys) {
		t.Fatalf("session %v has keys beyond %v; update the OpenAPI schema first", first, wantKeys)
	}
	if first["tmux_name"] != "ro-main" || first["slot"] != "main" || first["agent_type"] != "claude-code" ||
		first["workspace_dir"] != "/srv/b" || first["status"] != "running" || first["ended_at"] != nil ||
		first["start_request_id"] != "" {
		t.Fatalf("live session = %v", first)
	}
	if second["status"] != "exited" || second["ended_at"] == nil {
		t.Fatalf("ended session = %v, want status exited and ended_at set", second)
	}
	if _, err := time.Parse(time.RFC3339Nano, first["started_at"].(string)); err != nil {
		t.Fatalf("started_at %v is not RFC 3339: %v", first["started_at"], err)
	}
}

// A session started by a request lists that request's id (D-051).
func TestListForWorkerNamesTheStartRequest(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	seedWorker(t, st, "worker_x")
	claim(t, st, "worker_x", owner)
	svc := newService(st)
	const req = "treq_01j00000000000000000000000"
	reply := svc.Announce(ctx, "worker_x", &workerv1.SessionAnnounce{
		TmuxName: "ro-abcd", AgentType: "codex", WorkspaceDir: "/srv/c", StartRequestId: req})
	if reply.GetSessionId() == "" {
		t.Fatalf("announce = %v", reply)
	}
	hub := terminals.NewHub()
	e := terminals.NewEndpoints(svc, hub, terminals.NewBridge(svc, hub, gateway.NewRegistry(), quiet), nil, quiet)
	_, _, body := getJSON(t, serveRoutes(t, e, owner)+"/api/v1/workers/worker_x/sessions")
	list, ok := body["sessions"].([]any)
	if !ok || len(list) != 1 {
		t.Fatalf("body = %v, want one session", body)
	}
	if got := list[0].(map[string]any); got["id"] != reply.GetSessionId() || got["start_request_id"] != req {
		t.Fatalf("session = %v, want start_request_id %s", got, req)
	}
}

func TestListForAnOwnedWorkerWithNoSessionsIsEmpty(t *testing.T) {
	st := memory.New()
	seedWorker(t, st, "worker_x")
	claim(t, st, "worker_x", owner)
	svc := newService(st)
	hub := terminals.NewHub()
	e := terminals.NewEndpoints(svc, hub, terminals.NewBridge(svc, hub, gateway.NewRegistry(), quiet), nil, quiet)
	code, _, body := getJSON(t, serveRoutes(t, e, owner)+"/api/v1/workers/worker_x/sessions")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if list, ok := body["sessions"].([]any); !ok || len(list) != 0 {
		t.Fatalf("body = %v, want an empty list, not null", body)
	}
}

// TestOnlyTheOwnerSeesAWorkersSessions: a worker that does not exist, that
// another account owns, or that nobody has claimed is a 404 on both routes,
// and so is any request that reaches the endpoints without an account.
func TestOnlyTheOwnerSeesAWorkersSessions(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	for _, id := range []string{"worker_mine", "worker_theirs", "worker_unclaimed"} {
		seedWorker(t, st, id)
	}
	claim(t, st, "worker_mine", owner)
	claim(t, st, "worker_theirs", "acct_other")
	svc := newService(st)
	theirs, err := svc.Ensure(ctx, "worker_theirs", "ro-main", "claude-code", "/srv/b")
	if err != nil {
		t.Fatal(err)
	}
	unclaimed, err := svc.Ensure(ctx, "worker_unclaimed", "ro-main", "claude-code", "/srv/c")
	if err != nil {
		t.Fatal(err)
	}
	mine, err := svc.Ensure(ctx, "worker_mine", "ro-main", "claude-code", "/srv/a")
	if err != nil {
		t.Fatal(err)
	}
	hub := terminals.NewHub()
	e := terminals.NewEndpoints(svc, hub, terminals.NewBridge(svc, hub, gateway.NewRegistry(), quiet), nil, quiet)

	base := serveRoutes(t, e, owner)
	for _, path := range []string{
		"/api/v1/workers/worker_nobody/sessions",
		"/api/v1/workers/worker_theirs/sessions",
		"/api/v1/workers/worker_unclaimed/sessions",
		"/api/v1/sessions/" + theirs.ID + "/stream",
		"/api/v1/sessions/" + unclaimed.ID + "/stream",
	} {
		if code, _, body := getJSON(t, base+path); code != http.StatusNotFound || body["title"] != "Not Found" {
			t.Errorf("%s = %d %v, want a 404 problem", path, code, body)
		}
	}

	anonymous := serveRoutes(t, e, "")
	for _, path := range []string{
		"/api/v1/workers/worker_mine/sessions",
		"/api/v1/sessions/" + mine.ID + "/stream",
	} {
		if code, _, body := getJSON(t, anonymous+path); code != http.StatusNotFound {
			t.Errorf("no account: %s = %d %v, want 404", path, code, body)
		}
	}
}
