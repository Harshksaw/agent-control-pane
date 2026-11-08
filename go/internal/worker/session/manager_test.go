package session_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/projects"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/pty"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session/sessiontest"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/slots"
)

var parallel = []string{workerws.FeatureTerminalSessions, workerws.FeatureParallelTerminals}

// harness runs a Manager on fake backends, one per slot, in a temp tree:
// root/{main,web,web/sub,api}.
type harness struct {
	t     *testing.T
	m     *session.Manager
	root  string
	state string
	out   chan *workerv1.WorkerMessage
	// skipped holds frames next passed over, oldest first.
	skipped []*workerv1.WorkerMessage

	mu       sync.Mutex
	backends map[string][]*sessiontest.Backend // by tmux name, oldest first
	configs  map[string][]session.Config       // the same, the slot's settings
	// homeStarting is what ManagerConfig.HomeStarting runs; nil does nothing.
	homeStarting func() error
}

func newHarness(t *testing.T, max int, adopt []pty.SessionInfo) *harness {
	t.Helper()
	return buildHarness(t, max, adopt, "main")
}

// buildHarness is newHarness with the main slot's folder given as mainDir,
// relative to the root.
func buildHarness(t *testing.T, max int, adopt []pty.SessionInfo, mainDir string) *harness {
	t.Helper()
	var list func(*harness) []pty.SessionInfo
	if adopt != nil {
		list = func(*harness) []pty.SessionInfo { return adopt }
	}
	return buildHarnessWith(t, max, list, mainDir)
}

// buildHarnessWith is buildHarness with the sessions to adopt made from the
// harness, so they can name its folders. Nil adopts none.
func buildHarnessWith(t *testing.T, max int, adopt func(*harness) []pty.SessionInfo, mainDir string, tweak ...func(*session.ManagerConfig)) *harness {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, root: base, state: t.TempDir(), backends: map[string][]*sessiontest.Backend{}, configs: map[string][]session.Config{}}
	for _, d := range []string{"main", "web/sub", "api"} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if mainDir != "main" {
		if err := os.Symlink(filepath.Join(base, "main"), filepath.Join(base, mainDir)); err != nil {
			t.Fatal(err)
		}
	}
	roots, err := projects.New(base, filepath.Join(base, mainDir))
	if err != nil {
		t.Fatal(err)
	}
	main := session.Config{Agent: "claude-code", TmuxSession: "ro-main", WorkspaceDir: h.dir(mainDir), Record: true}
	cfg := session.ManagerConfig{
		Main: main, EnvMain: slots.Slot{Agent: "claude-code", Dir: h.dir("main")},
		StateDir: h.state, Max: max, Roots: &roots, HomeWorker: "/opt/ro/ro-worker",
		LookPath: func(prog string) (string, error) {
			if prog == "opencode" {
				return "", errors.New("not found")
			}
			return "/bin/" + prog, nil
		},
		HomeStarting: func() error {
			h.mu.Lock()
			f := h.homeStarting
			h.mu.Unlock()
			if f == nil {
				return nil
			}
			return f()
		},
		NewBackend: func(c session.Config) session.Backend {
			b := sessiontest.NewBackend([]byte(c.TmuxSession))
			h.mu.Lock()
			h.backends[c.TmuxSession] = append(h.backends[c.TmuxSession], b)
			h.configs[c.TmuxSession] = append(h.configs[c.TmuxSession], c)
			h.mu.Unlock()
			return b
		},
	}
	if adopt != nil {
		list := adopt(h)
		cfg.List = func(context.Context) ([]pty.SessionInfo, error) { return list, nil }
	}
	for _, f := range tweak {
		f(&cfg)
	}
	h.m = session.NewManager(cfg, quietLog())
	if err := h.m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.m.Close() })
	return h
}

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func (h *harness) dir(rel string) string { return filepath.Join(h.root, rel) }

// connect simulates a welcome with features; every frame the manager sends
// lands on h.out.
func (h *harness) connect(features []string) {
	h.out = make(chan *workerv1.WorkerMessage, 256)
	h.skipped = nil
	out := h.out
	h.m.Connected(features, func(m *workerv1.WorkerMessage) bool {
		select {
		case out <- m:
			return true
		default:
			return false
		}
	})
}

