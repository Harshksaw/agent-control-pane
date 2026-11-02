package terminals_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/terminals"
)

func serveCommands(t *testing.T, f *parallelFixture, accountID string) (string, *terminals.Endpoints) {
	t.Helper()
	e := terminals.NewEndpoints(f.svc, terminals.NewHub(), f.bridge, nil, quiet)
	mux := http.NewServeMux()
	mux.Handle("POST /api/v1/workers/{id}/terminals", signedIn(accountID, e.StartAgent))
	mux.Handle("POST /api/v1/sessions/{id}/restart", signedIn(accountID, e.RestartSession))
	mux.Handle("POST /api/v1/sessions/{id}/end", signedIn(accountID, e.EndSession))
	mux.Handle("POST /api/v1/terminal-requests/{id}/allow", signedIn(accountID, e.AllowRequest))
	mux.Handle("POST /api/v1/terminal-requests/{id}/deny", signedIn(accountID, e.DenyRequest))
	mux.Handle("GET /api/v1/workers/{id}/sessions", signedIn(accountID, e.ListForWorker))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL, e
}

func postJSON(t *testing.T, url, body string) (int, string, map[string]any) {
	t.Helper()
	resp, err := http.Post(url, "application/json", bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode %s: %v", url, err)
	}
	return resp.StatusCode, resp.Header.Get("Content-Type"), out
}

func TestCommandRoutes(t *testing.T) {
	f := newParallelFixture(t, 4, true)
	url, e := serveCommands(t, f, pOwner)

	code, ctype, body := postJSON(t, url+"/api/v1/workers/"+f.workerID+"/terminals", `{"agent_type":"codex","directory":"~/web"}`)
	req, _ := body["request"].(map[string]any)
	if code != http.StatusAccepted || ctype != "application/json" || req["kind"] != "start" || req["state"] != "pending" ||
		req["requested_by"] != "owner" || req["end_reason"] != "" {
		t.Fatalf("start = %d %s %v", code, ctype, body)
	}
	wantKeys := []string{"id", "kind", "agent_type", "directory", "session_id", "tmux_name", "state", "reason", "detail", "at",
		"requested_by", "end_reason"}
	if len(req) != len(wantKeys) {
		t.Fatalf("request %v has keys other than %v; update the OpenAPI schema first", req, wantKeys)
	}
	f.sent(t)

	// The worker read model shows it pending, and the limit while online.
	wt := e.WorkerTerminals(f.workerID)
	if len(wt.Requests) != 1 || wt.MaxTerminalSessions == nil || *wt.MaxTerminalSessions != 4 || wt.Projects != nil ||
		wt.HomeAgent == nil || *wt.HomeAgent {
		t.Fatalf("worker terminals = %+v", wt)
	}

	for _, tc := range []struct {
		name, path, body string
		status           int
		code             string
	}{
		{"busy", "/api/v1/workers/" + f.workerID + "/terminals", `{"agent_type":"codex","directory":"/home/u/api"}`, 409, "busy"},
		{"inside its own folder", "/api/v1/sessions/" + f.mainID + "/restart", `{"agent_type":"codex","directory":"/home/u/main/x"}`, 202, ""},
		{"not installed", "/api/v1/sessions/" + f.mainID + "/restart", `{"agent_type":"opencode"}`, 422, "agent_not_installed"},
		{"bad body", "/api/v1/sessions/" + f.mainID + "/restart", `[`, 400, "bad_request"},
		{"unknown session", "/api/v1/sessions/tsess_00000000000000000000000000/end", ``, 404, "not_found"},
	} {
		code, ctype, body := postJSON(t, url+tc.path, tc.body)
		if code != tc.status || (tc.code != "" && (body["code"] != tc.code || ctype != "application/problem+json")) {
			t.Errorf("%s: %d %s %v; want %d %s", tc.name, code, ctype, body, tc.status, tc.code)
		}
	}
	f.sent(t) // the main tab's restart in a folder inside its own

	// Another account sees nothing.
	other, _ := serveCommands(t, f, "acct_other")
	if code, _, _ := postJSON(t, other+"/api/v1/sessions/"+f.mainID+"/end", ``); code != http.StatusNotFound {
		t.Fatalf("another account's end = %d, want 404", code)
	}

	// A refusal shows in the read model with the worker's words.
	f.bridge.FromWorker(t.Context(), f.workerID, &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionCommandRefused{
		SessionCommandRefused: &workerv1.SessionCommandRefused{RequestId: req["id"].(string),
			Reason: workerv1.SessionCommandRefused_REASON_BAD_DIRECTORY, Detail: "/home/u/web is not a directory"},
	}})
	wt = e.WorkerTerminals(f.workerID)
	var refused bool
	for _, r := range wt.Requests {
		refused = refused || (r.ID == req["id"] && r.State == "refused" && r.Reason == "bad_directory")
	}
	if !refused {
		t.Fatalf("refusal not shown: %+v", wt.Requests)
	}
}

// A worker that sends no limit shows null, not 0, which would read as full.
func TestNoLimitShowsNull(t *testing.T) {
	f := newParallelFixture(t, 0, true)
	_, e := serveCommands(t, f, pOwner)
	if wt := e.WorkerTerminals(f.workerID); wt.MaxTerminalSessions != nil {
		t.Fatalf("max_terminal_sessions = %d, want null", *wt.MaxTerminalSessions)
	}
}
