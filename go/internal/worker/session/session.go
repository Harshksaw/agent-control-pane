// Package session is the worker's terminal session runtime: it runs the agent
// inside tmux behind a pty, streams what the pty prints to the control plane,
// answers a viewer's attach with tmux scrollback, and applies input and
// resizes.
//
// The runtime is created once by the daemon and outlives every connection. It
// implements connection.Hooks: a reconnect never restarts the pty, only the
// runtime's send function and session id change. While the worker is offline,
// or before SessionAssigned arrives, the pump keeps reading the pty and drops
// what it reads. No viewer can be attached then, and tmux keeps the
// scrollback (D-013).
//
// Bytes are never parsed. Output goes out exactly as the pty printed it, and
// input goes to the pty exactly as it arrived.
package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/agents"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/pty"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/slots"
)

// ErrAgentMismatch is logged when the control plane refuses the announce
// because the live session under this tmux name runs a different agent. The
// worker then streams nothing until RO_AGENT is restored or the old session
// ends.
var ErrAgentMismatch = errors.New("control plane refused the session: it runs a different agent")

// maxChunk keeps one output or snapshot payload inside workerws.MaxFrameBytes
// (64 KiB) with room for protobuf overhead.
const maxChunk = 32 << 10

// maxHeld bounds the live output held back while a snapshot is sent. Past it,
// chunks are dropped like any other backpressure: seq still advances, so the
// viewer sees the gap and re-attaches.
const maxHeld = 256

// inputQueue bounds keystroke batches waiting for the pty. Handle must not
// block, and a pty write can block while the agent is not reading.
const inputQueue = 256

const (
	// statusEvery is how often a running session reports its last output
	// time, and only when it changed.
	statusEvery = 2 * time.Second
	// killAfter is how long Close waits for the client to exit on SIGHUP
	// before killing it.
	killAfter = 3 * time.Second
	// drainWait is how long, after the client exits, the pump may keep
	// reading what it printed last.
	drainWait = time.Second
	// reattachDelay spaces out re-attaching after the tmux client was
	// detached from a session that is still running.
	reattachDelay = time.Second
	// snapshotRetry is the pause between attempts to queue a snapshot frame
	// while the outbound queue is full.
	snapshotRetry = 5 * time.Millisecond
)

// Config configures the runtime. See .env.example for the matching RO_
// variables.
type Config struct {
	// Agent is the adapter name (RO_AGENT), e.g. "claude-code".
	Agent string
	// TmuxSession is the tmux session the agent runs in (RO_TMUX_SESSION).
	TmuxSession string
	// WorkspaceDir is the directory the agent runs in (RO_WORKSPACE_DIR).
	WorkspaceDir string
	// HistoryLimit is the scrollback tmux keeps, in lines, for a session this
	// runtime creates (RO_TMUX_HISTORY_LIMIT). Zero keeps tmux's default.
	HistoryLimit int
	// SnapshotLines is how much scrollback an attaching viewer receives
	// (RO_SNAPSHOT_LINES).
	SnapshotLines int
	// Cols and Rows are the terminal size until a viewer sets one.
	Cols, Rows uint16
	// Record sets the agent and folder on the tmux session as user options
	// (slots.OptionAgent, slots.OptionDir), so a later worker announces what
	// runs (D-035). Off only for a running session that recorded nothing,
	// whose agent the worker cannot know.
	Record bool
	// Home makes this the Home slot (D-046): the agent starts with the Home
	// tools and brief, the session records slots.OptionRole, and the
	// announce carries SESSION_ROLE_HOME. Nil for main and extra slots.
	Home *agents.HomeLaunch
}

// Terminal is one client attached to the session: in production a pty whose
// child is a tmux client. *pty.Session implements it.
type Terminal interface {
	io.Reader
	io.Writer
	Resize(cols, rows uint16) error
	// Wait blocks until the child exits and reaps it. The runtime calls it
	// exactly once per Terminal.
	Wait() error
	// Hangup asks the child to detach and exit, as a closing terminal would.
	Hangup() error
	// Kill ends a child that ignored Hangup.
	Kill() error
	Close() error
}