// next returns the first frame match accepts: one skipped by an earlier
// call, else the next to arrive. Frames it skips are kept for later calls.
func (h *harness) next(match func(*workerv1.WorkerMessage) bool) *workerv1.WorkerMessage {
	h.t.Helper()
	for i, m := range h.skipped {
		if match(m) {
			h.skipped = slices.Delete(h.skipped, i, i+1)
			return m
		}
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m := <-h.out:
			if match(m) {
				return m
			}
			h.skipped = append(h.skipped, m)
		case <-deadline:
			h.t.Fatal("expected frame did not arrive")
			return nil
		}
	}
}

// none fails if a frame match accepts was skipped or arrives within 200 ms.
func (h *harness) none(match func(*workerv1.WorkerMessage) bool) {
	h.t.Helper()
	deadline := time.After(200 * time.Millisecond)
	for {
		for _, m := range h.skipped {
			if match(m) {
				h.t.Fatalf("unexpected frame: %v", m)
			}
		}
		select {
		case m := <-h.out:
			h.skipped = append(h.skipped, m)
		case <-deadline:
			return
		}
	}
}

func (h *harness) announce() *workerv1.SessionAnnounce {
	h.t.Helper()
	return h.next(func(m *workerv1.WorkerMessage) bool { return m.GetSessionAnnounce() != nil }).GetSessionAnnounce()
}

func (h *harness) refusal() *workerv1.SessionCommandRefused {
	h.t.Helper()
	return h.next(func(m *workerv1.WorkerMessage) bool { return m.GetSessionCommandRefused() != nil }).GetSessionCommandRefused()
}

func (h *harness) exited(sessionID string) {
	h.t.Helper()
	h.next(func(m *workerv1.WorkerMessage) bool {
		s := m.GetSessionStatus()
		return s != nil && s.GetSessionId() == sessionID && s.GetState() == workerv1.SessionStatus_STATE_EXITED
	})
}

// assign answers an announce as the control plane would, echoing tmux_name.
func (h *harness) assign(a *workerv1.SessionAnnounce, id string) {
	h.m.Handle(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionAssigned{
		SessionAssigned: &workerv1.SessionAssigned{SessionId: id, TmuxName: a.GetTmuxName()},
	}})
	// The assignment is confirmed by the runtime's first status.
	h.next(func(m *workerv1.WorkerMessage) bool { return m.GetSessionStatus().GetSessionId() == id })
}

// startAfterEnd starts req, retrying while the worker still finishes ending
// the slot's previous agent (REASON_BUSY), as the browser would.
func (h *harness) startAfterEnd(req *workerv1.SessionStart) *workerv1.SessionAnnounce {
	h.t.Helper()
	for range 100 {
		h.start(req)
		m := h.next(func(m *workerv1.WorkerMessage) bool {
			return m.GetSessionAnnounce() != nil || m.GetSessionCommandRefused().GetRequestId() == req.GetRequestId()
		})
		if a := m.GetSessionAnnounce(); a != nil {
			return a
		}
		if r := m.GetSessionCommandRefused(); r.GetReason() != workerv1.SessionCommandRefused_REASON_BUSY {
			h.t.Fatalf("start %s refused: %v", req.GetRequestId(), r)
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.t.Fatalf("start %s stayed busy", req.GetRequestId())
	return nil
}

func (h *harness) start(req *workerv1.SessionStart) {
	h.m.Handle(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionStart{SessionStart: req}})
}

func (h *harness) end(requestID, sessionID string) {
	h.m.Handle(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionEnd{
		SessionEnd: &workerv1.SessionEnd{RequestId: requestID, SessionId: sessionID},
	}})
}

func (h *harness) backend(name string, i int) *sessiontest.Backend {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.backends[name][i]
}

// connectMain connects with parallel terminals, assigns the main slot
// tsess_main and drains the project report.
func (h *harness) connectMain() {
	h.t.Helper()
	h.connect(parallel)
	a := h.announce()
	if a.GetTmuxName() != "ro-main" || a.GetAgentType() != "claude-code" || a.GetWorkspaceDir() != h.dir("main") {
		h.t.Fatalf("main announce = %v", a)
	}
	h.assign(a, "tsess_main")
}

// startExtra starts agent in dir and assigns it id, returning its tmux name.
func (h *harness) startExtra(requestID, agent, dir, id string) string {
	h.t.Helper()
	h.start(&workerv1.SessionStart{RequestId: requestID, AgentType: agent, Directory: dir})
	a := h.announce()
	if a.GetStartRequestId() != requestID || a.GetAgentType() != agent || a.GetReplacesSessionId() != "" {
		h.t.Fatalf("announce for %s = %v", requestID, a)
	}
	h.assign(a, id)
	return a.GetTmuxName()
}

