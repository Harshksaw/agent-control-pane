package executor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	acp "github.com/caelis-labs/acp-go-sdk"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/version"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor"
)

// maxNotifications is the ACP connection's notification queue. The SDK
// closes the connection when it overflows, so it is far larger than any
// burst the handler (one write per event, no fsync) can fall behind on.
const maxNotifications = 16 << 10

// stderrCap bounds the agent's stderr kept in the execution directory. It
// is kept for the owner's debugging and never sent or parsed.
const stderrCap = 1 << 20

// execution is one execution's runtime state.
type execution struct {
	e   *Executor
	id  string
	buf *buffer

	mu      sync.Mutex
	rec     Record
	cursor  uint64 // last seq handed to the sender
	gen     uint64 // bumped by rewind
	endSent bool

	// Set while a session runs; guarded by mu.
	sessionID string
	mode      string
	modeLeft  string // a mode the agent switched to, away from the pin
	usage     []byte
	msg       messageAcc

	done     chan struct{} // closed once the end is recorded
	wake     chan struct{}
	quit     chan struct{}
	quitOnce sync.Once
	pumpDone chan struct{}
}

func newExecution(e *Executor, rec *Record, buf *buffer) *execution {
	return &execution{
		e: e, id: rec.Dispatch.ExecutionID, buf: buf, rec: *rec,
		cursor:   buf.ackedSeq(),
		done:     make(chan struct{}),
		wake:     make(chan struct{}, 1),
		quit:     make(chan struct{}),
		pumpDone: make(chan struct{}),
	}
}

func (x *execution) record() Record {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.rec
}

// update changes the record and writes it durably before returning.
func (x *execution) update(fn func(*Record)) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	fn(&x.rec)
	rec := x.rec
	return x.e.store.write(&rec)
}

func (x *execution) reply() Reply {
	r := x.record()
	if r.Silent {
		return Reply{ExecutionID: x.id, Refused: "the execution ended under an earlier worker process, and its end could not be verified"}
	}
	return Reply{ExecutionID: x.id, State: r.State, End: r.End}
}

// emit appends an event to the buffer. A failure to write is logged: the
// execution goes on, and the control plane sees the hole as a stalled
// stream.
func (x *execution) emit(ev Event) {
	if _, err := x.buf.append(ev); err != nil {
		x.e.log.Error("cannot buffer an execution event", "execution_id", x.id, "kind", ev.Kind, "err", err)
	}
}

// ---- sender pump ----------------------------------------------------------

func (x *execution) startPump() { go x.pump() }

// pump hands synced events to the sender in seq order, then the end report
// once every event before it was handed.
func (x *execution) pump() {
	defer close(x.pumpDone)
	for {
		x.mu.Lock()
		cur, gen := x.cursor, x.gen
		x.mu.Unlock()
		evs, err := x.buf.after(cur)
		if err != nil {
			x.e.log.Error("cannot sync the event buffer", "execution_id", x.id, "err", err)
		}
		for _, ev := range evs {
			x.mu.Lock()
			stale := x.gen != gen
			x.mu.Unlock()
			if stale {
				break
			}
			x.e.cfg.Sender.SendEvent(x.id, ev)
			x.mu.Lock()
			if x.gen == gen {
				x.cursor = ev.Last()
			}
			x.mu.Unlock()
		}
		x.maybeSendEnd()
		select {
		case <-x.buf.notify:
		case <-x.wake:
		case <-x.quit:
			return
		}
	}
}

func (x *execution) maybeSendEnd() {
	x.mu.Lock()
	r := x.rec
	ready := r.End != nil && !r.Silent && !r.EndAcked && !x.endSent && x.cursor >= x.buf.lastSeq()
	if ready {
		x.endSent = true
	}
	x.mu.Unlock()
	if ready {
		x.e.cfg.Sender.SendEnded(x.id, *r.End)
	}
}

// rewind makes the pump hand everything after seq again, then the end.
func (x *execution) rewind(seq uint64) {
	x.mu.Lock()
	x.cursor = seq
	x.gen++
	x.endSent = false
	x.mu.Unlock()
	x.signalWake()
}

func (x *execution) signalWake() {
	select {
	case x.wake <- struct{}{}:
	default:
	}
}

func (x *execution) stopPump() {
	x.quitOnce.Do(func() { close(x.quit) })
	<-x.pumpDone
}

// finish records the end, then lets the pump send it.
func (e *Executor) finish(x *execution, end EndReport, silent bool) {
	end.LastSeq = x.buf.lastSeq()
	end.EndedAt = e.cfg.Now().UTC()
	if err := x.update(func(r *Record) {
		r.State = StateEnded
		r.End = &end
		r.Silent = silent
	}); err != nil {
		e.log.Error("cannot record an execution's end", "execution_id", x.id, "err", err)
	}
	close(x.done)
	x.signalWake()
}

// ---- running ----------------------------------------------------------------

func (e *Executor) run(x *execution, spec AgentSpec) {
	e.finish(x, e.execute(x, spec), false)
}