// Backend is where the session lives. The production backend is tmux behind
// a pty (see New); tests and the end-to-end suite supply a fake.
type Backend interface {
	// Start attaches a new client to the session, creating the session if it
	// does not exist, sized cols x rows.
	Start(ctx context.Context, cols, rows uint16) (Terminal, error)
	// Capture returns up to lines of scrollback, escape sequences included.
	Capture(ctx context.Context, lines int) ([]byte, error)
	// Alive reports whether the session still exists after a client ended.
	// True means the client was detached and the agent is still running.
	Alive(ctx context.Context) bool
	// Kill ends the session and its agent (tmux kill-session: the agent gets
	// SIGHUP). A session that is already gone is not an error.
	Kill(ctx context.Context) error
}

// Runtime runs one terminal session. Create it with New, then Start it once,
// pass it to connection.Config.Session, and Close it at shutdown.
type Runtime struct {
	cfg     Config
	log     *slog.Logger
	backend Backend
	now     func() time.Time

	killAfter time.Duration

	// ctx lives from New until Close. Attach captures, the status ticker,
	// the input writer and re-attaching all end with it.
	ctx    context.Context
	cancel context.CancelFunc

	input chan []byte

	mu sync.Mutex
	// send and sessionID belong to the current connection. gen changes on
	// every Connected and Disconnected, so work started for one connection
	// can tell that it has gone.
	send      func(*workerv1.WorkerMessage) bool
	sessionID string
	gen       uint64
	// seq numbers every output chunk produced, sent or not.
	seq        uint64
	lastOutput time.Time
	// needReport asks for a status at the next chance: set on assignment
	// and state changes. lastReported is the lastOutput the latest status
	// carried, so the ticker reports only when output has moved.
	needReport   bool
	lastReported time.Time
	state        workerv1.SessionStatus_State
	exitReported bool
	toldNoFeat   bool
	// ending is set by End: the next client exit is the agent's, even if a
	// new session with the same tmux name already exists.
	ending bool
	// replaces and startRequest go in every announce until an assignment
	// confirms them (D-035).
	replaces     string
	startRequest string
	// attaching counts attaches in progress. While it is above zero, live
	// output is held so it follows the snapshot instead of racing it.
	attaching int
	held      []*workerv1.SessionOutput
	cols      uint16
	rows      uint16
	term      Terminal
	started   bool

	dropped atomic.Uint64

	// lifeMu makes Start and Close exclusive, so Close cannot miss a client
	// that Start is still launching.
	lifeMu   sync.Mutex
	closed   bool
	attaches sync.WaitGroup
	runDone  chan struct{}
}

// New validates cfg and returns a runtime, not yet started, that runs the
// configured agent inside tmux. An unknown adapter name is an error, so the
// worker refuses to start rather than announce an agent it cannot run.
func New(cfg Config, log *slog.Logger) (*Runtime, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	prog, args, env, err := cfg.command()
	if err != nil {
		return nil, err
	}
	b := &TmuxBackend{
		Tmux: pty.Tmux{Session: cfg.TmuxSession, HistoryLimit: cfg.HistoryLimit, Env: env},
		Dir:  cfg.WorkspaceDir, Prog: prog, Args: args, Log: log,
	}
	if cfg.Record {
		b.Options = []pty.UserOption{
			{Name: slots.OptionAgent, Value: cfg.Agent},
			{Name: slots.OptionDir, Value: cfg.WorkspaceDir},
		}
		if cfg.Home != nil {
			b.Options = append(b.Options, pty.UserOption{Name: slots.OptionRole, Value: slots.RoleHome})
		}
	}
	return NewWithBackend(cfg, log, b), nil
}

