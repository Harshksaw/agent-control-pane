package session

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/agents"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/home"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/projects"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/pty"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/slots"
)

// extraName matches the tmux names of extra slots: "ro-" and four base-32
// characters. The worker adopts running sessions only by this pattern, so it
// never takes over a tmux session someone else named.
var extraName = regexp.MustCompile(`^ro-[a-z2-7]{4}$`)

const nameAlphabet = "abcdefghijklmnopqrstuvwxyz234567"

const (
	// endWait bounds how long a start or end waits for an agent to exit
	// after its tmux session was killed.
	endWait = 10 * time.Second
	// projectsEvery is how often the project list is walked again; it is
	// sent only when it changed.
	projectsEvery = time.Minute
)

// ManagerConfig configures a Manager.
type ManagerConfig struct {
	// Main is the main slot as decided at start (slots.DecideMain). Its
	// history, snapshot and size settings apply to every slot.
	Main Config
	// EnvMain is RO_AGENT in RO_WORKSPACE_DIR: what a browser choice for the
	// main slot overrides, recorded with it in slots.ChoiceFile.
	EnvMain slots.Slot
	// StateDir holds slots.ChoiceFile.
	StateDir string
	// Max is how many slots may run at once, the main one included
	// (RO_MAX_TERMINALS).
	Max int
	// Roots decides the folders agents may start in. Nil allows none, so
	// only the main slot's own folder can be restarted.
	Roots *projects.Roots
	// LookPath finds an agent's program: exec.LookPath in production.
	LookPath func(string) (string, error)
	// Shell allows the plain-shell terminal type (D-073; RO_SHELL=off turns
	// it off). Off, a start asking for it is refused and a surviving shell
	// tmux session is not adopted.
	Shell bool
	// NewBackend builds a slot's backend; nil means tmux, as New does. For
	// tests.
	NewBackend func(Config) Backend
	// List lists the tmux sessions to adopt at start; nil adopts none.
	List func(ctx context.Context) ([]pty.SessionInfo, error)
	// Now is the clock for the choice file; nil means time.Now.
	Now func() time.Time
	// HomeWorker is the absolute path of the running ro-worker binary, which
	// the Home agent runs as its tools' server (`ro-worker mcp`, D-046).
	// Empty, or without Roots, the worker runs no Home slot.
	HomeWorker string
	// HomeStarting, if set, runs before each Home agent starts, and the
	// start fails if it does: the Home socket renews its token there.
	HomeStarting func() error
}

// BriefFile, in the worker's state directory, holds the Home brief for an
// agent that reads it from a file (OpenCode). Written 0600 at each Home start.
const BriefFile = "home-brief.md"

// Manager runs the worker's terminal slots (D-035): the main one, and extra
// ones started from the browser, each a Runtime with one agent in one folder.
// It implements connection.Hooks in place of a single Runtime, routing
// session messages by tmux name or session id, and carries out SessionStart
// and SessionEnd.
//
// Extra slots, SessionStart and SessionEnd exist only on a connection whose
// welcome lists "parallel_terminals". On any other connection the manager
// behaves as a single Runtime: it announces the main slot only, and extra
// slots it adopted keep running in tmux, unannounced.
type Manager struct {
	cfg ManagerConfig
	log *slog.Logger

	ctx    context.Context
	cancel context.CancelFunc
	work   sync.WaitGroup

	// mu guards the fields below. It is taken before a Runtime's own lock,
	// never after.
	mu       sync.Mutex
	slots    map[string]*slot
	features []string
	send     func(*workerv1.WorkerMessage) bool
	parallel bool
	// homeAgent is set on a connection whose welcome lists "home_agent":
	// only there is the Home slot announced or started.
	homeAgent bool
	projects  *workerv1.ProjectsReport
	closed    bool
}

// slot is one tmux name. rt is nil only while a new slot is starting.
type slot struct {
	name  string
	agent string
	// dir is absolute with symlinks resolved, as projects.Roots.Resolve
	// returns, so overlaps compare like with like.
	dir string
	rt  *Runtime
	// busy is set while a start or end runs on this slot.
	busy bool
	// home marks the Home slot (D-046).
	home bool
}

func (s *slot) live() bool { return s.rt != nil && s.rt.Live() }

