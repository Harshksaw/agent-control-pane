package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	domain "github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/agents"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor"
)

// Sender hands events and end reports to the control plane connection
// (plan task A4 wires it). It is called from one goroutine per execution,
// in seq order, and only with events already fsynced. It must not block:
// while the control plane is away it drops, and the reconnect sequence asks
// for a replay with Resume.
type Sender interface {
	SendEvent(executionID string, ev Event)
	SendEnded(executionID string, end EndReport)
	// SendApprovalAsked hands a request waiting for a person, as its
	// approval_asked event, right after that event (approvals.go). It is
	// a request of its own on the wire, so the control plane can show it
	// even if it could not store it from the event.
	SendApprovalAsked(executionID string, asked Event)
}

// AgentSpec is how to run one agent adapter over ACP.
type AgentSpec struct {
	Path string
	Args []string
	// Env is added to the agent's environment.
	Env []string
	// ConfigDirEnv names the variable that points the adapter at its
	// config directory (CLAUDE_CONFIG_DIR, CODEX_HOME). The executor sets
	// it to the execution's own, isolated directory (design §8).
	ConfigDirEnv string
	// Mode is the value the session's mode option is pinned to. A session
	// that cannot be pinned to it fails before any prompt (design §6).
	Mode string
	// SessionMeta is session/new's _meta: options the adapter reads there,
	// such as the setting sources that keep a repository's own agent
	// settings out (design §6).
	SessionMeta map[string]json.RawMessage
	// RefuseRepoPaths are paths, from the repository's root, of agent
	// settings the adapter would load and cannot be told to ignore. A
	// dispatch whose base ref carries one is refused
	// (RefusedAgentSettings): such settings could pre-allow what the
	// approval policy would ask about (design §6).
	RefuseRepoPaths []string
	// BaseCommit is what the base ref resolved to when the dispatch was
	// checked for agent settings: the workspace starts from that commit,
	// so a ref moved in between cannot bring settings in. Set by the
	// executor, empty when there was nothing to check.
	BaseCommit string `json:"-"`

	// signIn is the agent's sign-in, found when the dispatch was checked
	// (Config.Credentials). Never logged, recorded or sent.
	signIn SignIn
}

// AgentResolver returns how to run the dispatch's agent, or an error that
// refuses the dispatch.
type AgentResolver func(Dispatch) (AgentSpec, error)

// AdapterAgents resolves a dispatch's agent_type through the worker's
// adapter registry.
func AdapterAgents(d Dispatch) (AgentSpec, error) {
	a, err := agents.Get(d.AgentType)
	if err != nil {
		return AgentSpec{}, &RefusalError{Reason: RefusedUnknownAgent, Err: err}
	}
	acpAdapter, ok := a.(agents.ACPAdapter)
	if !ok {
		return AgentSpec{}, refuse(RefusedUnknownAgent, "agent %q cannot run supervised", d.AgentType)
	}
	if !agents.KnownPolicy(d.Policy) {
		return AgentSpec{}, refuse(RefusedInvalid, "unknown approval policy %q", d.Policy)
	}
	s := acpAdapter.ACP(d.Policy)
	spec := AgentSpec{Path: s.Prog, Args: s.Args, Env: s.Env, ConfigDirEnv: s.ConfigDirEnv, Mode: s.Mode, RefuseRepoPaths: s.RefuseRepoPaths}
	if len(s.SessionMeta) > 0 {
		if err := json.Unmarshal([]byte(s.SessionMeta), &spec.SessionMeta); err != nil {
			return AgentSpec{}, fmt.Errorf("agent %q: session meta: %w", d.AgentType, err)
		}
	}
	return spec, nil
}

// Credentials finds the sign-in an execution's agent runs on (design §8,
// D-077; package signin).
type Credentials interface {
	// SignIn finds the sign-in for agentType that a run of duration needs.
	// It is called when the dispatch is checked, before anything is
	// recorded or started: an error refuses the dispatch, as
	// RefusedSignIn unless it is a *RefusalError of another reason. The
	// error is the refusal's detail, sent to the control plane, so it
	// never holds a token, a file's contents or its path.
	SignIn(agentType string, duration time.Duration) (SignIn, error)
}

// SignIn is what an execution's agent gets of its sign-in: variables for
// its environment and files for its config directory. The zero value gives
// nothing, for an agent that needs nothing from the worker (the mock).
type SignIn struct {
	// Source names where the sign-in came from (env, setup_token, copy),
	// for the worker's log; empty when nothing was needed. Never a path.
	Source string
	// Env is added to the agent's environment, after the adapter's own.
	Env []string
	// Files are written into the agent's config directory, by plain name:
	// 0600 under IsolationHost, 0640 with the run's group under
	// IsolationRunUser (credential boundary spec §5.3). Their names are
	// recorded, and the worker deletes them at every end, a restarted
	// worker's included, whatever becomes of the directory.
	Files map[string][]byte
}