// Validate reports a configuration New would refuse: an unknown adapter, no
// tmux name, a missing workspace, a name or folder that is not UTF-8 (the
// announce could not carry it), or negative sizes.
func (cfg Config) Validate() error {
	if _, err := agents.Get(cfg.Agent); err != nil {
		return fmt.Errorf("RO_AGENT: %w", err)
	}
	if cfg.TmuxSession == "" {
		return errors.New("RO_TMUX_SESSION must not be empty")
	}
	if !utf8.ValidString(cfg.TmuxSession) {
		return fmt.Errorf("RO_TMUX_SESSION %q is not UTF-8", cfg.TmuxSession)
	}
	if cfg.WorkspaceDir == "" {
		return errors.New("RO_WORKSPACE_DIR is required: the directory the agent runs in")
	}
	if !utf8.ValidString(cfg.WorkspaceDir) {
		return fmt.Errorf("RO_WORKSPACE_DIR %q is not UTF-8: rename the folder or choose another", cfg.WorkspaceDir)
	}
	if fi, err := os.Stat(cfg.WorkspaceDir); err != nil || !fi.IsDir() {
		return fmt.Errorf("RO_WORKSPACE_DIR %q is not a directory", cfg.WorkspaceDir)
	}
	if cfg.HistoryLimit < 0 || cfg.SnapshotLines < 0 {
		return errors.New("RO_TMUX_HISTORY_LIMIT and RO_SNAPSHOT_LINES must not be negative")
	}
	if cfg.Home != nil {
		if _, _, _, err := cfg.command(); err != nil {
			return err
		}
	}
	return nil
}

// command is what the slot's tmux session runs: the adapter's program, or
// for the Home slot its Home command (D-046).
func (cfg Config) command() (prog string, args, env []string, err error) {
	adapter, err := agents.Get(cfg.Agent)
	if err != nil {
		return "", nil, nil, err
	}
	if cfg.Home == nil {
		prog, args = adapter.AgentCommand()
		return prog, args, nil, nil
	}
	launcher, ok := adapter.(agents.HomeLauncher)
	if !ok {
		return "", nil, nil, fmt.Errorf("%s cannot run as the Home agent", cfg.Agent)
	}
	if prog, args, env, err = launcher.HomeCommand(*cfg.Home); err != nil {
		return "", nil, nil, err
	}
	if !pty.CommandSafe(args) || !pty.CommandSafe(env) {
		return "", nil, nil, errors.New("the Home command has an argument ending in \";\", which tmux would cut")
	}
	return prog, args, env, nil
}

