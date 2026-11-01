package e2e

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/app"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/daemon"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/hometools"
)

// homeStateDirEnv names the worker's state directory for
// TestHomeToolsServerProcess, which runs only as a child of TestHomeAgent.
const homeStateDirEnv = "RO_TEST_E2E_HOME_STATE_DIR"

// TestHomeToolsServerProcess is `ro-worker mcp`, the Home tools' server, in
// a process of its own: the test binary run again by TestHomeAgent, as the
// Home agent runs the worker's binary.
func TestHomeToolsServerProcess(t *testing.T) {
	dir := os.Getenv(homeStateDirEnv)
	if dir == "" {
		t.Skip("runs as a child of TestHomeAgent")
	}
	_ = hometools.NewMCPServer(dir, "e2e").Run(context.Background(), &mcp.StdioTransport{})
	os.Exit(0) // before the test framework writes to stdout
}

// skewClock is the real clock, moved on by Advance: the control plane's
// waits pass without the test waiting for them.
type skewClock struct {
	mu   sync.Mutex
	skew time.Duration
}

func (c *skewClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().UTC().Add(c.skew)
}

func (c *skewClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.skew += d
}

// homeAgent is a scripted Home agent: an MCP client of the Home tools'
// server, which it runs as its child, as Claude Code, Codex and OpenCode do.
type homeAgent struct {
	t       *testing.T
	session *mcp.ClientSession
}

func startHomeAgent(t *testing.T, stateDir string) *homeAgent {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHomeToolsServerProcess$")
	cmd.Env = append(os.Environ(), homeStateDirEnv+"="+stateDir)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "scripted-home", Version: "e2e"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatalf("connect to the Home tools: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return &homeAgent{t: t, session: session}
}

// call calls a tool and decodes its structured result into out. It fails
// the test on a tool error.
func (h *homeAgent) call(tool string, args, out any) {
	h.t.Helper()
	if text, ok := h.try(tool, args, out); !ok {
		h.t.Fatalf("%s: %s", tool, text)
	}
}

// try calls a tool and returns, for a tool error, its text and false.
func (h *homeAgent) try(tool string, args, out any) (string, bool) {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := h.session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		h.t.Fatalf("%s: %v", tool, err)
	}
	if res.IsError {
		var text string
		if len(res.Content) > 0 {
			if c, ok := res.Content[0].(*mcp.TextContent); ok {
				text = c.Text
			}
		}
		return text, false
	}
	b, err := json.Marshal(res.StructuredContent)
	if err == nil {
		err = json.Unmarshal(b, out)
	}
	if err != nil {
		h.t.Fatalf("%s: decode %s: %v", tool, b, err)
	}
	return "", true
}

// status is request_status.
func (h *homeAgent) status(requestID string) hometools.Status {
	h.t.Helper()
	var st hometools.Status
	h.call(hometools.ToolRequestStatus, hometools.StatusArgs{RequestID: requestID}, &st)
	return st
}

// waitStatus polls request_status until the request reaches state.
func (h *homeAgent) waitStatus(requestID, state string) hometools.Status {
	h.t.Helper()
	var st hometools.Status
	waitFor(h.t, 10*time.Second, "request "+requestID+" to be "+state, func() bool {
		st = h.status(requestID)
		return st.State == state
	})
	return st
}

// homeRequest is a terminal request as the worker page shows it.
type homeRequest struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	SessionID   string `json:"session_id"`
	State       string `json:"state"`
	RequestedBy string `json:"requested_by"`
	EndReason   string `json:"end_reason"`
}

// homeWorkerPage is what the worker page reads of the Home agent.
type homeWorkerPage struct {
	HomeAgent *bool         `json:"home_agent"`
	Requests  []homeRequest `json:"terminal_requests"`
}

func (u *user) homePage(workerID string) homeWorkerPage {
	u.t.Helper()
	var p homeWorkerPage
	if got := u.call(http.MethodGet, "/api/v1/workers/"+workerID, nil, &p); got != http.StatusOK {
		u.t.Fatalf("GET worker = %d", got)
	}
	return p
}