func TestManagerRunsAgentsInParallel(t *testing.T) {
	h := newHarness(t, 4, nil)
	h.connectMain()

	report := h.next(func(m *workerv1.WorkerMessage) bool { return m.GetProjectsReport() != nil }).GetProjectsReport()
	if report.GetRoot() != h.root || len(report.GetProjects()) == 0 || report.GetProjects()[0].GetPath() != h.dir("main") {
		t.Fatalf("projects report = %v", report)
	}

	t.Setenv("HOME", h.root)
	name := h.startExtra("treq_1", "codex", "~/web", "tsess_web")
	if !strings.HasPrefix(name, "ro-") || len(name) != 7 || name == "ro-main" {
		t.Fatalf("new slot name = %q", name)
	}

	// Input reaches the agent of the session it names, and only that one.
	h.m.Handle(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionInput{
		SessionInput: &workerv1.SessionInput{SessionId: "tsess_web", Data: []byte("to codex")},
	}})
	if got, ok := h.backend(name, 0).ReadInput(2 * time.Second); !ok || string(got) != "to codex" {
		t.Fatalf("codex got %q, %v", got, ok)
	}
	if got, ok := h.backend("ro-main", 0).ReadInput(100 * time.Millisecond); ok {
		t.Fatalf("main got input meant for codex: %q", got)
	}
	// Output from each slot carries its own session id.
	if err := h.backend(name, 0).Print([]byte("from codex")); err != nil {
		t.Fatal(err)
	}
	out := h.next(func(m *workerv1.WorkerMessage) bool { return m.GetSessionOutput() != nil }).GetSessionOutput()
	if out.GetSessionId() != "tsess_web" || string(out.GetData()) != "from codex" {
		t.Fatalf("output = %v", out)
	}
}

func TestManagerKeepsOneAgentPerFolder(t *testing.T) {
	h := newHarness(t, 4, nil)
	h.connectMain()
	h.startExtra("treq_1", "codex", h.dir("web"), "tsess_web")

	for _, dir := range []string{h.dir("main"), h.dir("web"), h.dir("web/sub"), h.root} {
		h.start(&workerv1.SessionStart{RequestId: "treq_x", AgentType: "codex", Directory: dir})
		if r := h.refusal(); r.GetReason() != workerv1.SessionCommandRefused_REASON_FOLDER_IN_USE {
			t.Fatalf("start in %s: %v, want FOLDER_IN_USE", dir, r)
		}
	}
	h.start(&workerv1.SessionStart{RequestId: "treq_2", AgentType: "codex", Directory: "/etc"})
	if r := h.refusal(); r.GetReason() != workerv1.SessionCommandRefused_REASON_BAD_DIRECTORY {
		t.Fatalf("start in /etc: %v, want BAD_DIRECTORY", r)
	}
	h.start(&workerv1.SessionStart{RequestId: "treq_3", AgentType: "codex"})
	if r := h.refusal(); r.GetReason() != workerv1.SessionCommandRefused_REASON_BAD_DIRECTORY {
		t.Fatalf("new slot without a folder: %v, want BAD_DIRECTORY", r)
	}
}

func TestManagerRefusesUnknownAndMissingAgentsAndEnforcesTheLimit(t *testing.T) {
	h := newHarness(t, 2, nil)
	h.connectMain()

	h.start(&workerv1.SessionStart{RequestId: "treq_1", AgentType: "nope", Directory: h.dir("api")})
	if r := h.refusal(); r.GetReason() != workerv1.SessionCommandRefused_REASON_UNKNOWN_AGENT {
		t.Fatalf("unknown agent: %v", r)
	}
	h.start(&workerv1.SessionStart{RequestId: "treq_2", AgentType: "opencode", Directory: h.dir("api")})
	if r := h.refusal(); r.GetReason() != workerv1.SessionCommandRefused_REASON_NOT_INSTALLED || r.GetRequestId() != "treq_2" {
		t.Fatalf("missing program: %v", r)
	}
	h.startExtra("treq_3", "codex", h.dir("api"), "tsess_api")
	h.start(&workerv1.SessionStart{RequestId: "treq_4", AgentType: "codex", Directory: h.dir("web")})
	if r := h.refusal(); r.GetReason() != workerv1.SessionCommandRefused_REASON_LIMIT {
		t.Fatalf("third agent with a limit of two: %v", r)
	}
}