// execute prepares the workspace, starts the agent in its containment, runs
// the task as one ACP prompt turn and stops whatever is left. Partial work
// and the branch are kept whatever happens.
func (e *Executor) execute(x *execution, spec AgentSpec) EndReport {
	d := x.record().Dispatch
	ctx := context.Background()
	end := EndReport{Containment: e.cfg.Containment.Kind()}
	// Nothing was started: nothing can be left over.
	notStarted := func(reason StopReason, err error) EndReport {
		end.Outcome, end.StopReason, end.Error = OutcomeFailed, reason, err.Error()
		end.Termination = TerminationVerified
		return end
	}

	wsDir := e.workspaceDir(x.id)
	wt, err := git.AddWorktree(ctx, d.Workspace.RepoPath, filepath.Join(wsDir, "worktree"), git.BranchName(x.id), d.Workspace.BaseRef)
	if err != nil {
		return notStarted(StopWorkspaceFailed, err)
	}
	end.Worktree, end.Branch, end.BaseCommit = wt.Dir, wt.Branch, wt.BaseCommit
	if err := x.update(func(r *Record) { r.Worktree, r.Branch, r.BaseCommit = wt.Dir, wt.Branch, wt.BaseCommit }); err != nil {
		return notStarted(StopWorkspaceFailed, err)
	}

	// The agent's own config directory holds only what Credentials copies
	// into it, and is deleted when the execution ends (design §8).
	configDir := filepath.Join(wsDir, "agent-config")
	if err := os.RemoveAll(configDir); err != nil {
		return notStarted(StopAgentFailed, err)
	}
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return notStarted(StopAgentFailed, err)
	}
	defer func() {
		if err := os.RemoveAll(configDir); err != nil {
			e.log.Error("cannot delete the agent config directory", "execution_id", x.id, "err", err)
		}
	}()
	if e.cfg.Credentials != nil {
		if err := e.cfg.Credentials.Populate(d.AgentType, configDir); err != nil {
			return notStarted(StopAgentFailed, fmt.Errorf("prepare agent config: %w", err))
		}
	}

	stderr := &writeCapped{left: stderrCap}
	if f, err := os.OpenFile(filepath.Join(e.store.dir(x.id), "agent.stderr"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600); err == nil {
		stderr.f = f
	}
	defer func() { _ = stderr.Close() }()

	proc, err := e.cfg.Containment.Start(supervisor.Spec{
		ExecutionID: x.id,
		Path:        spec.Path,
		Args:        spec.Args,
		Dir:         wt.Dir,
		Env:         agentEnv(os.Environ(), spec, configDir),
		Stderr:      stderr,
		RuntimeMax:  d.Limits.Duration,
	})
	if err != nil {
		return notStarted(StopAgentFailed, err)
	}
	started := e.cfg.Now().UTC()
	h := proc.Handle
	if err := x.update(func(r *Record) {
		r.State = StateRunning
		r.StartedAt = &started
		r.Process = &h
	}); err != nil {
		e.log.Error("cannot record a started execution", "execution_id", x.id, "err", err)
	}

	result := e.converse(ctx, x, spec, proc, wt.Dir)
	end.Outcome, end.StopReason, end.AgentStopReason, end.Error = result.Outcome, result.StopReason, result.AgentStopReason, result.Error

	term := e.terminate(x, proc)
	end.Termination = TerminationUnverified
	if term.Verified {
		end.Termination = TerminationVerified
	}
	end.LeftoverPIDs = term.Leftover
	x.mu.Lock()
	end.Usage = x.usage
	x.mu.Unlock()
	return end
}

// terminate ends the agent's process tree: stdin is closed so a cooperative
// agent can exit, then the containment is stopped and verified.
//
// TODO(A6): the full escalation (explicit session/cancel, 10 s, scope
// SIGTERM, 5 s, SIGKILL, verify) for cancel, the deadline, revoke, the
// worker's own shutdown and an `unknown` execution.
func (e *Executor) terminate(x *execution, proc *supervisor.Process) supervisor.Termination {
	_ = proc.Stdin.Close()
	select {
	case <-proc.Exited():
	case <-time.After(e.cfg.ExitGrace):
	}
	term := e.cfg.Containment.Stop(context.Background(), x.id, proc.Handle)
	_ = proc.Stdout.Close()
	return term
}

type turnResult struct {
	Outcome         Outcome
	StopReason      StopReason
	AgentStopReason string
	Error           string
}

func failed(reason StopReason, err error) turnResult {
	return turnResult{Outcome: OutcomeFailed, StopReason: reason, Error: err.Error()}
}