// check refuses a file name that is not a plain name in the config
// directory.
func (s SignIn) check() error {
	for name := range s.Files {
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
			return fmt.Errorf("the sign-in names a file %q outside the agent's config directory", name)
		}
	}
	return nil
}

// Config configures an Executor.
type Config struct {
	// StateDir holds the execution records and event buffers, under
	// executions/<id>/. It is the worker's state directory.
	StateDir string
	// WorkspaceRoot holds each execution's worktree and agent config
	// directory, under <id>/. Keep it outside StateDir: the agent can read
	// what is next to its worktree, and the state directory holds the
	// worker's own credential.
	WorkspaceRoot string
	// InstanceID names this worker process (failure model F12).
	InstanceID string

	Agents      AgentResolver
	Containment supervisor.Containment
	// RunUser, if set, runs executions that ask for IsolationRunUser as
	// the run user (ProbeRunUser). Nil refuses them.
	RunUser *RunUser
	Sender  Sender
	// Credentials finds each execution's agent sign-in and refuses a
	// dispatch it has none for (D-077). Nil gives the agent nothing.
	Credentials Credentials

	Buffer BufferLimits
	// ApprovalExpiry is how long a request waits for a person before it is
	// denied (approvals.go). Zero is DefaultApprovalExpiry.
	ApprovalExpiry time.Duration
	// AfterFunc runs f in its own goroutine after d and returns what stops
	// it; nil is time.AfterFunc. Approval expiries use it. For tests.
	AfterFunc func(d time.Duration, f func()) (stop func() bool)
	// Host is this machine's ids. The zero value reads them.
	Host HostIDs

	// HandshakeTimeout bounds initialize, session/new and mode pinning.
	HandshakeTimeout time.Duration
	// ExitGrace is how long the agent gets to exit after its stdin closes
	// at the end of a turn, before its containment is stopped.
	ExitGrace time.Duration
	// CancelGrace is how long the turn gets to end after session/cancel
	// before the containment is stopped (design §5: 10 s).
	CancelGrace time.Duration
	// BackstopGrace is added to an execution's duration for the
	// containment's own deadline (RuntimeMaxSec), which holds even if the
	// worker dies (design §5).
	BackstopGrace time.Duration
	// ReleaseTimeout bounds each release of an ended execution's
	// containment, so a stuck systemctl cannot stall the start. A release
	// that times out is retried at the next start.
	ReleaseTimeout time.Duration
	// SummaryTimeout bounds an execution's diff summary at its end, the
	// wait for one of the worker's diff slots (git.DiffSlots) included. On
	// timeout the end report names the head without a sha256. Zero is
	// DefaultSummaryTimeout.
	SummaryTimeout time.Duration

	Logger *slog.Logger
	Now    func() time.Time
}

// Defaults.
const (
	DefaultHandshakeTimeout = 60 * time.Second
	DefaultExitGrace        = 2 * time.Second
	DefaultCancelGrace      = 10 * time.Second
	DefaultBackstopGrace    = 5 * time.Minute
	DefaultReleaseTimeout   = 5 * time.Second
	DefaultSummaryTimeout   = 2 * time.Minute
)

// Executor runs supervised executions on the worker: one worktree, one
// isolated agent config directory, one contained agent process and one ACP
// session per execution, with a durable record and event buffer.
type Executor struct {
	cfg   Config
	store recordStore
	log   *slog.Logger

	mu    sync.Mutex
	execs map[string]*execution
	// foreign holds the executions this worker leaves alone and never
	// answers a dispatch for (D-063): a record from another machine, or
	// one that could not be read and was moved aside.
	foreign map[string]bool
	closed  bool
	wg      sync.WaitGroup
}