// NewManager returns a manager, not yet started.
func NewManager(cfg ManagerConfig, log *slog.Logger) *Manager {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Max < 1 {
		cfg.Max = 1
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{cfg: cfg, log: log, ctx: ctx, cancel: cancel, slots: map[string]*slot{}}
}

// Start starts the main slot, then adopts the extra slots tmux still runs
// from before this worker started. An error starting the main slot is
// returned; an extra slot that cannot be adopted is logged and left alone.
func (m *Manager) Start(ctx context.Context) error {
	if m.cfg.Main.TmuxSession == slots.HomeSession {
		return fmt.Errorf("RO_TMUX_SESSION must not be %q, the Home slot's name", slots.HomeSession)
	}
	rt, err := m.newRuntime(m.cfg.Main)
	if err != nil {
		return err
	}
	if err := rt.Start(ctx); err != nil {
		return err
	}
	main := m.cfg.Main
	m.mu.Lock()
	m.slots[main.TmuxSession] = &slot{name: main.TmuxSession, agent: main.Agent, dir: canonicalDir(main.WorkspaceDir), rt: rt}
	m.mu.Unlock()
	m.adopt(ctx)
	if m.cfg.Roots != nil {
		m.work.Add(1)
		go m.watchProjects()
	}
	return nil
}

// adopt starts a runtime for every extra slot tmux runs, so a worker restart
// rejoins every agent.
func (m *Manager) adopt(ctx context.Context) {
	if m.cfg.List == nil {
		return
	}
	infos, err := m.cfg.List(ctx)
	if err != nil {
		m.log.Warn("could not list tmux sessions; running agents in extra slots are not adopted", slog.Any("error", err))
		return
	}
	for _, in := range infos {
		home := in.Name == slots.HomeSession && in.Options[slots.OptionRole] == slots.RoleHome
		if in.Name == m.cfg.Main.TmuxSession || !home && !extraName.MatchString(in.Name) {
			continue
		}
		if home && !m.homeEnabled() {
			m.log.Warn("not adopting the Home tab: this worker runs no Home slot (it needs RO_PROJECTS_DIR and its own path)")
			continue
		}
		agent, dir := in.Options[slots.OptionAgent], in.Options[slots.OptionDir]
		if _, err := agents.Get(agent); err != nil || !utf8.ValidString(dir) || !isDir(dir) || agent == agents.Shell && !m.cfg.Shell {
			m.log.Warn("not adopting a tmux session that records no usable agent and folder",
				slog.String("tmux_session", in.Name), slog.String("agent_type", agent), slog.String("workspace_dir", dir))
			continue
		}
		c := m.slotConfig(in.Name, agent, dir)
		if home {
			c = m.homeConfig(agent, dir)
		}
		rt, err := m.newRuntime(c)
		if err == nil {
			err = rt.Start(ctx)
		}
		if err != nil {
			m.log.Warn("could not adopt a running agent", slog.String("tmux_session", in.Name), slog.Any("error", err))
			continue
		}
		m.mu.Lock()
		m.slots[in.Name] = &slot{name: in.Name, agent: agent, dir: canonicalDir(dir), rt: rt, home: home}
		m.mu.Unlock()
		m.log.Info("adopted a running agent", slog.String("tmux_session", in.Name),
			slog.String("agent_type", agent), slog.String("workspace_dir", dir))
	}
}

// Close detaches from every slot. tmux keeps every agent running.
func (m *Manager) Close() error {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	m.cancel()
	m.work.Wait()
	m.mu.Lock()
	var rts []*Runtime
	for _, s := range m.slots {
		if s.rt != nil {
			rts = append(rts, s.rt)
		}
	}
	m.mu.Unlock()
	for _, rt := range rts {
		_ = rt.Close()
	}
	return nil
}

// Connected implements connection.Hooks.
func (m *Manager) Connected(features []string, send func(*workerv1.WorkerMessage) bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.features, m.send = features, send
	m.parallel = slices.Contains(features, workerws.FeatureParallelTerminals)
	m.homeAgent = m.parallel && slices.Contains(features, workerws.FeatureHomeAgent)
	m.projects = nil
	for _, s := range m.slots {
		if s.rt != nil && m.announces(s) {
			s.rt.Connected(features, send)
		}
	}
	if m.parallel && m.cfg.Roots != nil && !m.closed {
		// Walking folders is disk work; a hook must not block.
		m.work.Add(1)
		go func() {
			defer m.work.Done()
			list, truncated := m.cfg.Roots.List()
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.parallel {
				m.reportProjectsLocked(list, truncated)
			}
		}()
	}
}

// Disconnected implements connection.Hooks.
func (m *Manager) Disconnected() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.features, m.send, m.parallel, m.homeAgent = nil, nil, false, false
	for _, s := range m.slots {
		if s.rt != nil {
			s.rt.Disconnected()
		}
	}
}