// NewWithBackend returns a runtime on any backend. cfg is used as given: the
// adapter name and tmux name are only reported in the announce.
func NewWithBackend(cfg Config, log *slog.Logger, b Backend) *Runtime {
	if cfg.Cols == 0 || cfg.Rows == 0 {
		cfg.Cols, cfg.Rows = 80, 24
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Runtime{
		cfg: cfg, log: log.With(slog.String("tmux_session", cfg.TmuxSession), slog.String("agent_type", cfg.Agent)),
		backend: b, now: time.Now,
		killAfter: killAfter, ctx: ctx, cancel: cancel,
		input: make(chan []byte, inputQueue),
		state: workerv1.SessionStatus_STATE_STARTING,
		cols:  cfg.Cols, rows: cfg.Rows,
		runDone: make(chan struct{}),
	}
}

// TmuxBackend runs Prog inside the tmux session, attached through a pty.
type TmuxBackend struct {
	Tmux pty.Tmux
	Dir  string
	Prog string
	Args []string
	// Options are set on the session each time a client starts.
	Options []pty.UserOption
	Log     *slog.Logger
}

// Start checks for tmux, then attaches a pty client with new-session -A and
// hides the status bar.
func (b *TmuxBackend) Start(ctx context.Context, cols, rows uint16) (Terminal, error) {
	if err := b.Tmux.Available(); err != nil {
		return nil, err
	}
	if b.Tmux.Exists(ctx) && b.Log != nil {
		// -A attaches to it. history-limit applies only to windows created
		// after it is set, so this session keeps its own.
		b.Log.Info("joining the existing tmux session; it keeps the history limit it was created with",
			slog.String("tmux_session", b.Tmux.Session), slog.Int("history_limit", b.Tmux.HistoryLimit))
	}
	tm := b.Tmux
	tm.ViewerFeatures = tm.SupportsViewerFeatures(ctx)
	prog, args := tm.NewSessionArgs(b.Dir, b.Prog, b.Args, b.Options...)
	// Not bound to ctx: exec would SIGKILL the client when ctx ends. The
	// runtime hangs it up instead, which lets tmux detach it cleanly.
	s, err := pty.Start(context.Background(), pty.Spec{Prog: prog, Args: args, Dir: b.Dir, Cols: cols, Rows: rows})
	if err != nil {
		return nil, fmt.Errorf("start tmux client: %w", err)
	}
	// Not fatal: a visible status bar costs a row, nothing more.
	if err := b.Tmux.StatusOff(ctx); err != nil && b.Log != nil {
		b.Log.Warn("could not hide the tmux status bar", slog.Any("error", err))
	}
	return s, nil
}

// Capture returns the pane's scrollback.
func (b *TmuxBackend) Capture(ctx context.Context, lines int) ([]byte, error) {
	return b.Tmux.Capture(ctx, lines)
}

// Alive reports whether the tmux session still exists.
func (b *TmuxBackend) Alive(ctx context.Context) bool { return b.Tmux.Exists(ctx) }

// Kill ends the tmux session.
func (b *TmuxBackend) Kill(ctx context.Context) error { return b.Tmux.Kill(ctx) }

// Pane names the process tmux runs in the session's pane (PaneBackend).
func (b *TmuxBackend) Pane(ctx context.Context) (pty.Pane, error) { return b.Tmux.Pane(ctx) }

// PaneBackend is a Backend that can name the process running in its pane:
// tmux can, a test's fake may.
type PaneBackend interface {
	Pane(ctx context.Context) (pty.Pane, error)
}

// ErrNoPane means the backend cannot name the process in its pane.
var ErrNoPane = errors.New("this terminal cannot name the process in its pane")

// Start attaches to the session (creating it if needed) and starts
// streaming. Call it once, before connection.Run. ctx bounds startup only;
// the session runs until Close.
func (r *Runtime) Start(ctx context.Context) error {
	r.lifeMu.Lock()
	defer r.lifeMu.Unlock()
	r.mu.Lock()
	again := r.started
	r.mu.Unlock()
	if again || r.closed {
		return errors.New("session runtime: Start called twice or after Close")
	}
	t, err := r.startClient(ctx)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.started = true
	r.state = workerv1.SessionStatus_STATE_RUNNING
	r.needReport = true
	r.reportLocked()
	r.mu.Unlock()

	go r.writeInput()
	go r.reportStatus()
	go r.run(t)
	return nil
}

// startClient starts one client and makes it current.
func (r *Runtime) startClient(ctx context.Context) (Terminal, error) {
	r.mu.Lock()
	cols, rows := r.cols, r.rows
	r.mu.Unlock()
	t, err := r.backend.Start(ctx, cols, rows)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.term = t
	closing := r.ctx.Err() != nil
	r.mu.Unlock()
	if closing {
		// Close ran while this client was starting and saw the old one.
		_ = t.Hangup()
	}
	return t, nil
}

// run serves pty clients until the agent exits or Close is called. A client
// that ends while the tmux session still exists was detached (for example by
// "tmux attach -d" over SSH), so a new client is attached.
func (r *Runtime) run(t Terminal) {
	defer close(r.runDone)
	for {
		waitErr := r.serve(t)
		if r.ctx.Err() != nil {
			return
		}
		if r.isEnding() || !r.backend.Alive(r.ctx) {
			r.exited(waitErr)
			return
		}
		r.log.Warn("tmux client was detached; attaching again", slog.Any("client_exit", waitErr))
		for {
			select {
			case <-r.ctx.Done():
				return
			case <-time.After(reattachDelay):
			}
			if r.isEnding() || !r.backend.Alive(r.ctx) {
				if r.ctx.Err() == nil {
					r.exited(waitErr)
				}
				return
			}
			next, err := r.startClient(r.ctx)
			if err == nil {
				t = next
				break
			}
			r.log.Error("could not attach to the tmux session", slog.Any("error", err))
		}
	}
}

// serve pumps one client's output and reaps it. Wait runs exactly once for
// every client started, whichever way the client ends, so none is left a
// zombie.
func (r *Runtime) serve(t Terminal) error {
	pumped := make(chan struct{})
	go func() {
		defer close(pumped)
		r.pump(t)
	}()
	waitErr := t.Wait()
	// The pump normally sees EOF as the client exits. If a grandchild still
	// holds the terminal it would not, so it gets a bounded drain.
	select {
	case <-pumped:
	case <-time.After(drainWait):
	}
	_ = t.Close()
	return waitErr
}

// pump reads the pty until it fails and publishes what it reads. It must
// never block on the outbound queue: a slow viewer would otherwise fill the
// pty buffer and freeze the agent. Dropping is safe because tmux still holds
// the scrollback.
func (r *Runtime) pump(t Terminal) {
	buf := make([]byte, maxChunk)
	for {
		n, err := t.Read(buf)
		if n > 0 {
			r.publish(slices.Clone(buf[:n]))
		}
		if err != nil {
			return // EIO or EOF: the client exited
		}
	}
}

// publish numbers one chunk and sends it, holds it behind a snapshot, or
// drops it. It sends under r.mu so held output and new output cannot
// reorder; send never blocks, so holding the lock is cheap.
func (r *Runtime) publish(chunk []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	r.lastOutput = r.now()
	if r.send == nil || r.sessionID == "" {
		return // offline or unassigned; tmux keeps the bytes
	}
	out := &workerv1.SessionOutput{SessionId: r.sessionID, Seq: r.seq, Data: chunk}
	if r.attaching > 0 {
		if len(r.held) < maxHeld {
			r.held = append(r.held, out)
		} else {
			r.dropped.Add(1)
		}
		return
	}
	r.sendOutputLocked(out)
}

func (r *Runtime) sendOutputLocked(out *workerv1.SessionOutput) {
	if !r.send(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionOutput{SessionOutput: out}}) {
		r.dropped.Add(1) // seq already advanced; the gap is the signal
	}
}