// New loads every execution record in the state directory. Ended
// executions are held until their end report is acknowledged. Unfinished
// ones were left by an earlier worker process and are recovered (failure
// model F4).
func New(cfg Config) (*Executor, error) {
	if cfg.StateDir == "" || cfg.WorkspaceRoot == "" {
		return nil, errors.New("executor: StateDir and WorkspaceRoot are required")
	}
	if cfg.Agents == nil || cfg.Containment == nil {
		return nil, errors.New("executor: Agents and Containment are required")
	}
	if cfg.RunUser != nil {
		r, err := cfg.RunUser.withDefaults()
		if err != nil {
			return nil, fmt.Errorf("executor: %w", err)
		}
		cfg.RunUser = &r
	}
	if cfg.Sender == nil {
		cfg.Sender = discard{}
	}
	if cfg.ApprovalExpiry <= 0 {
		cfg.ApprovalExpiry = DefaultApprovalExpiry
	}
	if cfg.AfterFunc == nil {
		cfg.AfterFunc = func(d time.Duration, f func()) func() bool { return time.AfterFunc(d, f).Stop }
	}
	if cfg.Host == (HostIDs{}) {
		cfg.Host = ReadHostIDs()
	}
	if cfg.HandshakeTimeout <= 0 {
		cfg.HandshakeTimeout = DefaultHandshakeTimeout
	}
	if cfg.ExitGrace <= 0 {
		cfg.ExitGrace = DefaultExitGrace
	}
	if cfg.CancelGrace <= 0 {
		cfg.CancelGrace = DefaultCancelGrace
	}
	if cfg.BackstopGrace <= 0 {
		cfg.BackstopGrace = DefaultBackstopGrace
	}
	if cfg.SummaryTimeout <= 0 {
		cfg.SummaryTimeout = DefaultSummaryTimeout
	}
	if cfg.ReleaseTimeout <= 0 {
		cfg.ReleaseTimeout = DefaultReleaseTimeout
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	e := &Executor{
		cfg:     cfg,
		store:   recordStore{root: cfg.StateDir},
		log:     cfg.Logger.With("component", "executor"),
		execs:   map[string]*execution{},
		foreign: map[string]bool{},
	}
	ids, err := e.store.list()
	if err != nil {
		return nil, err
	}
	// Executions moved aside by an earlier start stay left alone.
	set, err := e.store.quarantined()
	if err != nil {
		return nil, err
	}
	for _, id := range set {
		e.log.Warn("leaving an execution whose record was moved aside alone", "execution_id", id)
		e.foreign[id] = true
	}
	for _, id := range ids {
		// load fails before it starts anything for the execution, so a
		// bad record never leaves a recovery running unheld.
		if err := e.load(id); err != nil {
			e.quarantine(id, err)
		}
	}
	return e, nil
}

// quarantine moves aside the directory of an execution whose record or
// buffer cannot be loaded, so one bad record does not keep supervised runs
// off, and leaves the execution alone: never held, never reported, and a
// dispatch for it gets no answer (D-063). Its agent, if one was running,
// is not stopped: nothing says what it was.
func (e *Executor) quarantine(id string, cause error) {
	dir := e.store.dir(id)
	to := dir + quarantineSuffix
	if _, err := os.Lstat(to); err == nil {
		to = fmt.Sprintf("%s.%d", to, e.cfg.Now().UnixNano())
	}
	if err := os.Rename(dir, to); err != nil {
		e.log.Error("cannot load an execution's record, nor move it aside: leaving it alone", "execution_id", id, "err", cause, "rename_err", err)
	} else {
		e.log.Error("cannot load an execution's record: moved it aside and leaving it alone", "execution_id", id, "err", cause, "moved_to", to)
	}
	e.foreign[id] = true
}

func (e *Executor) load(id string) error {
	rec, err := e.store.read(id)
	if err != nil {
		return err
	}
	if !e.sameMachine(rec) {
		// A copied state directory: the execution ran on another machine,
		// which may still be running it, and whose record says nothing
		// about what runs there now. Whatever its state, ended included,
		// leave it alone: not held, no end sent, no answer to a dispatch
		// (failure model F4, F12; D-063, D-064).
		e.log.Warn("leaving an execution recorded on another machine alone",
			"execution_id", id, "record_machine_id", rec.MachineID, "machine_id", e.cfg.Host.MachineID)
		e.foreign[id] = true
		return nil
	}
	// Whatever its state, its sign-in goes now: an earlier process may
	// have stopped before deleting it, or failed to.
	e.removeSignIn(rec)
	if (rec.BufferLost || e.bufferSetAside(id)) && !rec.Silent {
		// Set aside at an earlier start, which stopped before the end
		// (between any two of its steps).
		return e.loadWithoutBuffer(rec, nil)
	}
	releasable, err := e.releasable(rec)
	if err != nil {
		return e.loadWithoutBuffer(rec, err)
	}
	if releasable {
		// Nothing more is sent or acknowledged for it: only its record
		// is kept, to answer a repeat dispatch.
		var last uint64
		if rec.End != nil {
			last = rec.End.LastSeq
		}
		x := newExecution(e, rec, releasedBuffer(last))
		x.markReleased()
		close(x.done)
		e.execs[id] = x
		if !rec.Released {
			// An earlier process recorded the end but stopped before it
			// released it.
			e.releaseContainment(x)
		}
		return nil
	}
	buf, err := openBuffer(e.store.dir(id), e.cfg.Buffer, e.log, e.cfg.Now)
	if err != nil {
		return e.loadWithoutBuffer(rec, err)
	}
	x := newExecution(e, rec, buf)
	x.recovering = rec.State != StateEnded
	e.execs[id] = x
	x.startPump()
	if rec.State == StateEnded {
		close(x.done)
		return nil
	}
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		e.recover(x)
	}()
	return nil
}

