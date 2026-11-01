package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/daemon"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/pty"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session/sessiontest"
)

// slotSession is a terminal session as the sessions list shows it (D-035).
type slotSession struct {
	ID           string `json:"id"`
	TmuxName     string `json:"tmux_name"`
	Slot         string `json:"slot"`
	AgentType    string `json:"agent_type"`
	WorkspaceDir string `json:"workspace_dir"`
	Status       string `json:"status"`
	// StartRequestID is the request that started it, the Home agent's own.
	StartRequestID string `json:"start_request_id"`
}

// parallelWorker is a worker whose every slot gets its own fake terminal.
type parallelWorker struct {
	ID   string
	root string // RO_PROJECTS_DIR: main/, web/, api/

	mu       sync.Mutex
	backends map[string][]*sessiontest.Backend // by tmux name, oldest first
}

func startParallelWorker(t *testing.T, cp *controlPlane, code string, opts ...func(*daemon.Config)) *parallelWorker {
	t.Helper()
	return startParallelWorkerVia(t, cp, code, "", opts...)
}

// startParallelWorkerVia is startParallelWorker reaching the control plane
// through via, a proxy's URL, when it is not empty.
func startParallelWorkerVia(t *testing.T, cp *controlPlane, code, via string, opts ...func(*daemon.Config)) *parallelWorker {
	t.Helper()
	cfg := joinWorker(t, cp, code)
	if via != "" {
		cfg.ControlPlaneURL = via // joined directly; runs through the proxy
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"main", "web", "api"} {
		if err := os.Mkdir(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg.Session.WorkspaceDir = filepath.Join(root, "main")
	cfg.ProjectsDir = root
	cfg.MaxTerminals = 3
	cfg.LookPath = func(prog string) (string, error) {
		if prog == "claude" || prog == "codex" {
			return "/usr/bin/" + prog, nil
		}
		return "", errors.New("not found")
	}
	for _, o := range opts {
		o(&cfg)
	}
	id, err := daemon.ResolveWorkerID(cfg, quiet)
	if err != nil {
		t.Fatal(err)
	}
	w := &parallelWorker{ID: id, root: root, backends: map[string][]*sessiontest.Backend{}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- daemon.RunWithBackends(ctx, cfg, quiet, func(c session.Config) session.Backend {
			b := sessiontest.NewBackend([]byte(c.Agent + "@" + filepath.Base(c.WorkspaceDir)))
			if c.Home != nil {
				// The Home pane is this test's process, so the Home tools'
				// server, a child of it, is inside the Home tab.
				b.SetPane(pty.Pane{PID: os.Getpid(), Created: time.Now()})
			}
			w.mu.Lock()
			w.backends[c.TmuxSession] = append(w.backends[c.TmuxSession], b)
			w.mu.Unlock()
			return b
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("the worker did not stop")
		}
	})
	return w
}

// latest is the newest fake terminal started for the tmux name.
func (w *parallelWorker) latest(name string) *sessiontest.Backend {
	w.mu.Lock()
	defer w.mu.Unlock()
	bs := w.backends[name]
	return bs[len(bs)-1]
}

func (u *user) sessions(workerID string) []slotSession {
	u.t.Helper()
	var list struct{ Sessions []slotSession }
	if got := u.call(http.MethodGet, "/api/v1/workers/"+workerID+"/sessions", nil, &list); got != http.StatusOK {
		u.t.Fatalf("GET sessions = %d", got)
	}
	return list.Sessions
}

// waitForRunning waits for a running session match accepts.
func (u *user) waitForRunning(workerID string, match func(slotSession) bool) slotSession {
	u.t.Helper()
	var found slotSession
	waitFor(u.t, 10*time.Second, "a matching running session", func() bool {
		for _, s := range u.sessions(workerID) {
			if s.Status == "running" && match(s) {
				found = s
				return true
			}
		}
		return false
	})
	return found
}

type problemBody struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// post sends a command and returns its status and, for an error, the code.
func (u *user) post(path string, body any) (int, string) {
	u.t.Helper()
	resp := u.request(http.MethodPost, path, body)
	defer resp.Body.Close()
	var p problemBody
	if resp.StatusCode >= 300 {
		_ = json.NewDecoder(resp.Body).Decode(&p)
	}
	return resp.StatusCode, p.Code
}

// ReadExited reads frames until a status frame says the agent exited.
func (tb *tab) ReadExited() {
	tb.t.Helper()
	for {
		f := tb.readFrame()
		if f[0] == 0x04 && strings.Contains(string(f[1:]), "STATE_EXITED") {
			return
		}
	}
}

// D-035 end to end: an agent per folder in parallel, each in its own tab;
// one agent per folder; a folder the worker refuses; changing the main
// agent and folder; ending an agent.
func TestAgentsRunInParallelInTheirOwnFolders(t *testing.T) {
	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)
	w := startParallelWorker(t, cp, owner.joinCode())
	main := owner.waitForRunning(w.ID, func(s slotSession) bool { return s.Slot == "main" })
	if main.AgentType != "claude-code" || main.WorkspaceDir != filepath.Join(w.root, "main") {
		t.Fatalf("main session = %+v", main)
	}
	mainTab := owner.openStream(main.ID, 80, 24)
	if got := mainTab.ReadSnapshot(); got != "claude-code@main" {
		t.Fatalf("main snapshot = %q", got)
	}

	// The worker page shows its folders and its limit.
	var wk struct {
		Projects *struct {
			Root  string
			Items []struct{ Path string }
		} `json:"projects"`
		Max *int `json:"max_terminal_sessions"`
	}
	waitFor(t, 10*time.Second, "the project list", func() bool {
		owner.call(http.MethodGet, "/api/v1/workers/"+w.ID, nil, &wk)
		return wk.Projects != nil
	})
	if wk.Max == nil || *wk.Max != 3 || wk.Projects.Root != w.root || len(wk.Projects.Items) != 3 {
		t.Fatalf("worker = projects %+v, max %v", wk.Projects, wk.Max)
	}

	// A second agent, Codex, in web.
	if code, c := owner.post("/api/v1/workers/"+w.ID+"/terminals",
		map[string]string{"agent_type": "codex", "directory": filepath.Join(w.root, "web")}); code != http.StatusAccepted {
		t.Fatalf("start codex = %d %s", code, c)
	}
	web := owner.waitForRunning(w.ID, func(s slotSession) bool { return s.Slot == "extra" && s.AgentType == "codex" })
	if web.WorkspaceDir != filepath.Join(w.root, "web") {
		t.Fatalf("codex session = %+v", web)
	}
	webTab := owner.openStream(web.ID, 100, 30)
	if got := webTab.ReadSnapshot(); got != "codex@web" {
		t.Fatalf("codex snapshot = %q", got)
	}

	// Each tab reaches its own agent, and each agent's output its own tab.
	webTab.Type("to codex")
	if in, ok := w.latest(web.TmuxName).ReadInput(5 * time.Second); !ok || string(in) != "to codex" {
		t.Fatalf("codex got %q, %v", in, ok)
	}
	mainTab.Type("to claude")
	if in, ok := w.latest("ro-main").ReadInput(5 * time.Second); !ok || string(in) != "to claude" {
		t.Fatalf("claude got %q, %v", in, ok)
	}
	if err := w.latest(web.TmuxName).Print([]byte("from codex")); err != nil {
		t.Fatal(err)
	}
	if got := webTab.ReadOutput(); got != "from codex" {
		t.Fatalf("web tab got %q", got)
	}
	if err := w.latest("ro-main").Print([]byte("from claude")); err != nil {
		t.Fatal(err)
	}
	if got := mainTab.ReadOutput(); got != "from claude" {
		t.Fatalf("main tab got %q", got)
	}

	// One agent per folder, checked by the control plane.
	if code, c := owner.post("/api/v1/workers/"+w.ID+"/terminals",
		map[string]string{"agent_type": "codex", "directory": filepath.Join(w.root, "web", "sub")}); code != http.StatusConflict || c != "folder_in_use" {
		t.Fatalf("start inside web = %d %s, want 409 folder_in_use", code, c)
	}
	// A folder outside the projects root, refused by the worker.
	if code, c := owner.post("/api/v1/workers/"+w.ID+"/terminals",
		map[string]string{"agent_type": "claude-code", "directory": "/etc"}); code != http.StatusAccepted {
		t.Fatalf("start in /etc = %d %s, want 202 (the worker decides)", code, c)
	}
	var refused struct {
		Requests []struct{ State, Reason string } `json:"terminal_requests"`
	}
	waitFor(t, 10*time.Second, "the worker's refusal", func() bool {
		owner.call(http.MethodGet, "/api/v1/workers/"+w.ID, nil, &refused)
		return len(refused.Requests) == 1 && refused.Requests[0].State == "refused"
	})
	if refused.Requests[0].Reason != "bad_directory" {
		t.Fatalf("refusal = %+v", refused.Requests)
	}

	// Change the main tab to Codex in api: its tab sees the exit, and a new
	// main session runs codex there.
	if code, c := owner.post("/api/v1/sessions/"+main.ID+"/restart",
		map[string]string{"agent_type": "codex", "directory": filepath.Join(w.root, "api")}); code != http.StatusAccepted {
		t.Fatalf("restart = %d %s", code, c)
	}
	mainTab.ReadExited()
	next := owner.waitForRunning(w.ID, func(s slotSession) bool { return s.Slot == "main" && s.ID != main.ID })
	if next.AgentType != "codex" {
		t.Fatalf("new main session = %+v", next)
	}
	for _, s := range owner.sessions(w.ID) {
		if s.ID == main.ID && s.Status != "exited" {
			t.Fatalf("replaced main session = %+v, want exited", s)
		}
	}

	// End the web agent: its tab sees the exit; its folder stays.
	if code, c := owner.post("/api/v1/sessions/"+web.ID+"/end", nil); code != http.StatusAccepted {
		t.Fatalf("end = %d %s", code, c)
	}
	webTab.ReadExited()
	waitFor(t, 10*time.Second, "the web session to end", func() bool {
		for _, s := range owner.sessions(w.ID) {
			if s.ID == web.ID {
				return s.Status == "exited"
			}
		}
		return false
	})
	if _, err := os.Stat(filepath.Join(w.root, "web")); err != nil {
		t.Fatalf("web folder after end: %v", err)
	}
}