// Handle implements connection.Hooks. It never blocks: a start or an end
// runs on its own goroutine.
func (m *Manager) Handle(msg *workerv1.ControlPlaneMessage) {
	switch b := msg.GetBody().(type) {
	case *workerv1.ControlPlaneMessage_SessionAssigned:
		name := b.SessionAssigned.GetTmuxName()
		if name == "" {
			// A control plane without parallel terminals knows one slot.
			name = m.cfg.Main.TmuxSession
		}
		if rt := m.runtime(func(s *slot) bool { return s.name == name }); rt != nil {
			rt.OnAssigned(b.SessionAssigned)
		}
	case *workerv1.ControlPlaneMessage_SessionAttach:
		m.route(b.SessionAttach.GetSessionId(), msg)
	case *workerv1.ControlPlaneMessage_SessionInput:
		m.route(b.SessionInput.GetSessionId(), msg)
	case *workerv1.ControlPlaneMessage_SessionResize:
		m.route(b.SessionResize.GetSessionId(), msg)
	case *workerv1.ControlPlaneMessage_SessionStart:
		m.async(func() { m.start(b.SessionStart) })
	case *workerv1.ControlPlaneMessage_SessionEnd:
		m.async(func() { m.end(b.SessionEnd) })
	}
}

func (m *Manager) route(sessionID string, msg *workerv1.ControlPlaneMessage) {
	if sessionID == "" {
		return
	}
	if rt := m.runtime(func(s *slot) bool { return s.rt.SessionID() == sessionID }); rt != nil {
		rt.Handle(msg)
	}
}

// runtime returns the runtime of the first slot match accepts.
func (m *Manager) runtime(match func(*slot) bool) *Runtime {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.slots {
		if s.rt != nil && match(s) {
			return s.rt
		}
	}
	return nil
}

// async runs f unless the manager is closing or the connection lacks
// parallel terminals, where SessionStart and SessionEnd are not part of the
// protocol.
func (m *Manager) async(f func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || !m.parallel {
		return
	}
	m.work.Add(1)
	go func() {
		defer m.work.Done()
		f()
	}()
}