// exited records that the agent is gone and reports it.
func (r *Runtime) exited(waitErr error) {
	r.mu.Lock()
	r.state = workerv1.SessionStatus_STATE_EXITED
	r.needReport = true
	r.reportLocked()
	id := r.sessionID
	r.mu.Unlock()
	r.log.Info("agent exited", slog.String(logging.TerminalSessionID, id), slog.Any("client_exit", waitErr))
}

// End kills the session, so the agent exits, and waits until the runtime has
// recorded the exit, or ctx ends. The exit is reported to the control plane
// like any other. Call Close afterwards. Ending a runtime whose agent has
// already exited only makes sure its tmux session is gone.
func (r *Runtime) End(ctx context.Context) error {
	r.mu.Lock()
	r.ending = true
	started := r.started
	r.mu.Unlock()
	if err := r.backend.Kill(ctx); err != nil {
		r.mu.Lock()
		r.ending = false
		r.mu.Unlock()
		return err
	}
	if !started {
		return nil
	}
	select {
	case <-r.runDone:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("waiting for the agent to exit: %w", ctx.Err())
	}
}

func (r *Runtime) isEnding() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ending
}

// SessionID is the id the control plane assigned, or "" before assignment
// and while offline.
func (r *Runtime) SessionID() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sessionID
}