// request finds a terminal request on the worker page.
func (u *user) findRequest(workerID, id string) (homeRequest, bool) {
	u.t.Helper()
	for _, r := range u.homePage(workerID).Requests {
		if r.ID == id {
			return r, true
		}
	}
	return homeRequest{}, false
}

// sessionStatus is a session's status in the sessions list, or "" when it
// is not there.
func (u *user) sessionStatus(workerID, id string) string {
	u.t.Helper()
	for _, s := range u.sessions(workerID) {
		if s.ID == id {
			return s.Status
		}
	}
	return ""
}

// eventTypes lists the ledger's event types for a subject, oldest first.
func (cp *controlPlane) eventTypes(t *testing.T, kind events.SubjectKind, id string) ([]events.Event, []events.Type) {
	t.Helper()
	evs, err := cp.db.ListEventsUnscoped(context.Background(), kind, id)
	if err != nil {
		t.Fatal(err)
	}
	types := make([]events.Type, len(evs))
	for i, e := range evs {
		types[i] = e.Type
	}
	return evs, types
}

// D-046 end to end (spec §7, H6): a scripted MCP client plays the Home
// agent, with no model, against the real control plane and worker. It
// lists the projects and agents, opens an agent, and asks three times to
// end one: the owner denies, the owner allows, and the owner does not
// answer.
func TestHomeAgent(t *testing.T) {
	if !hometools.Supported {
		t.Skip("the Home tab needs Linux")
	}
	clk := &skewClock{}
	cp := startControlPlane(t, func(c *app.Config) { c.TerminalClock = clk })
	owner := cp.setUp(t, ownerEmail)
	var stateDir string
	w := startParallelWorker(t, cp, owner.joinCode(), func(c *daemon.Config) {
		c.HomeWorker = "/usr/local/bin/ro-worker" // only named in the agent's arguments
		stateDir = c.StateDir
	})
	gitCommit(t, filepath.Join(w.root, "web"), "Fix the header")
	ownerWritable(t, w.root)
	main := owner.waitForRunning(w.ID, func(s slotSession) bool { return s.Slot == "main" })

	// The worker page offers Start Home, and the owner starts it.
	waitFor(t, 10*time.Second, "home_agent on the worker page", func() bool {
		p := owner.homePage(w.ID)
		return p.HomeAgent != nil && *p.HomeAgent
	})
	if code, c := owner.post("/api/v1/workers/"+w.ID+"/terminals",
		map[string]string{"agent_type": "claude-code", "role": "home"}); code != http.StatusAccepted {
		t.Fatalf("start Home = %d %s", code, c)
	}
	home := owner.waitForRunning(w.ID, func(s slotSession) bool { return s.Slot == "home" })
	if home.TmuxName != "ro-home" || home.WorkspaceDir != w.root {
		t.Fatalf("Home session = %+v, want ro-home in the projects root", home)
	}
	if code, c := owner.post("/api/v1/workers/"+w.ID+"/terminals",
		map[string]string{"agent_type": "codex", "role": "home"}); code != http.StatusConflict || c != "home_exists" {
		t.Fatalf("a second Home = %d %s, want 409 home_exists", code, c)
	}

	agent := startHomeAgent(t, stateDir)
	tools, err := agent.session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	if want := []string{"end_agent", "list_agents", "list_projects", "open_agent", "request_status"}; !slices.Equal(names, want) {
		t.Fatalf("tools = %v, want %v", names, want)
	}

	// list_projects: every folder, git state, and who runs where.
	var projects hometools.Projects
	agent.call(hometools.ToolListProjects, struct{}{}, &projects)
	if projects.Root != w.root || len(projects.Projects) != 3 {
		t.Fatalf("list_projects = %+v, want main, web and api under %s", projects, w.root)
	}
	for _, p := range projects.Projects {
		switch filepath.Base(p.Path) {
		case "web":
			if !p.Git || p.LastCommit == nil || p.LastCommit.Subject != "Fix the header" || len(p.Agents) != 0 {
				t.Errorf("web = %+v, want a git repository with its last commit and no agent", p)
			}
		case "main":
			if p.Git || !slices.Equal(p.Agents, []string{main.ID}) {
				t.Errorf("main = %+v, want no git and the main agent", p)
			}
		}
	}

	// list_agents: the main tab and Home itself.
	var agents hometools.Agents
	agent.call(hometools.ToolListAgents, struct{}{}, &agents)
	slots := map[string]string{}
	for _, a := range agents.Agents {
		slots[a.Slot] = a.SessionID
	}
	if len(agents.Agents) != 2 || slots["main"] != main.ID || slots["home"] != home.ID {
		t.Fatalf("list_agents = %+v, want main %s and home %s", agents, main.ID, home.ID)
	}

	// open_agent: Codex in web, a new tab the owner sees as Home's.
	var opened hometools.Status
	agent.call(hometools.ToolOpenAgent, hometools.OpenArgs{Folder: filepath.Join(w.root, "web"), Agent: "codex"}, &opened)
	if opened.State != "pending" || opened.RequestID == "" {
		t.Fatalf("open_agent = %+v, want pending with a request id", opened)
	}
	done := agent.waitStatus(opened.RequestID, "done")
	web := owner.waitForRunning(w.ID, func(s slotSession) bool { return s.ID == done.SessionID })
	if web.Slot != "extra" || web.AgentType != "codex" || web.WorkspaceDir != filepath.Join(w.root, "web") {
		t.Fatalf("opened session = %+v, want codex in web", web)
	}
	if web.StartRequestID != opened.RequestID {
		t.Fatalf("session's start_request_id = %q, want Home's request %q", web.StartRequestID, opened.RequestID)
	}
	evs, _ := cp.eventTypes(t, events.SubjectWorker, w.ID)
	var byHome bool
	for _, e := range evs {
		if e.Type == events.TerminalSessionStartRequested && e.Payload["request_id"] == opened.RequestID {
			byHome = e.Payload["requested_by"] == "home" && e.Payload["home_session_id"] == home.ID
		}
	}
	if !byHome {
		t.Fatalf("the ledger has no start_requested by Home for %s: %+v", opened.RequestID, evs)
	}

	// The same folder again: refused, as the owner's own start would be.
	var again hometools.Status
	agent.call(hometools.ToolOpenAgent, hometools.OpenArgs{Folder: filepath.Join(w.root, "web"), Agent: "claude-code"}, &again)
	if again.State != "refused" || again.Reason != "folder_in_use" {
		t.Fatalf("open_agent in a busy folder = %+v, want refused folder_in_use", again)
	}

	// end_agent, denied: the owner reads the reason and keeps the agent.
	endWeb := func(reason string) hometools.Status {
		t.Helper()
		var st hometools.Status
		agent.call(hometools.ToolEndAgent, hometools.EndArgs{SessionID: web.ID, Reason: reason}, &st)
		if st.State != "awaiting_owner" || st.RequestID == "" {
			t.Fatalf("end_agent = %+v, want awaiting_owner with a request id", st)
		}
		r, ok := owner.findRequest(w.ID, st.RequestID)
		if !ok || r.Kind != "end" || r.State != "awaiting_owner" || r.RequestedBy != "home" ||
			r.SessionID != web.ID || r.EndReason != reason {
			t.Fatalf("the owner sees %+v, %v; want Home's end of %s awaiting them, with its reason", r, ok, web.ID)
		}
		return st
	}
	denied := endWeb("The header fix is merged")
	var answer struct {
		Request homeRequest `json:"request"`
	}
	if got := owner.call(http.MethodPost, "/api/v1/terminal-requests/"+denied.RequestID+"/deny", nil, &answer); got != http.StatusOK ||
		answer.Request.State != "denied" {
		t.Fatalf("deny = %d %+v, want 200 denied", got, answer)
	}
	if st := agent.status(denied.RequestID); st.State != "denied" {
		t.Fatalf("request_status after deny = %+v", st)
	}
	if code, c := owner.post("/api/v1/terminal-requests/"+denied.RequestID+"/allow", nil); code != http.StatusConflict || c != "not_awaiting" {
		t.Fatalf("allow after deny = %d %s, want 409 not_awaiting", code, c)
	}
	if s := owner.sessionStatus(w.ID, web.ID); s != "running" {
		t.Fatalf("web after deny = %q, want running", s)
	}

	// end_agent, allowed: the agent ends and Home learns it.
	allowed := endWeb("Done: the header fix is merged")
	if got := owner.call(http.MethodPost, "/api/v1/terminal-requests/"+allowed.RequestID+"/allow", nil, &answer); got != http.StatusAccepted ||
		answer.Request.State != "pending" {
		t.Fatalf("allow = %d %+v, want 202 pending", got, answer)
	}
	if st := agent.waitStatus(allowed.RequestID, "done"); st.SessionID != web.ID {
		t.Fatalf("request_status after allow = %+v, want done for %s", st, web.ID)
	}
	waitFor(t, 10*time.Second, "web to exit", func() bool { return owner.sessionStatus(w.ID, web.ID) == "exited" })
	agent.call(hometools.ToolListAgents, struct{}{}, &agents)
	for _, a := range agents.Agents {
		if a.SessionID == web.ID && a.State != "exited" {
			t.Fatalf("list_agents after the end = %+v", agents)
		}
	}
	_, types := cp.eventTypes(t, events.SubjectTerminalSession, web.ID)
	for _, want := range []events.Type{events.TerminalSessionEndDeclined, events.TerminalSessionEndConfirmed} {
		if !slices.Contains(types, want) {
			t.Errorf("web's ledger = %v, want %s", types, want)
		}
	}

	// end_agent, unanswered: after 5 minutes it expires and nothing ends.
	var expired hometools.Status
	agent.call(hometools.ToolEndAgent, hometools.EndArgs{SessionID: main.ID, Reason: "Idle since yesterday"}, &expired)
	if expired.State != "awaiting_owner" {
		t.Fatalf("end_agent on main = %+v, want awaiting_owner", expired)
	}
	clk.Advance(5*time.Minute + time.Second)
	if st := agent.status(expired.RequestID); st.State != "expired" {
		t.Fatalf("request_status after 5 minutes = %+v, want expired", st)
	}
	if r, ok := owner.findRequest(w.ID, expired.RequestID); ok && r.State == "awaiting_owner" {
		t.Fatalf("the owner still sees %+v awaiting them", r)
	}
	if code, c := owner.post("/api/v1/terminal-requests/"+expired.RequestID+"/allow", nil); code != http.StatusConflict || c != "not_awaiting" {
		t.Fatalf("allow after expiry = %d %s, want 409 not_awaiting", code, c)
	}
	if s := owner.sessionStatus(w.ID, main.ID); s != "running" {
		t.Fatalf("main after expiry = %q, want running", s)
	}
	_, types = cp.eventTypes(t, events.SubjectTerminalSession, main.ID)
	if slices.Contains(types, events.TerminalSessionEndConfirmed) || slices.Contains(types, events.TerminalSessionEndDeclined) {
		t.Fatalf("main's ledger = %v: expiry is not an answer", types)
	}
}

// gitCommit makes dir a git repository with one commit.
func gitCommit(t *testing.T, dir, subject string) {
	t.Helper()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"commit", "-q", "--allow-empty", "-m", subject},
	} {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com",
			"-c", "commit.gpgsign=false"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// ownerWritable makes dir and everything in it writable by this user alone,
// whatever the umask: the worker runs no git in a repository that a group
// it shares may write (D-050), and CI's umask is 0002.
func ownerWritable(t *testing.T, dir string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil || d.Type()&fs.ModeSymlink != 0 {
			return err
		}
		return os.Chmod(path, info.Mode().Perm()&^0o022)
	})
	if err != nil {
		t.Fatal(err)
	}
}