// start carries out a SessionStart (spec §4.7): check everything first, end
// the slot's session if one runs, start the new one, announce it.
func (m *Manager) start(req *workerv1.SessionStart) {
	log := m.log.With(slog.String("request_id", req.GetRequestId()), slog.String("agent_type", req.GetAgentType()))
	adapter, err := agents.Get(req.GetAgentType())
	if err != nil {
		m.refuse(req.GetRequestId(), workerv1.SessionCommandRefused_REASON_UNKNOWN_AGENT, err.Error())
		return
	}
	if req.GetAgentType() == agents.Shell && !m.cfg.Shell {
		m.refuse(req.GetRequestId(), workerv1.SessionCommandRefused_REASON_UNKNOWN_AGENT,
			"plain shells are turned off on this machine (RO_SHELL=off on the worker)")
		return
	}
	prog, _ := adapter.AgentCommand()
	if _, err := m.cfg.LookPath(prog); err != nil {
		m.refuse(req.GetRequestId(), workerv1.SessionCommandRefused_REASON_NOT_INSTALLED,
			fmt.Sprintf("%s is not installed on this machine (%s was not found on PATH)", req.GetAgentType(), prog))
		return
	}
	home := req.GetRole() == workerv1.SessionRole_SESSION_ROLE_HOME
	if _, ok := adapter.(agents.HomeLauncher); home && !ok {
		m.refuse(req.GetRequestId(), workerv1.SessionCommandRefused_REASON_UNKNOWN_AGENT,
			req.GetAgentType()+" cannot run as the Home agent")
		return
	}

	claim := m.claim
	if home {
		claim = m.claimHome
	}
	s, old, reason, detail := claim(req)
	if reason != workerv1.SessionCommandRefused_REASON_UNSPECIFIED {
		m.refuse(req.GetRequestId(), reason, detail)
		return
	}
	failed := func(detail string) {
		m.mu.Lock()
		s.busy = false
		if s.rt == nil && s.name != m.cfg.Main.TmuxSession {
			delete(m.slots, s.name)
		}
		m.mu.Unlock()
		log.Error("could not start the agent", slog.String("tmux_session", s.name), slog.String("detail", detail))
		m.refuse(req.GetRequestId(), workerv1.SessionCommandRefused_REASON_FAILED, detail)
	}

	var replaced string
	if old != nil {
		replaced = old.SessionID()
		ctx, cancel := context.WithTimeout(m.ctx, endWait)
		err := old.End(ctx)
		cancel()
		if err != nil {
			failed("could not end the running agent: " + err.Error())
			return
		}
		_ = old.Close()
		m.mu.Lock()
		s.rt = nil
		m.mu.Unlock()
	}

	c := m.slotConfig(s.name, req.GetAgentType(), s.dir)
	if home {
		c = m.homeConfig(req.GetAgentType(), s.dir)
		if err := m.writeBrief(c.Home.Brief); err != nil {
			failed(err.Error())
			return
		}
		if m.cfg.HomeStarting != nil {
			if err := m.cfg.HomeStarting(); err != nil {
				failed(err.Error())
				return
			}
		}
	}
	rt, err := m.newRuntime(c)
	if err == nil {
		err = rt.Start(m.ctx)
	}
	if err != nil {
		failed(err.Error())
		return
	}
	rt.setOrigin(replaced, req.GetRequestId())
	if s.name == m.cfg.Main.TmuxSession {
		m.saveMainChoice(req.GetAgentType(), s.dir)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	s.rt, s.agent, s.busy = rt, req.GetAgentType(), false
	if m.closed {
		return // Close detaches it
	}
	if m.send != nil && m.announces(s) {
		rt.Connected(m.features, m.send)
	}
	log.Info("agent started", slog.String("tmux_session", s.name), slog.String("workspace_dir", s.dir),
		slog.String("replaces", replaced))
}

// claim checks a SessionStart against the slots and, if it may go ahead,
// marks its slot busy (creating it for a new slot) and sets its folder. It
// returns the slot's runtime to end, if any.
func (m *Manager) claim(req *workerv1.SessionStart) (s *slot, old *Runtime, reason workerv1.SessionCommandRefused_Reason, detail string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	name := req.GetTmuxName()
	s = m.slots[name]
	switch {
	case name == "" || s == nil && extraName.MatchString(name):
		// A new slot, or one that ended (or did not survive a reboot)
		// started again under its old name.
		if m.running() >= m.cfg.Max {
			return nil, nil, workerv1.SessionCommandRefused_REASON_LIMIT,
				fmt.Sprintf("%d agents are already running on this machine, the most it allows (RO_MAX_TERMINALS)", m.cfg.Max)
		}
		if req.GetDirectory() == "" {
			return nil, nil, workerv1.SessionCommandRefused_REASON_BAD_DIRECTORY, "a new agent needs a folder"
		}
		if name == "" {
			name = m.newNameLocked()
		}
		s = &slot{name: name}
	case s == nil:
		return nil, nil, workerv1.SessionCommandRefused_REASON_STALE, fmt.Sprintf("no terminal slot %q on this worker", name)
	case s.home:
		return nil, nil, workerv1.SessionCommandRefused_REASON_STALE, "that is the Home tab; start it as Home"
	case s.busy:
		return nil, nil, workerv1.SessionCommandRefused_REASON_BUSY, "this agent is already starting or ending"
	default:
		current := ""
		if s.live() {
			current = s.rt.SessionID()
		}
		if current != req.GetReplacesSessionId() {
			return nil, nil, workerv1.SessionCommandRefused_REASON_STALE,
				"the session shown is no longer the one running here; refresh and try again"
		}
		if !s.live() && m.running() >= m.cfg.Max {
			return nil, nil, workerv1.SessionCommandRefused_REASON_LIMIT,
				fmt.Sprintf("%d agents are already running on this machine, the most it allows (RO_MAX_TERMINALS)", m.cfg.Max)
		}
	}

	dir := s.dir
	if req.GetDirectory() != "" {
		if m.cfg.Roots == nil {
			return nil, nil, workerv1.SessionCommandRefused_REASON_BAD_DIRECTORY, "this worker allows no folder choice"
		}
		var err error
		if dir, err = m.cfg.Roots.Resolve(req.GetDirectory()); err != nil {
			return nil, nil, workerv1.SessionCommandRefused_REASON_BAD_DIRECTORY, err.Error()
		}
	}
	for _, o := range m.slots {
		if o != s && (o.live() || o.busy) && !m.exempt(o) && projects.Overlaps(o.dir, dir) {
			return nil, nil, workerv1.SessionCommandRefused_REASON_FOLDER_IN_USE,
				fmt.Sprintf("%s is already running in %s", o.agent, o.dir)
		}
	}
	s.busy, s.dir = true, dir
	m.slots[s.name] = s
	return s, s.rt, workerv1.SessionCommandRefused_REASON_UNSPECIFIED, ""
}

// claimHome is claim for the Home slot (D-046): one per worker, always in
// the projects root, and exempt from one agent per folder in both
// directions. It counts towards the limit like any agent.
func (m *Manager) claimHome(req *workerv1.SessionStart) (s *slot, old *Runtime, reason workerv1.SessionCommandRefused_Reason, detail string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.homeAgent || !m.homeEnabled() {
		return nil, nil, workerv1.SessionCommandRefused_REASON_BAD_DIRECTORY,
			"this worker runs no Home tab: it needs RO_PROJECTS_DIR"
	}
	if name := req.GetTmuxName(); name != "" && name != slots.HomeSession {
		return nil, nil, workerv1.SessionCommandRefused_REASON_STALE, fmt.Sprintf("%q is not the Home tab", name)
	}
	limit := fmt.Sprintf("%d agents are already running on this machine, the most it allows (RO_MAX_TERMINALS)", m.cfg.Max)
	s = m.slots[slots.HomeSession]
	switch {
	case s == nil:
		if m.running() >= m.cfg.Max {
			return nil, nil, workerv1.SessionCommandRefused_REASON_LIMIT, limit
		}
		s = &slot{name: slots.HomeSession, home: true}
	case !s.home:
		// An extra slot an older worker happened to name ro-home.
		return nil, nil, workerv1.SessionCommandRefused_REASON_FOLDER_IN_USE,
			fmt.Sprintf("an extra %s tab named %s is running; end it to start Home", s.agent, slots.HomeSession)
	case s.busy:
		return nil, nil, workerv1.SessionCommandRefused_REASON_BUSY, "the Home tab is already starting or ending"
	default:
		current := ""
		if s.live() {
			current = s.rt.SessionID()
		}
		if req.GetTmuxName() == "" && current != "" {
			return nil, nil, workerv1.SessionCommandRefused_REASON_STALE, "the Home tab is already running"
		}
		if current != req.GetReplacesSessionId() {
			return nil, nil, workerv1.SessionCommandRefused_REASON_STALE,
				"the session shown is no longer the one running here; refresh and try again"
		}
		if !s.live() && m.running() >= m.cfg.Max {
			return nil, nil, workerv1.SessionCommandRefused_REASON_LIMIT, limit
		}
	}
	// The folder is always the root: a directory in the request is ignored.
	s.busy, s.dir = true, canonicalDir(m.cfg.Roots.Root())
	m.slots[s.name] = s
	return s, s.rt, workerv1.SessionCommandRefused_REASON_UNSPECIFIED, ""
}

// exempt reports whether o is left out of the one-agent-per-folder check:
// the Home slot, while it runs in the projects root.
func (m *Manager) exempt(o *slot) bool {
	return o.home && m.cfg.Roots != nil && o.dir == canonicalDir(m.cfg.Roots.Root())
}

// announces reports whether s is announced on the current connection: the
// main slot always, others with parallel terminals, and the Home slot only
// where the welcome lists "home_agent".
func (m *Manager) announces(s *slot) bool {
	switch {
	case s.name == m.cfg.Main.TmuxSession:
		return true
	case s.home:
		return m.homeAgent
	}
	return m.parallel
}

func (m *Manager) homeEnabled() bool { return m.cfg.HomeWorker != "" && m.cfg.Roots != nil }

// homeConfig is the Home slot's settings for agent in dir.
func (m *Manager) homeConfig(agent, dir string) Config {
	c := m.slotConfig(slots.HomeSession, agent, dir)
	state, err := filepath.Abs(m.cfg.StateDir)
	if err != nil {
		state = m.cfg.StateDir // HomeCommand refuses it
	}
	c.Home = &agents.HomeLaunch{
		Worker: m.cfg.HomeWorker, StateDir: state,
		Brief: home.Brief(dir), BriefFile: filepath.Join(state, BriefFile),
	}
	return c
}

// writeBrief writes the brief to BriefFile, 0600, replacing it whole.
func (m *Manager) writeBrief(brief string) error {
	path := filepath.Join(m.cfg.StateDir, BriefFile)
	tmp, err := os.CreateTemp(m.cfg.StateDir, BriefFile+".*")
	if err != nil {
		return fmt.Errorf("write the Home brief: %w", err)
	}
	_, err = tmp.WriteString(brief)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("write the Home brief: %w", err)
	}
	return nil
}