// loadWithoutBuffer loads an execution whose record reads but whose event
// buffer does not (cause; nil when an earlier start already set it aside).
// The buffer's files are set aside and the record says so (BufferLost):
// what was sent of its events is unknown, so its end is recorded silent:
// never reported, and once recorded a dispatch for it gets no answer
// (D-063). One that was running is still recovered, which stops what is
// left of it; until its end is recorded it is held, and a repeat dispatch
// is answered with the record's acceptance, which is truthful: the
// accepting instance did accept it. An error returned here quarantines
// the whole execution.
//
// BufferLost is written durably before the files are moved, and the moves
// are redone at every load while the end is not yet recorded, so a crash
// between any two steps never leaves a start that opens a fresh buffer.
func (e *Executor) loadWithoutBuffer(rec *Record, cause error) error {
	id := rec.Dispatch.ExecutionID
	if !rec.BufferLost {
		rec.BufferLost = true
		if err := e.store.write(rec); err != nil {
			return errors.Join(cause, err)
		}
		e.log.Error("cannot load an execution's event buffer: setting it aside; its end will not be reported (D-063)", "execution_id", id, "err", cause)
	}
	dir := e.store.dir(id)
	for _, f := range []string{eventsFile, ackedFile} {
		p := filepath.Join(dir, f)
		if err := os.Rename(p, p+quarantineSuffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			// BufferLost is recorded: the next start moves it again.
			e.log.Error("cannot set an execution's buffer file aside", "execution_id", id, "file", p, "err", err)
		}
	}
	var last uint64
	if rec.End != nil {
		last = rec.End.LastSeq
	}
	x := newExecution(e, rec, releasedBuffer(last))
	e.execs[id] = x
	if rec.State == StateEnded {
		if err := x.update(func(r *Record) { r.Silent = true }); err != nil {
			e.log.Error("cannot record an execution's end silent", "execution_id", id, "err", err)
		}
		x.markReleased()
		close(x.done)
		if !rec.Released {
			e.releaseContainment(x)
		}
		return nil
	}
	x.recovering = true
	x.startPump()
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		e.recover(x)
	}()
	return nil
}

// bufferSetAside reports whether a buffer file of the execution was moved
// aside, as loadWithoutBuffer does.
func (e *Executor) bufferSetAside(id string) bool {
	for _, f := range []string{eventsFile, ackedFile} {
		if _, err := os.Lstat(filepath.Join(e.store.dir(id), f+quarantineSuffix)); err == nil {
			return true
		}
	}
	return false
}

// releasable says whether a loaded record's execution is already done
// with: released before, a silent end, or an acknowledged end whose every
// event the control plane holds too.
func (e *Executor) releasable(rec *Record) (bool, error) {
	switch {
	case rec.State != StateEnded:
		return false, nil
	case rec.Released || rec.Silent || rec.Forgotten:
		return true, nil
	case !rec.EndAcked || rec.End == nil:
		return false, nil
	case rec.InstanceID != e.cfg.InstanceID:
		// The control plane takes no event from this instance: what the
		// earlier one did not deliver can never be stored.
		return true, nil
	}
	acked, err := readAcked(filepath.Join(e.store.dir(rec.Dispatch.ExecutionID), ackedFile))
	if err != nil {
		return false, err
	}
	return acked >= rec.End.LastSeq, nil
}

func (e *Executor) sameMachine(rec *Record) bool {
	return rec.MachineID != "" && rec.MachineID == e.cfg.Host.MachineID
}

