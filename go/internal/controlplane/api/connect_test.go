package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

type connectStarted struct {
	UserCode  string `json:"user_code"`
	PollToken string `json:"poll_token"`
	Interval  int    `json:"interval"`
}

type connectPoll struct {
	Status string `json:"status"`
	Code   string `json:"code"`
}

// startConnect starts a request as ro-worker would: no session, no Origin.
func (e *env) startConnect(t *testing.T, workerID string) connectStarted {
	t.Helper()
	var s connectStarted
	body := map[string]string{"worker_id": workerID, "display_name": "laptop", "os": "darwin", "architecture": "arm64"}
	if resp := send(t, http.DefaultClient, "POST", e.srv.URL+"/api/v1/workers/connect", "", body, &s); resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /workers/connect = %d, want 201", resp.StatusCode)
	}
	return s
}

func (e *env) pollConnect(t *testing.T, token string, into any) int {
	t.Helper()
	return send(t, http.DefaultClient, "POST", e.srv.URL+"/api/v1/workers/connect/poll", "", map[string]string{"poll_token": token}, into).StatusCode
}

func TestConnectFromTheBrowser(t *testing.T) {
	e := newEnv(t, envOptions{})
	u := e.srv.URL
	id := ids.New(ids.Worker)
	s := e.startConnect(t, id)
	if len(s.UserCode) != 9 || !strings.HasPrefix(s.PollToken, "rocp_") || s.Interval != 3 {
		t.Fatalf("started = %+v", s)
	}
	var p connectPoll
	if code := e.pollConnect(t, s.PollToken, &p); code != 200 || p.Status != "pending" || p.Code != "" {
		t.Errorf("poll = %d %+v, want 200 pending", code, p)
	}
	if code := e.pollConnect(t, "rocp_not-a-real-token-at-all", nil); code != 404 {
		t.Errorf("poll with an unknown token = %d, want 404", code)
	}

	path := u + "/api/v1/connect-requests/" + s.UserCode
	if resp := send(t, http.DefaultClient, "GET", path, "", nil, nil); resp.StatusCode != 401 {
		t.Errorf("GET connect request without a session = %d, want 401", resp.StatusCode)
	}
	tok := e.signIn(t)
	ck := "ro_session=" + tok
	var info map[string]any
	if resp := send(t, http.DefaultClient, "GET", path, "", nil, &info, "Cookie", ck); resp.StatusCode != 200 ||
		info["display_name"] != "laptop" || info["os"] != "darwin" || info["user_code"] != s.UserCode || info["ip"] == "" {
		t.Errorf("GET connect request = %d %v", resp.StatusCode, info)
	}
	if resp := send(t, http.DefaultClient, "POST", path+"/approve", "https://evil.example", nil, nil, "Cookie", ck); resp.StatusCode != 403 {
		t.Errorf("approve from another origin = %d, want 403", resp.StatusCode)
	}
	if resp := send(t, http.DefaultClient, "POST", path+"/approve", u, nil, nil, "Cookie", ck); resp.StatusCode != 204 {
		t.Fatalf("approve = %d, want 204", resp.StatusCode)
	}
	if resp := send(t, http.DefaultClient, "POST", path+"/approve", u, nil, nil, "Cookie", ck); resp.StatusCode != 404 {
		t.Errorf("second approve = %d, want 404", resp.StatusCode)
	}
	if code := e.pollConnect(t, s.PollToken, &p); code != 200 || p.Status != "approved" || p.Code == "" {
		t.Fatalf("poll after approve = %d %+v", code, p)
	}
	var joined struct{ WorkerID, Secret string }
	if code := e.join(t, p.Code, id, &joined); code != 200 {
		t.Fatalf("join with the collected code = %d", code)
	}
	var list struct {
		Workers []struct{ ID string } `json:"workers"`
	}
	send(t, http.DefaultClient, "GET", u+"/api/v1/workers", "", nil, &list, "Cookie", ck)
	if len(list.Workers) != 1 || list.Workers[0].ID != id {
		t.Errorf("workers after connect = %+v, want %s", list.Workers, id)
	}
}

func TestConnectDeniedFromTheBrowser(t *testing.T) {
	e := newEnv(t, envOptions{})
	s := e.startConnect(t, ids.New(ids.Worker))
	tok := e.signIn(t)
	path := e.srv.URL + "/api/v1/connect-requests/" + s.UserCode
	if resp := send(t, http.DefaultClient, "POST", path+"/deny", e.srv.URL, nil, nil, "Cookie", "ro_session="+tok); resp.StatusCode != 204 {
		t.Fatalf("deny = %d, want 204", resp.StatusCode)
	}
	var p connectPoll
	if code := e.pollConnect(t, s.PollToken, &p); code != 200 || p.Status != "denied" || p.Code != "" {
		t.Errorf("poll after deny = %d %+v, want denied", code, p)
	}
}

func TestConnectStartRejectsABadMachine(t *testing.T) {
	e := newEnv(t, envOptions{})
	body := map[string]string{"worker_id": "nope", "os": "linux", "architecture": "amd64"}
	if resp := send(t, http.DefaultClient, "POST", e.srv.URL+"/api/v1/workers/connect", "", body, nil); resp.StatusCode != 400 {
		t.Errorf("start with a bad worker id = %d, want 400", resp.StatusCode)
	}
}