// A worker can turn the plain shell off (RO_SHELL=off, D-075): then a start
// for it is refused and a surviving shell tmux session is not adopted; allowed,
// it starts like any agent.
func TestManagerShellCanBeTurnedOff(t *testing.T) {
	h := newHarness(t, 3, nil)
	h.connectMain()
	h.start(&workerv1.SessionStart{RequestId: "treq_1", AgentType: "shell", Directory: h.dir("api")})
	r := h.refusal()
	if r.GetReason() != workerv1.SessionCommandRefused_REASON_UNKNOWN_AGENT || !strings.Contains(r.GetDetail(), "RO_SHELL=off") {
		t.Fatalf("shell with RO_SHELL=off: %v", r)
	}

	on := func(c *session.ManagerConfig) { c.Shell = true }
	h = buildHarnessWith(t, 3, nil, "main", on)
	h.connectMain()
	h.startExtra("treq_2", "shell", h.dir("api"), "tsess_sh")

	adopt := func(h *harness) []pty.SessionInfo {
		return []pty.SessionInfo{{Name: "ro-abcd", Options: map[string]string{slots.OptionAgent: "shell", slots.OptionDir: h.dir("api")}}}
	}
	h = buildHarnessWith(t, 3, adopt, "main")
	h.connectMain()
	if len(h.backends["ro-abcd"]) != 0 {
		t.Fatalf("a shell session was adopted with RO_SHELL=off")
	}
	h = buildHarnessWith(t, 3, adopt, "main", on)
	h.connect(parallel)
	// The main slot and the adopted shell are announced in no set order.
	var names []string
	for range 2 {
		names = append(names, h.announce().GetTmuxName())
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"ro-abcd", "ro-main"}) || len(h.backends["ro-abcd"]) != 1 {
		t.Fatalf("a shell session was not adopted when allowed: announced %v, backends %v", names, h.backends)
	}
}

// Changing a slot's agent ends the old session, starts the new one in the
// same tmux name, and the announce names the session it replaces.
func TestManagerChangesTheAgentInASlot(t *testing.T) {
	h := newHarness(t, 4, nil)
	h.connectMain()
	name := h.startExtra("treq_1", "codex", h.dir("web"), "tsess_web")

	h.start(&workerv1.SessionStart{RequestId: "treq_2", AgentType: "claude-code", TmuxName: name, ReplacesSessionId: "tsess_other"})
	if r := h.refusal(); r.GetReason() != workerv1.SessionCommandRefused_REASON_STALE {
		t.Fatalf("stale replace: %v", r)
	}

	h.start(&workerv1.SessionStart{RequestId: "treq_3", AgentType: "claude-code", TmuxName: name, ReplacesSessionId: "tsess_web"})
	h.exited("tsess_web")
	a := h.announce()
	if a.GetTmuxName() != name || a.GetAgentType() != "claude-code" || a.GetWorkspaceDir() != h.dir("web") ||
		a.GetReplacesSessionId() != "tsess_web" || a.GetStartRequestId() != "treq_3" {
		t.Fatalf("announce after change = %v", a)
	}
	if h.backend(name, 0).Alive(context.Background()) {
		t.Fatal("the old agent's session was not ended")
	}
	h.assign(a, "tsess_web2")

	// A new folder for the main slot is recorded for the next boot.
	h.start(&workerv1.SessionStart{RequestId: "treq_4", AgentType: "codex", TmuxName: "ro-main",
		ReplacesSessionId: "tsess_main", Directory: h.dir("api")})
	h.exited("tsess_main")
	if a := h.announce(); a.GetTmuxName() != "ro-main" || a.GetWorkspaceDir() != h.dir("api") {
		t.Fatalf("main announce after change = %v", a)
	}
	c, err := slots.LoadChoice(h.state)
	if err != nil || c.Agent != "codex" || c.Dir != h.dir("api") || c.EnvAgent != "claude-code" || c.EnvDir != h.dir("main") {
		t.Fatalf("main choice = %+v, %v", c, err)
	}
}