// recover ends an execution an earlier worker process accepted. The end is
// reported, as the one recovery end report, only if it is verified on this
// machine; otherwise it is recorded silently and the control plane decides
// `lost` on its own (failure model F4, F12). A host execution's end is
// verified only by a reboot: its agent was the worker's own user (S3). A
// run user's run is collected
// once its end is verified: its branch fetched back, its folder removed.
// One whose end is not verified is left, since its agent may still run.
func (e *Executor) recover(x *execution) {
	ctx := context.Background()
	finish := func(end EndReport, silent bool) {
		if end.Termination == TerminationVerified {
			e.collect(ctx, x, &end)
		}
		// Without its buffer nothing says what was sent of its events.
		e.finish(x, end, silent || x.record().BufferLost)
	}
	rec := x.record()
	end := EndReport{
		Outcome:     OutcomeFailed,
		StopReason:  StopWorkerRestarted,
		Termination: TerminationUnverified,
		Containment: e.cfg.Containment.Kind(),
		Worktree:    rec.Worktree,
		Branch:      rec.Branch,
		BaseCommit:  rec.BaseCommit,
		Recovery:    true,
	}
	if rec.Process != nil {
		end.Containment = rec.Process.Kind
	}
	if rec.BootID != "" && e.cfg.Host.BootID != "" && rec.BootID != e.cfg.Host.BootID {
		// The machine rebooted since: every process of the execution is
		// gone, whatever contained it.
		end.Termination = TerminationVerified
		e.log.Info("execution ended with a reboot", "execution_id", x.id)
		finish(end, false)
		return
	}
	if rec.BootID == "" || e.cfg.Host.BootID == "" {
		e.log.Warn("no boot id to compare: recovering by containment only", "execution_id", x.id)
	}
	got := e.cfg.Containment.Recover(ctx, x.id, rec.Process)
	end.LeftoverPIDs = got.Termination.Leftover
	if got.TimedOut {
		end.Outcome, end.StopReason = OutcomeLimitReached, StopWallClock
	}
	switch {
	case got.Termination.Verified && sameUser(rec.Dispatch):
		// The scope is empty, but a same-user agent may have left it (S3).
		end.TerminationNote = sameUserNote
	case got.Termination.Verified:
		end.Termination = TerminationVerified
	}
	switch {
	case end.Termination != TerminationVerified:
		e.log.Warn("recovered execution's end is not verified: not reporting it",
			"execution_id", x.id, "found", got.Found, "leftover_pids", got.Termination.Leftover, "detail", got.Termination.Detail, "note", end.TerminationNote)
		finish(end, true)
	case got.Found:
		finish(end, false)
	default:
		// Not found on an unchanged boot: nothing says how it ended.
		e.log.Warn("recovered execution's containment is gone: not reporting it", "execution_id", x.id)
		finish(end, true)
	}
}

// Dispatch accepts an execution, or answers a repeat from its record.
// Nothing is started twice.
func (e *Executor) Dispatch(d Dispatch) Reply {
	reply := Reply{ExecutionID: d.ExecutionID}
	refused := func(reason RefusalReason, detail string) Reply {
		reply.Refused, reply.Reason = detail, reason
		return reply
	}
	if !ids.Valid(ids.Execution, d.ExecutionID) {
		return refused(RefusedInvalid, "invalid execution id")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.foreign[d.ExecutionID] {
		// Another machine may be running it (F12): this worker may not
		// say anything about it (D-063).
		reply.NoAnswer = true
		return reply
	}
	if x, ok := e.execs[d.ExecutionID]; ok {
		return x.reply()
	}
	if e.closed {
		return refused(RefusedUnavailable, "worker is shutting down")
	}
	spec, err := e.validate(d)
	if err != nil {
		reason := RefusedUnknownAgent
		var rf *RefusalError
		if errors.As(err, &rf) {
			reason = rf.Reason
		}
		return refused(reason, err.Error())
	}
	now := e.cfg.Now()
	rec := &Record{
		Dispatch:   d,
		State:      StateAccepted,
		InstanceID: e.cfg.InstanceID,
		MachineID:  e.cfg.Host.MachineID,
		BootID:     e.cfg.Host.BootID,
		AcceptedAt: now.UTC(),
	}
	buf, err := openBuffer(e.store.dir(d.ExecutionID), e.cfg.Buffer, e.log, e.cfg.Now)
	if err != nil {
		return refused(RefusedUnavailable, "cannot create the execution's state: "+err.Error())
	}
	// The record is durable before any process starts (design §3, Q3).
	if err := e.store.write(rec); err != nil {
		_ = buf.close()
		return refused(RefusedUnavailable, "cannot record the execution: "+err.Error())
	}
	x := newExecution(e, rec, buf)
	e.execs[d.ExecutionID] = x
	x.startPump()
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		e.run(x, spec)
	}()
	reply.State, reply.InstanceID = StateAccepted, rec.InstanceID
	return reply
}