// Agent is one running agent, as the Home agent's list_agents tells it
// (D-046).
type Agent struct {
	// SessionID is "" until the control plane has assigned one.
	SessionID string
	Agent     string
	Dir       string
	// Slot is "main", "extra" or "home".
	Slot       string
	State      workerv1.SessionStatus_State
	LastOutput time.Time
	// Started is when its tmux session was created; zero when tmux cannot
	// say.
	Started time.Time
}

// Agents lists the slots whose agent is running, main first, then by
// folder.
func (m *Manager) Agents(ctx context.Context) []Agent {
	type live struct {
		s  slot
		rt *Runtime
	}
	m.mu.Lock()
	var list []live
	for _, s := range m.slots {
		if s.live() {
			list = append(list, live{*s, s.rt})
		}
	}
	m.mu.Unlock()
	out := make([]Agent, 0, len(list))
	for _, l := range list {
		a := Agent{SessionID: l.rt.SessionID(), Agent: l.s.agent, Dir: l.s.dir, Slot: "extra"}
		switch {
		case l.s.home:
			a.Slot = "home"
		case l.s.name == m.cfg.Main.TmuxSession:
			a.Slot = "main"
		}
		a.State, a.LastOutput = l.rt.Activity()
		if p, err := l.rt.Pane(ctx); err == nil {
			a.Started = p.Created
		}
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b Agent) int {
		if (a.Slot == "main") != (b.Slot == "main") {
			if a.Slot == "main" {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Dir, b.Dir)
	})
	return out
}