// Live reports whether the agent is running: started, and its exit not yet
// seen.
func (r *Runtime) Live() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.started && r.state != workerv1.SessionStatus_STATE_EXITED
}

// Pane names the process running in the slot's pane, and when its session
// was created.
func (r *Runtime) Pane(ctx context.Context) (pty.Pane, error) {
	if b, ok := r.backend.(PaneBackend); ok {
		return b.Pane(ctx)
	}
	return pty.Pane{}, ErrNoPane
}

// Activity is the agent's state and when it last wrote to its terminal
// (zero before it has).
func (r *Runtime) Activity() (workerv1.SessionStatus_State, time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state, r.lastOutput
}

func (cfg Config) role() workerv1.SessionRole {
	if cfg.Home != nil {
		return workerv1.SessionRole_SESSION_ROLE_HOME
	}
	return workerv1.SessionRole_SESSION_ROLE_UNSPECIFIED
}

// Slot is the agent and folder this runtime runs.
func (r *Runtime) Slot() slots.Slot {
	return slots.Slot{Agent: r.cfg.Agent, Dir: r.cfg.WorkspaceDir}
}

// setOrigin records the session this one replaces and the request that
// started it, for the announce.
func (r *Runtime) setOrigin(replaces, startRequest string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.replaces, r.startRequest = replaces, startRequest
}

// Close detaches from the tmux session and reaps the client. The tmux server,
// and with it the agent and its scrollback, keeps running. Close is safe to
// call more than once and before Start.
func (r *Runtime) Close() error {
	r.lifeMu.Lock()
	defer r.lifeMu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	// Cancel under mu, so Handle cannot start an attach after attaches.Wait.
	r.mu.Lock()
	r.cancel()
	t, started := r.term, r.started
	r.mu.Unlock()
	if started {
		_ = t.Hangup()
		select {
		case <-r.runDone:
		case <-time.After(r.killAfter):
			r.log.Warn("terminal client ignored SIGHUP; killing it")
			r.mu.Lock()
			t = r.term
			r.mu.Unlock()
			_ = t.Kill()
			<-r.runDone
		}
	}
	r.attaches.Wait()
	if n := r.dropped.Load(); n > 0 {
		r.log.Info("terminal output chunks dropped under backpressure", slog.Uint64("count", n))
	}
	return nil
}

// Connected implements connection.Hooks. It adopts the connection's queue
// and, if the control plane supports terminal sessions, announces this one.
func (r *Runtime) Connected(features []string, send func(*workerv1.WorkerMessage) bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gen++
	r.send, r.sessionID = send, ""
	if !slices.Contains(features, workerws.FeatureTerminalSessions) {
		if !r.toldNoFeat {
			r.toldNoFeat = true
			r.log.Warn("control plane does not support terminal sessions; not streaming")
		}
		return
	}
	if r.exitReported {
		// The control plane has ended this session. Announcing again would
		// create a new row for an agent that is gone.
		return
	}
	if send == nil {
		return
	}
	if !send(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionAnnounce{SessionAnnounce: &workerv1.SessionAnnounce{
		TmuxName: r.cfg.TmuxSession, WorkspaceDir: r.cfg.WorkspaceDir, AgentType: r.cfg.Agent,
		ReplacesSessionId: r.replaces, StartRequestId: r.startRequest, Role: r.cfg.role(),
	}}}) {
		r.log.Warn("control queue full; session announce not sent")
	}
}

// Disconnected implements connection.Hooks. Output held for an attach in
// progress is dropped: the viewer that asked re-attaches on the next
// connection and gets it in its snapshot.
func (r *Runtime) Disconnected() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gen++
	r.send, r.sessionID = nil, ""
	r.dropped.Add(uint64(len(r.held)))
	r.held = nil
}