// validate checks a new dispatch. Its errors are *RefusalError, except
// the resolver's own, which refuse as RefusedUnknownAgent.
func (e *Executor) validate(d Dispatch) (AgentSpec, error) {
	if strings.TrimSpace(d.Task) == "" {
		return AgentSpec{}, refuse(RefusedInvalid, "empty task")
	}
	if d.Limits.Duration <= 0 {
		return AgentSpec{}, refuse(RefusedInvalid, "a wall-clock duration is required")
	}
	if d.Workspace.BaseRef == "" {
		return AgentSpec{}, refuse(RefusedInvalid, "a base ref is required")
	}
	switch d.Isolation {
	case "", IsolationHost:
		// The owner's answer to D-049's question 1: no real agent runs as
		// the worker's own user.
		if d.AgentType != domain.MockAgentType {
			return AgentSpec{}, refuse(RefusedIsolationUnavailable, "isolation unavailable: %s runs only as the run user, not as the worker's own user (D-049)", d.AgentType)
		}
	case IsolationRunUser:
		if e.cfg.RunUser == nil {
			return AgentSpec{}, refuse(RefusedIsolationUnavailable, "isolation unavailable: the run user is not set up on this worker")
		}
	default:
		return AgentSpec{}, refuse(RefusedInvalid, "unknown isolation %q", d.Isolation)
	}
	if !agents.KnownPolicy(d.Policy) {
		return AgentSpec{}, refuse(RefusedInvalid, "unknown approval policy %q", d.Policy)
	}
	if err := git.CheckRepository(d.Workspace.RepoPath); err != nil {
		return AgentSpec{}, refuse(RefusedNoSuchRepo, "no such repository: %w", err)
	}
	spec, err := e.cfg.Agents(d)
	if err != nil {
		return AgentSpec{}, err
	}
	if spec.Path == "" || spec.Mode == "" {
		return AgentSpec{}, refuse(RefusedUnknownAgent, "agent %q has no ACP command or pinned mode", d.AgentType)
	}
	base, err := refuseAgentSettings(d, spec)
	if err != nil {
		return AgentSpec{}, err
	}
	spec.BaseCommit = base
	if e.cfg.Credentials != nil {
		// Before anything is recorded or started: a run without a sign-in
		// that outlives its limit is refused, not left to fail mid-way
		// (D-077).
		s, err := e.cfg.Credentials.SignIn(d.AgentType, d.Limits.Duration)
		if err != nil {
			var rf *RefusalError
			if errors.As(err, &rf) {
				return AgentSpec{}, err
			}
			return AgentSpec{}, &RefusalError{Reason: RefusedSignIn, Err: err}
		}
		if err := s.check(); err != nil {
			return AgentSpec{}, refuse(RefusedSignIn, "%s: %w", d.AgentType, err)
		}
		spec.signIn = s
	}
	return spec, nil
}

// settingsCheckTimeout bounds the look into the base ref's tree.
const settingsCheckTimeout = 10 * time.Second

// refuseAgentSettings refuses a dispatch whose base ref carries agent
// settings the adapter would load and cannot be told to ignore
// (AgentSpec.RefuseRepoPaths; design §6, plan task A7), and returns the
// commit it checked, which the workspace then starts from. A base ref that
// cannot be read is refused too: the check fails closed.
func refuseAgentSettings(d Dispatch, spec AgentSpec) (string, error) {
	if len(spec.RefuseRepoPaths) == 0 {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), settingsCheckTimeout)
	defer cancel()
	commit, found, err := git.TreeHas(ctx, d.Workspace.RepoPath, d.Workspace.BaseRef, spec.RefuseRepoPaths)
	if err != nil {
		return "", refuse(RefusedNoSuchRepo, "cannot look for agent settings at %q: %w", d.Workspace.BaseRef, err)
	}
	if len(found) > 0 {
		return "", refuse(RefusedAgentSettings, "the repository carries agent settings that %s would load and the worker cannot keep out (%s): supervised runs refuse it until they can be ignored (design §6)",
			d.AgentType, strings.Join(found, ", "))
	}
	return commit, nil
}

// Ack records the control plane's last_contiguous seq for an execution and
// trims the buffer up to it.
func (e *Executor) Ack(executionID string, lastContiguous uint64) error {
	x, err := e.get(executionID)
	if err != nil {
		return err
	}
	if err := x.buf.ack(lastContiguous); err != nil {
		return err
	}
	e.maybeRelease(x, false)
	return nil
}

// Resume is the reconnect step `continue`: the control plane holds every
// seq up to lastContiguous, so everything after it is handed to the sender
// again, then the end report if the execution has ended. Below what was
// acknowledged before, the buffer no longer holds those seqs: the replay
// starts after the acknowledged seq, and the connection covers the rest
// with a gap (runbridge), so the end still follows its last event.
func (e *Executor) Resume(executionID string, lastContiguous uint64) error {
	x, err := e.get(executionID)
	if err != nil {
		return err
	}
	if err := x.buf.ack(lastContiguous); err != nil {
		return err
	}
	if e.maybeRelease(x, false) {
		return nil
	}
	x.rewind(max(lastContiguous, x.buf.ackedSeq()))
	return nil
}