// ErrNoHome means no Home agent is running on this worker.
var ErrNoHome = errors.New("the Home tab is not running on this worker")

// Home returns the running Home slot's session id ("" before the control
// plane assigns one) and the process in its pane, which every process of
// the Home agent descends from. It answers whether or not the connection
// lists "home_agent": the Home tools that read the worker work offline.
func (m *Manager) Home(ctx context.Context) (sessionID string, pane pty.Pane, err error) {
	rt := m.runtime(func(s *slot) bool { return s.home && s.rt.Live() })
	if rt == nil {
		return "", pty.Pane{}, ErrNoHome
	}
	if pane, err = rt.Pane(ctx); err != nil {
		return "", pty.Pane{}, err
	}
	return rt.SessionID(), pane, nil
}

// running counts slots with a live agent or a start in progress.
func (m *Manager) running() int {
	n := 0
	for _, s := range m.slots {
		if s.live() || s.busy {
			n++
		}
	}
	return n
}

func (m *Manager) newNameLocked() string {
	b := make([]byte, 4)
	for {
		_, _ = rand.Read(b)
		name := []byte("ro-")
		for _, c := range b {
			name = append(name, nameAlphabet[int(c)%len(nameAlphabet)])
		}
		// "ro-home" fits the pattern, and is the Home slot's.
		if _, taken := m.slots[string(name)]; !taken && string(name) != slots.HomeSession {
			return string(name)
		}
	}
}

