package daemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/daemon"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/identity"
)

// connectServer plays the control plane's side of the browser flow. polls
// answers each poll in turn (the last one repeats): a status, "gone" for a
// 404, "flaky" for a 502, "garbled" for a 200 that is not JSON, or "other"
// for an approval answered for another worker. An approved poll carries the
// requesting worker's id and the secret rowk_from_browser.
type connectServer struct {
	*httptest.Server
	mu     sync.Mutex
	polls  []string
	start  map[string]string
	nPolls int
}

func newConnectServer(t *testing.T, startStatus int, polls ...string) *connectServer {
	t.Helper()
	cs := &connectServer{polls: polls}
	cs.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		cs.mu.Lock()
		defer cs.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/workers/connect":
			cs.start = body
			w.WriteHeader(startStatus)
			_ = json.NewEncoder(w).Encode(map[string]any{"user_code": "K7QM-2XRA", "poll_token": "rocp_t", "interval": 3})
		case "/api/v1/workers/connect/poll":
			if body["poll_token"] != "rocp_t" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			p := cs.polls[min(cs.nPolls, len(cs.polls)-1)]
			cs.nPolls++
			switch p {
			case "gone":
				w.WriteHeader(http.StatusNotFound)
			case "flaky":
				w.WriteHeader(http.StatusBadGateway)
			case "forbidden":
				w.WriteHeader(http.StatusForbidden)
			case "garbled":
				_, _ = w.Write([]byte("<html>"))
			case "approved":
				_ = json.NewEncoder(w).Encode(map[string]string{"status": p, "worker_id": cs.start["worker_id"], "secret": "rowk_from_browser"})
			case "other":
				_ = json.NewEncoder(w).Encode(map[string]string{"status": "approved", "worker_id": "worker_someoneelse", "secret": "rowk_x"})
			default:
				_ = json.NewEncoder(w).Encode(map[string]string{"status": p})
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(cs.Close)
	return cs
}

func TestConnectWaitsForApprovalThenJoins(t *testing.T) {
	var opened []string
	defer daemon.FastConnect(func(l string) { opened = append(opened, l) })()
	cs := newConnectServer(t, http.StatusCreated, "pending", "flaky", "pending", "approved")
	cfg := daemon.Config{StateDir: t.TempDir(), DisplayName: "laptop"}
	var out bytes.Buffer
	if err := daemon.Connect(context.Background(), cfg, cs.URL+"/", false, &out, quietLog()); err != nil {
		t.Fatal(err)
	}
	link := cs.URL + "/connect?code=K7QM-2XRA"
	if !strings.Contains(out.String(), link) || !strings.Contains(out.String(), "K7QM-2XRA") || !strings.Contains(out.String(), "Approved.") {
		t.Errorf("output = %q, want the link, the code and Approved.", out.String())
	}
	if len(opened) != 1 || opened[0] != link {
		t.Errorf("opened %v, want %s", opened, link)
	}
	id, _ := identity.Load(cfg.StateDir)
	if cs.start["worker_id"] != id.WorkerID || cs.start["display_name"] != "laptop" || cs.start["os"] == "" {
		t.Errorf("connect request = %v", cs.start)
	}
	if c, err := identity.LoadCredential(cfg.StateDir); err != nil || c.Secret != "rowk_from_browser" || c.ServerURL != cs.URL {
		t.Errorf("credential = %+v, %v", c, err)
	}
}

func TestConnectEndsWithoutACredential(t *testing.T) {
	defer daemon.FastConnect(func(string) {})()
	for name, tc := range map[string]struct {
		start int
		polls []string
		want  string
	}{
		"denied":     {http.StatusCreated, []string{"pending", "denied"}, "denied"},
		"expired":    {http.StatusCreated, []string{"pending", "gone"}, "run the command again"},
		"limited":    {http.StatusTooManyRequests, []string{"pending"}, "too many"},
		"old server": {http.StatusNotFound, []string{"pending"}, "--code"},
		"bad answer": {http.StatusInternalServerError, []string{"pending"}, "HTTP 500"},
		"garbled":    {http.StatusCreated, []string{"pending", "garbled"}, "unexpected response"},
		"other":      {http.StatusCreated, []string{"other"}, "worker_someoneelse"},
		"elsewhere":  {http.StatusCreated, []string{"forbidden"}, "another account"},
	} {
		t.Run(name, func(t *testing.T) {
			cs := newConnectServer(t, tc.start, tc.polls...)
			cfg := daemon.Config{StateDir: t.TempDir()}
			var out bytes.Buffer
			err := daemon.Connect(context.Background(), cfg, cs.URL, false, &out, quietLog())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want it to say %q", err, tc.want)
			}
			if _, err := identity.LoadCredential(cfg.StateDir); err == nil {
				t.Error("a credential was written")
			}
		})
	}
}

func TestConnectStopsWithItsContext(t *testing.T) {
	defer daemon.FastConnect(func(string) {})()
	cs := newConnectServer(t, http.StatusCreated, "pending")
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := daemon.Connect(ctx, daemon.Config{StateDir: t.TempDir()}, cs.URL, false, &bytes.Buffer{}, quietLog())
	if err == nil {
		t.Fatal("Connect returned nil after its context ended")
	}
}

func TestConnectRefusesPlainHTTPToAnotherMachine(t *testing.T) {
	err := daemon.Connect(context.Background(), daemon.Config{StateDir: t.TempDir()}, "http://ro.example.com", false, &bytes.Buffer{}, quietLog())
	if err == nil || !strings.Contains(err.Error(), "--allow-http") {
		t.Errorf("err = %v, want it to mention --allow-http", err)
	}
}