// Replay hands everything after the acknowledged seq to the sender again,
// then the end report if the execution has ended: for an execution whose
// send the connection could not take (its queue was full), or one a new
// connection takes up from what the control plane acknowledged. It does
// nothing for an execution the control plane holds completely.
func (e *Executor) Replay(executionID string) error {
	x, err := e.get(executionID)
	if err != nil {
		return err
	}
	if x.complete() {
		return nil
	}
	x.rewind(x.buf.ackedSeq())
	return nil
}

// Acked is the last seq the control plane acknowledged for the execution:
// a Replay starts after it.
func (e *Executor) Acked(executionID string) (uint64, error) {
	x, err := e.get(executionID)
	if err != nil {
		return 0, err
	}
	return x.buf.ackedSeq(), nil
}

// Forget is the reconnect answer `unknown` (design §4): the control plane
// has no such execution. It is stopped (StopUnknownExecution; one being
// recovered from an earlier process is stopped by the recovery), its
// worktree and branch are kept, and once it has ended it is recorded
// forgotten and released: its end is never sent, and it is no longer
// held. It returns at once; a repeat is harmless.
func (e *Executor) Forget(executionID string) error {
	x, err := e.get(executionID)
	if err != nil {
		return err
	}
	x.mu.Lock()
	x.forget = true
	finished := x.finished
	x.mu.Unlock()
	if finished {
		e.forgetEnded(x)
		return nil
	}
	// Ended by now or not, finish sees forget and forgets it.
	e.stop(x, StopUnknownExecution)
	return nil
}

// forgetEnded records an ended execution forgotten and releases it. If
// the record cannot be written it is still released for this process; the
// next start holds it again, and the control plane answers unknown again.
func (e *Executor) forgetEnded(x *execution) {
	if r := x.record(); !r.Forgotten && !r.Silent {
		if err := x.update(func(r *Record) { r.Forgotten = true }); err != nil {
			e.log.Error("cannot record a forgotten execution", "execution_id", x.id, "err", err)
		}
	}
	e.log.Info("the control plane does not know this execution: stopped, its worktree kept, and forgotten", "execution_id", x.id)
	e.release(x)
}

// Busy reports whether an execution has not ended yet: running, being
// stopped, or being recovered from an earlier worker process. A self-update
// and a restart wait until it is false.
func (e *Executor) Busy() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, x := range e.execs {
		x.mu.Lock()
		ended := x.ended
		x.mu.Unlock()
		if !ended {
			return true
		}
	}
	return false
}

// Events returns the buffered events after seq, synced, for inspection and
// replay. A released execution (EndAcked, or a silent end) has none.
func (e *Executor) Events(executionID string, after uint64) ([]Event, error) {
	x, err := e.get(executionID)
	if err != nil {
		return nil, err
	}
	return x.buf.after(after)
}

// EndAcked records that the control plane holds the execution's end
// report (ExecutionEventsAck.end_recorded). Once it also holds every event
// up to the end's LastSeq, now or with a later Ack (or at once, for an
// execution another instance accepted, whose events this instance cannot
// deliver), the execution is no longer held and is released: its buffered
// events are forgotten, its buffer file is closed, its sender pump ends
// and its containment is released. Until then it stays held, so a
// reconnect resends the missing events. The record stays, so a repeat
// dispatch is still answered. A repeat is harmless.
func (e *Executor) EndAcked(executionID string) error {
	x, err := e.get(executionID)
	if err != nil {
		return err
	}
	select {
	case <-x.done:
	default:
		return fmt.Errorf("execution %s has not ended", executionID)
	}
	if !x.record().EndAcked {
		if err := x.update(func(r *Record) { r.EndAcked = true }); err != nil {
			return err
		}
	}
	e.maybeRelease(x, true)
	return nil
}

// complete says whether the control plane holds the execution's end report
// and every event up to it. For an execution another instance accepted the
// end is enough: the control plane takes no event from this instance, so
// what the earlier one did not deliver can never be stored.
func (x *execution) complete() bool {
	r := x.record()
	if r.State != StateEnded || !r.EndAcked || r.End == nil {
		return false
	}
	return x.otherInstance || x.buf.ackedSeq() >= r.End.LastSeq
}

// maybeRelease releases the execution if it is complete, and says whether
// it is. warn logs an end acknowledged before its events.
func (e *Executor) maybeRelease(x *execution, warn bool) bool {
	if !x.complete() {
		if r := x.record(); warn && r.End != nil {
			e.log.Warn("end report acknowledged before every event: keeping the execution held",
				"execution_id", x.id, "acked_seq", x.buf.ackedSeq(), "last_seq", r.End.LastSeq)
		}
		return false
	}
	e.release(x)
	return true
}