// Handle implements connection.Hooks. It never blocks: attach work runs on
// its own goroutine and input is queued for the pty writer.
func (r *Runtime) Handle(msg *workerv1.ControlPlaneMessage) {
	switch b := msg.GetBody().(type) {
	case *workerv1.ControlPlaneMessage_SessionAssigned:
		r.OnAssigned(b.SessionAssigned)
	case *workerv1.ControlPlaneMessage_SessionAttach:
		r.mu.Lock()
		if r.ctx.Err() != nil {
			r.mu.Unlock()
			return // closing
		}
		r.attaches.Add(1)
		r.mu.Unlock()
		go func() {
			defer r.attaches.Done()
			r.OnAttach(r.ctx, b.SessionAttach)
		}()
	case *workerv1.ControlPlaneMessage_SessionInput:
		r.OnInput(b.SessionInput)
	case *workerv1.ControlPlaneMessage_SessionResize:
		r.OnResize(b.SessionResize)
	}
}

// OnAssigned takes the session id from the control plane's reply to the
// announce, or logs why it was refused.
func (r *Runtime) OnAssigned(m *workerv1.SessionAssigned) {
	if ref := m.GetRefusal(); ref != workerv1.SessionAssigned_REFUSAL_UNSPECIFIED {
		err := ErrAgentMismatch
		if ref != workerv1.SessionAssigned_REFUSAL_AGENT_MISMATCH {
			err = fmt.Errorf("control plane refused the session: %s", ref)
		}
		r.log.Error("terminal session refused; not streaming", slog.Any("error", err), slog.String("detail", m.GetDetail()))
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sessionID = m.GetSessionId()
	r.replaces, r.startRequest = "", ""
	r.log.Info("terminal session assigned", slog.String(logging.TerminalSessionID, r.sessionID))
	// Tell the control plane the current state now, not at the next tick.
	r.needReport = true
	r.reportLocked()
}

// OnAttach replies to one viewer with scrollback, then resumes streaming.
// Live output is held BEFORE capture-pane runs, so no bytes fall into the gap
// between capturing and streaming. Overlap at the seam is harmless.
func (r *Runtime) OnAttach(ctx context.Context, a *workerv1.SessionAttach) {
	r.mu.Lock()
	if r.sessionID == "" || a.GetSessionId() != r.sessionID {
		r.mu.Unlock()
		return
	}
	gen, id := r.gen, r.sessionID
	r.attaching++
	r.mu.Unlock()
	defer r.endAttach()

	if a.GetCols() > 0 && a.GetRows() > 0 {
		r.resize(a.GetCols(), a.GetRows())
	}
	data, err := r.backend.Capture(ctx, r.cfg.SnapshotLines)
	if err != nil {
		r.log.Warn("capture-pane failed; sending an empty snapshot", slog.Any("error", err))
		data = nil
	}
	r.emitSnapshot(ctx, gen, id, a.GetViewerId(), data)
}

// endAttach releases held output once no attach is in progress.
func (r *Runtime) endAttach() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attaching--
	if r.attaching > 0 {
		return
	}
	held := r.held
	r.held = nil
	for _, out := range held {
		if r.send == nil || out.SessionId != r.sessionID {
			r.dropped.Add(1) // offline, or not yet assigned again
			continue
		}
		r.sendOutputLocked(out)
	}
}

// emitSnapshot sends data to one viewer in maxChunk frames numbered from 0,
// with Final on the last; empty data is one empty final frame. A viewer
// renders only after Final, so a frame is never dropped: a full queue is
// retried until it drains, the connection changes, or ctx ends. Live output
// is held meanwhile, so waiting here does not stall the agent.
func (r *Runtime) emitSnapshot(ctx context.Context, gen uint64, sessionID, viewerID string, data []byte) {
	var seq uint64
	for {
		n := min(len(data), maxChunk)
		msg := &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionSnapshot{SessionSnapshot: &workerv1.SessionSnapshot{
			SessionId: sessionID, ViewerId: viewerID, Seq: seq, Data: data[:n], Final: n == len(data),
		}}}
		for {
			queued, current := r.trySend(gen, msg)
			if queued {
				break
			}
			if !current || ctx.Err() != nil {
				return // the connection that asked has gone; its viewer re-attaches
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(snapshotRetry):
			}
		}
		data = data[n:]
		if len(data) == 0 {
			return
		}
		seq++
	}
}