// end carries out a SessionEnd. An extra slot is removed once its agent has
// exited; the main slot stays, empty, to be started again.
func (m *Manager) end(req *workerv1.SessionEnd) {
	m.mu.Lock()
	var s *slot
	for _, c := range m.slots {
		if c.live() && c.rt.SessionID() == req.GetSessionId() {
			s = c
		}
	}
	switch {
	case s == nil:
		m.mu.Unlock()
		m.refuse(req.GetRequestId(), workerv1.SessionCommandRefused_REASON_STALE, "that agent is not running")
		return
	case s.busy:
		m.mu.Unlock()
		m.refuse(req.GetRequestId(), workerv1.SessionCommandRefused_REASON_BUSY, "this agent is already starting or ending")
		return
	}
	s.busy = true
	rt := s.rt
	m.mu.Unlock()

	ctx, cancel := context.WithTimeout(m.ctx, endWait)
	err := rt.End(ctx)
	cancel()
	m.mu.Lock()
	defer m.mu.Unlock()
	s.busy = false
	if err != nil {
		m.log.Error("could not end an agent", slog.String("tmux_session", s.name), slog.Any("error", err))
		m.refuseLocked(req.GetRequestId(), workerv1.SessionCommandRefused_REASON_FAILED, err.Error())
		return
	}
	_ = rt.Close()
	if s.name != m.cfg.Main.TmuxSession {
		delete(m.slots, s.name)
	}
	m.log.Info("agent ended", slog.String("tmux_session", s.name),
		slog.String(logging.TerminalSessionID, req.GetSessionId()), slog.String("request_id", req.GetRequestId()))
}

func (m *Manager) refuse(requestID string, reason workerv1.SessionCommandRefused_Reason, detail string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.refuseLocked(requestID, reason, detail)
}

func (m *Manager) refuseLocked(requestID string, reason workerv1.SessionCommandRefused_Reason, detail string) {
	// The detail is a protobuf string, which must be UTF-8, and errors from
	// the file system can quote a path that is not (#99).
	detail = strings.ToValidUTF8(detail, "\uFFFD")
	m.log.Info("terminal command refused", slog.String("request_id", requestID),
		slog.String("reason", reason.String()), slog.String("detail", detail))
	if m.send == nil {
		return // the request expires on the control plane
	}
	m.send(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionCommandRefused{
		SessionCommandRefused: &workerv1.SessionCommandRefused{RequestId: requestID, Reason: reason, Detail: detail},
	}})
}

// saveMainChoice records the browser's choice for the main slot, so it
// survives a reboot (spec §4.4).
func (m *Manager) saveMainChoice(agent, dir string) {
	err := slots.SaveChoice(m.cfg.StateDir, slots.Choice{
		Agent: agent, Dir: dir, SetAt: m.cfg.Now().UTC(),
		EnvAgent: m.cfg.EnvMain.Agent, EnvDir: m.cfg.EnvMain.Dir,
	})
	if err != nil {
		m.log.Warn("could not record the main slot's agent; a reboot starts RO_AGENT again", slog.Any("error", err))
	}
}

// watchProjects walks the projects root every projectsEvery and sends the
// list when it changed.
func (m *Manager) watchProjects() {
	defer m.work.Done()
	t := time.NewTicker(projectsEvery)
	defer t.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-t.C:
		}
		list, truncated := m.cfg.Roots.List()
		m.mu.Lock()
		if m.parallel {
			m.reportProjectsLocked(list, truncated)
		}
		m.mu.Unlock()
	}
}

// reportProjectsLocked sends the list unless the connection already has it.
func (m *Manager) reportProjectsLocked(list []projects.Project, truncated bool) {
	r := &workerv1.ProjectsReport{Root: m.cfg.Roots.Root(), Truncated: truncated}
	for _, p := range list {
		r.Projects = append(r.Projects, &workerv1.ProjectsReport_Project{Path: p.Path, Git: p.Git})
	}
	if m.send == nil || proto.Equal(r, m.projects) {
		return
	}
	if m.send(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ProjectsReport{ProjectsReport: r}}) {
		m.projects = r
	}
}

// slotConfig is the main slot's settings for another agent and folder.
func (m *Manager) slotConfig(name, agent, dir string) Config {
	c := m.cfg.Main
	c.TmuxSession, c.Agent, c.WorkspaceDir, c.Record = name, agent, dir, true
	return c
}

func (m *Manager) newRuntime(c Config) (*Runtime, error) {
	if c.Home != nil {
		// On every backend, so tests see a Home command New would refuse.
		if _, _, _, err := c.command(); err != nil {
			return nil, err
		}
	}
	if m.cfg.NewBackend != nil {
		return NewWithBackend(c, m.log, m.cfg.NewBackend(c)), nil
	}
	return New(c, m.log)
}

// canonicalDir is dir made absolute with its symlinks resolved, or as far
// as that succeeds.
func canonicalDir(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return dir
	}
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		return r
	}
	return abs
}

func isDir(dir string) bool {
	fi, err := os.Stat(dir)
	return dir != "" && err == nil && fi.IsDir()
}