// release drops what an ended execution holds once nothing more will be
// sent or acknowledged for it: the sender pump, the buffer's file and the
// containment's leftovers. It runs once. The containment is released in
// the background (a systemctl call, up to ReleaseTimeout), so a caller
// acknowledging an end is not held up by it; Shutdown waits for it.
func (e *Executor) release(x *execution) {
	x.releaseOnce.Do(func() {
		x.stopPump()
		if err := x.buf.close(); err != nil {
			e.log.Error("cannot close an execution's event buffer", "execution_id", x.id, "err", err)
		}
		// Once Shutdown has begun, nothing joins the wait group it waits
		// on: the release runs here, bounded by ReleaseTimeout.
		e.mu.Lock()
		closed := e.closed
		if !closed {
			e.wg.Add(1)
		}
		e.mu.Unlock()
		if closed {
			e.releaseContainment(x)
			return
		}
		go func() {
			defer e.wg.Done()
			e.releaseContainment(x)
		}()
	})
}

// releaseContainment releases the execution's containment, within
// ReleaseTimeout, and records that it did. A scope the backstop stopped
// stays loaded, failed, until now (failure model F4). If the release fails
// or times out, Released stays unset and the next start retries it.
func (e *Executor) releaseContainment(x *execution) {
	ctx, cancel := context.WithTimeout(context.Background(), e.cfg.ReleaseTimeout)
	defer cancel()
	if err := e.cfg.Containment.Release(ctx, x.id, x.record().Process); err != nil {
		e.log.Warn("cannot release an execution's containment: the next start retries", "execution_id", x.id, "err", err)
		return
	}
	if err := x.update(func(r *Record) { r.Released = true }); err != nil {
		e.log.Error("cannot record an execution's release", "execution_id", x.id, "err", err)
	}
}

// RunUser reports whether executions can run as the run user here
// (IsolationRunUser): the hello lists isolation_run_user then.
func (e *Executor) RunUser() bool { return e.cfg.RunUser != nil }

// Held lists the executions this worker holds: running ones, and ended
// ones the control plane does not hold completely yet (the end report and
// every event up to it). Silent ends are not held: this instance may not
// report them. Nor are forgotten ones (Forget): the control plane does not
// know them.
func (e *Executor) Held() []Held {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []Held
	for id, x := range e.execs {
		r := x.record()
		if r.Silent || r.Forgotten || x.complete() {
			continue
		}
		out = append(out, Held{ExecutionID: id, State: r.State, LastSeq: x.buf.lastSeq()})
	}
	return out
}

// Done is closed when the execution has ended and its record says so.
func (e *Executor) Done(executionID string) (<-chan struct{}, error) {
	x, err := e.get(executionID)
	if err != nil {
		return nil, err
	}
	return x.done, nil
}

// Record returns a copy of the execution's record.
func (e *Executor) Record(executionID string) (Record, error) {
	x, err := e.get(executionID)
	if err != nil {
		return Record{}, err
	}
	return x.record(), nil
}

// ErrUnknownExecution is the error of every method given an execution id
// this worker has no record of (or one another machine's record holds).
var ErrUnknownExecution = errors.New("unknown execution")

func (e *Executor) get(id string) (*execution, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	x, ok := e.execs[id]
	if !ok {
		return nil, fmt.Errorf("%w %s", ErrUnknownExecution, id)
	}
	return x, nil
}

func (e *Executor) closeAll() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	var errs []error
	for _, x := range e.execs {
		x.stopPump()
		errs = append(errs, x.buf.close())
	}
	return errors.Join(errs...)
}

// workspaceDir is where an execution's worktree and agent config live.
func (e *Executor) workspaceDir(id string) string { return filepath.Join(e.cfg.WorkspaceRoot, id) }

type discard struct{}

func (discard) SendEvent(string, Event)         {}
func (discard) SendEnded(string, EndReport)     {}
func (discard) SendApprovalAsked(string, Event) {}

// writeCapped keeps the first max bytes written to it in a file and drops
// the rest, so a noisy agent cannot fill the disk through stderr.
type writeCapped struct {
	mu   sync.Mutex
	f    *os.File
	left int
}

func (w *writeCapped) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f != nil && w.left > 0 {
		n := min(len(p), w.left)
		if _, err := w.f.Write(p[:n]); err == nil {
			w.left -= n
		}
	}
	return len(p), nil
}

func (w *writeCapped) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}