func TestManagerEndsAgents(t *testing.T) {
	h := newHarness(t, 2, nil)
	h.connectMain()
	name := h.startExtra("treq_1", "codex", h.dir("web"), "tsess_web")

	h.end("treq_2", "tsess_nope")
	if r := h.refusal(); r.GetReason() != workerv1.SessionCommandRefused_REASON_STALE {
		t.Fatalf("end of an unknown session: %v", r)
	}
	h.end("treq_3", "tsess_web")
	h.exited("tsess_web")
	if h.backend(name, 0).Alive(context.Background()) {
		t.Fatal("ended agent still runs")
	}

	// Its folder and its place under the limit are free again, and the
	// ended slot can be started again under its name.
	a := h.startAfterEnd(&workerv1.SessionStart{RequestId: "treq_4", AgentType: "codex", TmuxName: name, Directory: h.dir("web")})
	if a.GetTmuxName() != name || a.GetStartRequestId() != "treq_4" {
		t.Fatalf("restart of an ended slot: %v", a)
	}

	// Ending the main slot leaves it empty; it starts again in its folder.
	h.end("treq_5", "tsess_main")
	h.exited("tsess_main")
	a = h.startAfterEnd(&workerv1.SessionStart{RequestId: "treq_6", AgentType: "claude-code", TmuxName: "ro-main"})
	if a.GetTmuxName() != "ro-main" || a.GetWorkspaceDir() != h.dir("main") || a.GetReplacesSessionId() != "tsess_main" {
		t.Fatalf("main restart: %v", a)
	}
}

// An agent that exits by itself leaves its slot to be started again; the
// announce still names the ended session, in case its exit report was lost.
func TestManagerRestartsAnAgentThatExited(t *testing.T) {
	h := newHarness(t, 4, nil)
	h.connectMain()
	h.backend("ro-main", 0).Exit()
	h.exited("tsess_main")

	h.start(&workerv1.SessionStart{RequestId: "treq_1", AgentType: "claude-code", TmuxName: "ro-main"})
	a := h.announce()
	if a.GetReplacesSessionId() != "tsess_main" || a.GetStartRequestId() != "treq_1" {
		t.Fatalf("announce after restart = %v", a)
	}
}

// Without parallel terminals the manager is the single runtime it replaces:
// only the main slot is announced, and SessionStart is not acted on.
func TestManagerWithoutParallelTerminals(t *testing.T) {
	adopt := []pty.SessionInfo{{Name: "ro-abcd", Options: map[string]string{slots.OptionAgent: "codex", slots.OptionDir: "/"}}}
	h := newHarness(t, 4, adopt)
	h.connect([]string{workerws.FeatureTerminalSessions})
	if a := h.announce(); a.GetTmuxName() != "ro-main" {
		t.Fatalf("announce = %v", a)
	}
	h.start(&workerv1.SessionStart{RequestId: "treq_1", AgentType: "codex", Directory: h.dir("web")})
	h.none(func(m *workerv1.WorkerMessage) bool {
		return m.GetSessionAnnounce() != nil || m.GetSessionCommandRefused() != nil || m.GetProjectsReport() != nil
	})
}

// A restarted worker adopts the extra slots tmux still runs, and only those
// it named and recorded.
func TestManagerAdoptsRunningAgents(t *testing.T) {
	adopt := []pty.SessionInfo{
		{Name: "ro-main", Options: map[string]string{slots.OptionAgent: "codex", slots.OptionDir: "/"}},
		{Name: "ro-abcd", Options: map[string]string{slots.OptionAgent: "codex", slots.OptionDir: os.TempDir()}},
		{Name: "ro-efgh", Options: map[string]string{}},
		{Name: "work", Options: map[string]string{slots.OptionAgent: "codex", slots.OptionDir: os.TempDir()}},
		{Name: "ro-ijkl", Options: map[string]string{slots.OptionAgent: "future-agent", slots.OptionDir: os.TempDir()}},
	}
	// A folder that is not UTF-8, left by an older worker: its announce could
	// not be sent, so the slot would count towards the limit unseen (#99).
	if bad := filepath.Join(t.TempDir(), "caf\xe9"); os.Mkdir(bad, 0o755) == nil {
		adopt = append(adopt, pty.SessionInfo{Name: "ro-mnop", Options: map[string]string{slots.OptionAgent: "codex", slots.OptionDir: bad}})
	} else {
		t.Log("this file system refuses a name that is not UTF-8; that case is not covered here")
	}
	h := newHarness(t, 4, adopt)
	h.connect(parallel)
	var names []string
	for range 2 {
		names = append(names, h.announce().GetTmuxName())
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"ro-abcd", "ro-main"}) {
		t.Fatalf("announced %v, want ro-abcd and ro-main", names)
	}
	h.none(func(m *workerv1.WorkerMessage) bool { return m.GetSessionAnnounce() != nil })
}