// trySend queues msg if connection gen is still current.
func (r *Runtime) trySend(gen uint64, msg *workerv1.WorkerMessage) (queued, current bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.gen != gen || r.send == nil {
		return false, false
	}
	return r.send(msg), true
}

// OnInput queues bytes for the pty, unchanged. Input for another session is
// ignored.
func (r *Runtime) OnInput(m *workerv1.SessionInput) {
	if !r.isCurrent(m.GetSessionId()) || len(m.GetData()) == 0 {
		return
	}
	select {
	case r.input <- m.GetData():
	default:
		// The agent has not read its input for inputQueue batches. Blocking
		// here would stall the connection, heartbeats included.
		r.log.Warn("terminal input queue full; input dropped", slog.Int("bytes", len(m.GetData())))
	}
}

// OnResize sets the terminal size. tmux follows it.
func (r *Runtime) OnResize(m *workerv1.SessionResize) {
	if !r.isCurrent(m.GetSessionId()) || m.GetCols() == 0 || m.GetRows() == 0 {
		return
	}
	r.resize(m.GetCols(), m.GetRows())
}

func (r *Runtime) isCurrent(sessionID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sessionID != "" && sessionID == r.sessionID
}

func (r *Runtime) resize(cols, rows uint32) {
	c, rw := clampSize(cols), clampSize(rows)
	r.mu.Lock()
	r.cols, r.rows = c, rw
	term := r.term
	r.mu.Unlock()
	if term == nil {
		return
	}
	if err := term.Resize(c, rw); err != nil {
		r.log.Debug("pty resize failed", slog.Any("error", err))
	}
}

func clampSize(v uint32) uint16 { return uint16(min(v, 0xFFFF)) }

// writeInput writes queued input to the current pty client.
func (r *Runtime) writeInput() {
	for {
		select {
		case <-r.ctx.Done():
			return
		case b := <-r.input:
			r.mu.Lock()
			term := r.term
			r.mu.Unlock()
			if term == nil {
				continue
			}
			if _, err := term.Write(b); err != nil {
				r.log.Debug("pty write failed; input dropped", slog.Any("error", err), slog.Int("bytes", len(b)))
			}
		}
	}
}

// reportStatus sends SessionStatus at most every statusEvery while output is
// arriving, and retries an exit report the queue refused.
func (r *Runtime) reportStatus() {
	t := time.NewTicker(statusEvery)
	defer t.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-t.C:
			r.mu.Lock()
			r.reportLocked()
			r.mu.Unlock()
		}
	}
}

// reportLocked sends SessionStatus when there is something new to say: a
// state change or assignment (needReport), or output since the last report.
// After the exit has been reported it says nothing more.
func (r *Runtime) reportLocked() {
	if r.send == nil || r.sessionID == "" || r.exitReported {
		return
	}
	if !r.needReport && r.lastReported.Equal(r.lastOutput) {
		return
	}
	var lastMs int64
	if !r.lastOutput.IsZero() {
		lastMs = r.lastOutput.UnixMilli()
	}
	ok := r.send(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionStatus{SessionStatus: &workerv1.SessionStatus{
		SessionId: r.sessionID, State: r.state, LastOutputUnixMs: lastMs,
	}}})
	if !ok {
		return // queue full; the ticker tries again
	}
	r.needReport = false
	r.lastReported = r.lastOutput
	if r.state == workerv1.SessionStatus_STATE_EXITED {
		r.exitReported = true
	}
}
