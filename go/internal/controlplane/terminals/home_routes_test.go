package terminals_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/terminals"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
)

// The owner starts the Home tab with role home; the directory is ignored,
// and a second one is home_exists.
func TestStartHomeRoute(t *testing.T) {
	f := newConnFixture(t, func() (*gateway.Outbound, <-chan *workerv1.ControlPlaneMessage) {
		return gateway.NewTestHomeOutbound(64, 4)
	})
	url, e := serveCommands(t, f, pOwner)
	start := url + "/api/v1/workers/" + f.workerID + "/terminals"

	if wt := e.WorkerTerminals(f.workerID); wt.HomeAgent == nil || !*wt.HomeAgent {
		t.Fatalf("home_agent = %v, want true", wt.HomeAgent)
	}
	if code, _, body := postJSON(t, start, `{"agent_type":"codex","role":"main"}`); code != 400 || body["code"] != "bad_request" {
		t.Fatalf("role main = %d %v, want 400 bad_request", code, body)
	}
	code, _, body := postJSON(t, start, `{"agent_type":"codex","directory":"/elsewhere","role":"home"}`)
	req, _ := body["request"].(map[string]any)
	if code != http.StatusAccepted || req["tmux_name"] != terminals.HomeTmuxName || req["directory"] != "" {
		t.Fatalf("start Home = %d %v", code, body)
	}
	if s := f.sent(t).GetSessionStart(); s.GetRole() != workerv1.SessionRole_SESSION_ROLE_HOME || s.GetDirectory() != "" {
		t.Fatalf("SessionStart = %v", s)
	}
	homeID := f.announce(t, &workerv1.SessionAnnounce{TmuxName: terminals.HomeTmuxName, AgentType: "codex", WorkspaceDir: "/home/u",
		Role: workerv1.SessionRole_SESSION_ROLE_HOME, StartRequestId: req["id"].(string)})

	if code, _, body := postJSON(t, start, `{"agent_type":"codex","role":"home"}`); code != 409 || body["code"] != "home_exists" {
		t.Fatalf("second Home = %d %v, want 409 home_exists", code, body)
	}
	if code, _, body := postJSON(t, url+"/api/v1/sessions/"+homeID+"/restart", `{"agent_type":"codex","directory":"~/web"}`); code != 422 || body["code"] != "home_folder" {
		t.Fatalf("move Home = %d %v, want 422 home_folder", code, body)
	}

	// The sessions list names its slot.
	resp, err := http.Get(url + "/api/v1/workers/" + f.workerID + "/sessions")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var list struct {
		Sessions []struct{ ID, Slot string }
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	slots := map[string]string{}
	for _, s := range list.Sessions {
		slots[s.ID] = s.Slot
	}
	if slots[homeID] != "home" || slots[f.mainID] != "main" {
		t.Fatalf("slots = %v", slots)
	}
}

// A worker whose connection did not negotiate home_agent cannot start one.
func TestStartHomeRouteNeedsHomeAgent(t *testing.T) {
	f := newParallelFixture(t, 4, true)
	url, e := serveCommands(t, f, pOwner)
	if wt := e.WorkerTerminals(f.workerID); wt.HomeAgent == nil || *wt.HomeAgent {
		t.Fatalf("home_agent = %v, want false", wt.HomeAgent)
	}
	code, _, body := postJSON(t, url+"/api/v1/workers/"+f.workerID+"/terminals", `{"agent_type":"codex","role":"home"}`)
	if code != 409 || body["code"] != "not_supported" {
		t.Fatalf("start Home = %d %v, want 409 not_supported", code, body)
	}
}

// The Home agent's end request shows in terminal_requests until the owner
// answers it. Allow sends the end; only the owner may answer, and only once.
func TestAllowRoute(t *testing.T) {
	f := newHomeFixture(t, 8)
	url, e := serveCommands(t, f.parallelFixture, pOwner)
	cmd := end(f.mainID, "  it has finished  ")
	f.ask(t, cmd)
	allow := url + "/api/v1/terminal-requests/" + cmd.GetRequestId() + "/allow"

	wt := e.WorkerTerminals(f.workerID)
	if len(wt.Requests) != 1 {
		t.Fatalf("requests = %+v", wt.Requests)
	}
	if r := wt.Requests[0]; r.ID != cmd.GetRequestId() || r.Kind != "end" || r.State != "awaiting_owner" ||
		r.RequestedBy != "home" || r.EndReason != "it has finished" || r.SessionID != f.mainID || r.Reason != "" {
		t.Fatalf("awaiting = %+v", r)
	}

	other, _ := serveCommands(t, f.parallelFixture, "acct_other")
	if code, _, body := postJSON(t, other+"/api/v1/terminal-requests/"+cmd.GetRequestId()+"/allow", ``); code != 404 || body["code"] != "not_found" {
		t.Fatalf("another account allows = %d %v, want 404 not_found", code, body)
	}
	if code, _, body := postJSON(t, url+"/api/v1/terminal-requests/treq_00000000000000000000000000/allow", ``); code != 404 || body["code"] != "not_found" {
		t.Fatalf("unknown request = %d %v, want 404 not_found", code, body)
	}

	code, _, body := postJSON(t, allow, ``)
	req, _ := body["request"].(map[string]any)
	if code != http.StatusAccepted || req["state"] != "pending" || req["requested_by"] != "home" {
		t.Fatalf("allow = %d %v", code, body)
	}
	if s := f.sent(t).GetSessionEnd(); s.GetSessionId() != f.mainID || s.GetRequestId() != cmd.GetRequestId() {
		t.Fatalf("SessionEnd = %v", s)
	}
	if code, _, body := postJSON(t, allow, ``); code != 409 || body["code"] != "not_awaiting" {
		t.Fatalf("allow again = %d %v, want 409 not_awaiting", code, body)
	}
	f.exit(f.mainID)
	if code, _, body := postJSON(t, url+"/api/v1/terminal-requests/"+cmd.GetRequestId()+"/deny", ``); code != 409 || body["code"] != "not_awaiting" {
		t.Fatalf("deny once done = %d %v, want 409 not_awaiting", code, body)
	}
}

// Deny keeps the agent and answers 200 at once.
func TestDenyRoute(t *testing.T) {
	f := newHomeFixture(t, 8)
	url, e := serveCommands(t, f.parallelFixture, pOwner)
	cmd := end(f.mainID, "idle")
	f.ask(t, cmd)
	deny := url + "/api/v1/terminal-requests/" + cmd.GetRequestId() + "/deny"

	code, ctype, body := postJSON(t, deny, ``)
	req, _ := body["request"].(map[string]any)
	if code != http.StatusOK || ctype != "application/json" || req["state"] != "denied" || req["end_reason"] != "idle" {
		t.Fatalf("deny = %d %s %v", code, ctype, body)
	}
	if wt := e.WorkerTerminals(f.workerID); len(wt.Requests) != 0 {
		t.Fatalf("requests once denied = %+v", wt.Requests)
	}
	if code, _, body := postJSON(t, deny, ``); code != 409 || body["code"] != "not_awaiting" {
		t.Fatalf("deny again = %d %v, want 409 not_awaiting", code, body)
	}
	select {
	case m := <-f.toWorker:
		t.Fatalf("sent to the worker: %v", m)
	default:
	}
}

// An end the owner did not answer in 5 minutes leaves terminal_requests,
// and answering it then is not_awaiting.
func TestAnswerRouteAfterExpiry(t *testing.T) {
	f := newHomeFixture(t, 8)
	url, e := serveCommands(t, f.parallelFixture, pOwner)
	cmd := end(f.mainID, "idle")
	f.ask(t, cmd)
	f.clk.Advance(5*time.Minute + time.Second)
	if wt := e.WorkerTerminals(f.workerID); len(wt.Requests) != 0 {
		t.Fatalf("requests after 5 minutes = %+v", wt.Requests)
	}
	if code, _, body := postJSON(t, url+"/api/v1/terminal-requests/"+cmd.GetRequestId()+"/allow", ``); code != 409 || body["code"] != "not_awaiting" {
		t.Fatalf("allow after 5 minutes = %d %v, want 409 not_awaiting", code, body)
	}
}