// A replacement that loses its connection before being assigned still names
// the replaced session on the next connection.
func TestManagerKeepsReplacesUntilAssigned(t *testing.T) {
	h := newHarness(t, 4, nil)
	h.connectMain()
	h.start(&workerv1.SessionStart{RequestId: "treq_1", AgentType: "codex", TmuxName: "ro-main", ReplacesSessionId: "tsess_main"})
	h.announce()
	h.m.Disconnected()
	h.connect(parallel)
	a := h.announce()
	if a.GetReplacesSessionId() != "tsess_main" || a.GetStartRequestId() != "treq_1" {
		t.Fatalf("announce on reconnect = %v", a)
	}
	h.assign(a, "tsess_main2")
	h.m.Disconnected()
	h.connect(parallel)
	if a := h.announce(); a.GetReplacesSessionId() != "" || a.GetStartRequestId() != "" {
		t.Fatalf("announce after assignment still names its origin: %v", a)
	}
}

// The main slot's folder may be given through a symlink (RO_WORKSPACE_DIR,
// or /tmp on macOS); one agent per folder still holds for its target.
func TestManagerComparesResolvedFolders(t *testing.T) {
	h := buildHarness(t, 4, nil, "link-to-main")
	h.connect(parallel)
	if a := h.announce(); a.GetWorkspaceDir() != h.dir("link-to-main") {
		t.Fatalf("main announce = %v; the announce keeps the configured path", a)
	}
	for _, dir := range []string{h.dir("main"), h.dir("main") + "/../main"} {
		h.start(&workerv1.SessionStart{RequestId: "treq_1", AgentType: "codex", Directory: dir})
		if r := h.refusal(); r.GetReason() != workerv1.SessionCommandRefused_REASON_FOLDER_IN_USE {
			t.Fatalf("start in %s, the main folder's target: %v, want FOLDER_IN_USE", dir, r)
		}
	}
}

// A folder through a symlink to a name that is not UTF-8, with a missing
// last part: the file system's error quotes the raw path. The refusal must
// still be sendable, or its frame fails and drops the connection (#99).
func TestManagerRefusalDetailsAreUTF8(t *testing.T) {
	h := newHarness(t, 4, nil)
	target := h.dir("caf\xe9")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Skipf("this file system refuses a name that is not UTF-8: %v", err)
	}
	if err := os.Symlink(target, h.dir("link")); err != nil {
		t.Fatal(err)
	}
	h.connectMain()
	h.start(&workerv1.SessionStart{RequestId: "treq_utf8", AgentType: "codex", Directory: h.dir("link/missing")})
	r := h.refusal()
	if r.GetReason() != workerv1.SessionCommandRefused_REASON_BAD_DIRECTORY {
		t.Fatalf("refusal = %v, want BAD_DIRECTORY", r)
	}
	if !utf8.ValidString(r.GetDetail()) {
		t.Fatalf("detail %q is not UTF-8", r.GetDetail())
	}
	if !strings.Contains(r.GetDetail(), "missing") {
		t.Fatalf("detail %q lost the reason", r.GetDetail())
	}
	if _, err := proto.Marshal(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionCommandRefused{SessionCommandRefused: r}}); err != nil {
		t.Fatalf("the refusal cannot be sent: %v", err)
	}
}

// The main slot's folder and tmux name go into the announce, a protobuf
// string: a name that is not UTF-8 must stop the worker at startup, not
// leave it connected with no terminal (#99).
func TestValidateRefusesNamesThatAreNotUTF8(t *testing.T) {
	ok := session.Config{Agent: "codex", TmuxSession: "ro-main", WorkspaceDir: t.TempDir()}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid config refused: %v", err)
	}
	cases := map[string]session.Config{
		"RO_TMUX_SESSION": {Agent: "codex", TmuxSession: "ro-\xff", WorkspaceDir: ok.WorkspaceDir},
	}
	// The folder exists, so only the UTF-8 check can refuse it.
	if bad := filepath.Join(t.TempDir(), "caf\xe9"); os.Mkdir(bad, 0o755) == nil {
		cases["RO_WORKSPACE_DIR"] = session.Config{Agent: "codex", TmuxSession: "ro-main", WorkspaceDir: bad}
	} else {
		t.Log("this file system refuses a name that is not UTF-8; RO_WORKSPACE_DIR is not covered here")
	}
	for name, cfg := range cases {
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s not UTF-8: Validate = %v, want an error naming it", name, err)
		}
	}
}