// converse runs the ACP handshake, pins the session mode and runs the task
// as one prompt turn.
func (e *Executor) converse(ctx context.Context, x *execution, spec AgentSpec, proc *supervisor.Process, cwd string) turnResult {
	conn, err := acp.NewClientSideConnectionWithOptions(&acpClient{x: x}, proc.Stdin, proc.Stdout, acp.ConnectionOptions{
		MaxQueuedNotifications: maxNotifications,
		Logger:                 e.log,
	})
	if err != nil {
		return failed(StopAgentFailed, err)
	}
	defer func() { _ = conn.Close() }()

	hctx, cancel := context.WithTimeout(ctx, e.cfg.HandshakeTimeout)
	defer cancel()
	init, err := conn.Initialize(hctx, acp.InitializeRequest{
		ProtocolVersion:    acp.ProtocolVersion(acp.WireProtocolVersion),
		ClientInfo:         &acp.Implementation{Name: "ro-worker", Version: version.Version},
		ClientCapabilities: acp.ClientCapabilities{}, // no filesystem, no terminal
	})
	if err != nil {
		return failed(StopAgentFailed, fmt.Errorf("initialize: %w", err))
	}
	sess, err := conn.NewSessionWithResponseHook(hctx,
		acp.NewSessionRequest{Cwd: cwd, McpServers: []acp.McpServer{}},
		func(_ context.Context, r acp.NewSessionResponse) error {
			// Routing is in place before any later session/update.
			x.mu.Lock()
			x.sessionID = string(r.SessionId)
			x.mu.Unlock()
			return nil
		})
	if err != nil {
		return failed(StopAgentFailed, fmt.Errorf("session/new: %w", err))
	}
	mode, err := pinMode(hctx, conn, sess.SessionId, sess.ConfigOptions, spec.Mode)
	if err != nil {
		return failed(StopModeMismatch, err)
	}
	x.mu.Lock()
	x.mode = mode
	x.mu.Unlock()
	if err := x.update(func(r *Record) { r.SessionID = string(sess.SessionId) }); err != nil {
		e.log.Error("cannot record the session", "execution_id", x.id, "err", err)
	}
	st := &Started{SessionID: string(sess.SessionId), Mode: mode, Containment: string(e.cfg.Containment.Kind())}
	if init.AgentInfo != nil {
		st.AgentName, st.AgentVersion = init.AgentInfo.Name, init.AgentInfo.Version
	}
	x.emit(Event{Kind: KindStarted, Started: st})

	// The prompt's context is never cancelled to stop a turn: that would
	// lose the turn's stopReason (spike). Stopping sends session/cancel.
	resp, err := conn.Prompt(ctx, acp.PromptRequest{
		SessionId: sess.SessionId,
		Prompt:    []acp.ContentBlock{acp.TextBlock(x.record().Dispatch.Task)},
	})
	x.flushMessage(true)
	x.mu.Lock()
	left := x.modeLeft
	x.mu.Unlock()
	switch {
	case left != "":
		return failed(StopModeMismatch, fmt.Errorf("the agent switched from mode %q to %q", mode, left))
	case err != nil:
		return failed(StopAgentExited, err)
	case resp.StopReason == acp.StopReasonEndTurn:
		return turnResult{Outcome: OutcomeSucceeded, StopReason: StopEndTurn, AgentStopReason: string(resp.StopReason)}
	default:
		return turnResult{Outcome: OutcomeFailed, StopReason: StopAgent, AgentStopReason: string(resp.StopReason)}
	}
}

// pinMode sets the session's mode option to want and checks that the agent
// reports it back (design §6). An agent without a mode option, or that
// does not offer want, cannot be pinned.
func pinMode(ctx context.Context, conn *acp.ClientSideConnection, sid acp.SessionId, opts []acp.SessionConfigOption, want string) (string, error) {
	opt := findMode(opts)
	if opt == nil {
		return "", errors.New("the agent offers no session mode option, so the mode cannot be pinned")
	}
	if !offers(opt, want) {
		return "", fmt.Errorf("the agent does not offer mode %q", want)
	}
	if string(opt.CurrentValue) == want {
		return want, nil
	}
	resp, err := conn.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{
		SessionId: sid,
		ConfigId:  opt.Id,
		Value:     acp.SessionConfigValueId(want),
	}})
	if err != nil {
		return "", fmt.Errorf("set mode %q: %w", want, err)
	}
	got := findMode(resp.ConfigOptions)
	if got == nil || string(got.CurrentValue) != want {
		current := ""
		if got != nil {
			current = string(got.CurrentValue)
		}
		return "", fmt.Errorf("pinned mode %q, but the agent reports %q", want, current)
	}
	return want, nil
}

// findMode returns the session's mode option: the select option in the
// "mode" category, or one with id "mode".
func findMode(opts []acp.SessionConfigOption) *acp.SessionConfigOptionSelect {
	var byID *acp.SessionConfigOptionSelect
	for _, o := range opts {
		s := o.Select
		if s == nil {
			continue
		}
		if s.Category != nil && *s.Category == acp.SessionConfigOptionCategoryMode {
			return s
		}
		if s.Id == "mode" {
			byID = s
		}
	}
	return byID
}

func offers(opt *acp.SessionConfigOptionSelect, want string) bool {
	if o := opt.Options.Ungrouped; o != nil {
		for _, v := range *o {
			if string(v.Value) == want {
				return true
			}
		}
	}
	if g := opt.Options.Grouped; g != nil {
		for _, grp := range *g {
			for _, v := range grp.Options {
				if string(v.Value) == want {
					return true
				}
			}
		}
	}
	return false
}
