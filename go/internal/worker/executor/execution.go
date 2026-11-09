package executor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	// workdir is where the agent works (the worktree, or the run user's
	// clone), set before the session starts: the approval policy places
	// paths against it.
	workdir string

	// Approvals (approvals.go), guarded by mu: requests waiting for a
	// person, how each request was answered, and too-late decisions
	// already recorded.
	pending  map[string]*pendingApproval
	answered map[string]approvalAnswer
	late     map[string]bool

	done     chan struct{} // closed once the end is recorded
	ended    bool          // guarded by mu; no event is appended once set
	wake     chan struct{}
	quit     chan struct{}
	quitOnce sync.Once
	pumpDone chan struct{}

	// otherInstance marks an execution another worker process accepted.
	// The control plane takes events only from the accepting instance, so
	// this one never sends its events: only its end report, which may be
	// the one recovery end report (failure model F12).
	otherInstance bool

	// Stopping (stop.go). recovering marks an execution an earlier worker
	// process ran: this instance never adds events to it.
	recovering bool
	stopReason StopReason // guarded by mu
	// settled is set once the outcome is decided (settle, stop.go): a
	// stop after it changes nothing. Guarded by mu.
	settled    bool
	stopCh     chan struct{}
	conn       *acp.ClientSideConnection // guarded by mu
	proc       *supervisor.Process       // guarded by mu
	promptOnce sync.Once
	promptDone chan struct{}
	termOnce   sync.Once
	term       supervisor.Termination

	// releaseOnce guards release (executor.go).
	releaseOnce sync.Once

	// forget marks an execution the control plane does not know (Forget):
	// its end is never sent, and once it has ended it is forgotten.
	// finished is set once finish has recorded the end, or for a record
	// loaded ended. Both are guarded by mu, so exactly one of Forget and
	// finish sees the other and forgets it.
	forget   bool
	finished bool
}

func newExecution(e *Executor, rec *Record, buf *buffer) *execution {
	return &execution{
		e: e, id: rec.Dispatch.ExecutionID, buf: buf, rec: *rec,
		cursor:        buf.ackedSeq(),
		otherInstance: rec.InstanceID != e.cfg.InstanceID,
		// A record loaded ended takes no event and no stop.
		ended:      rec.State == StateEnded,
		settled:    rec.State == StateEnded,
		finished:   rec.State == StateEnded,
		done:       make(chan struct{}),
		wake:       make(chan struct{}, 1),
		quit:       make(chan struct{}),
		pumpDone:   make(chan struct{}),
		stopCh:     make(chan struct{}),
		promptDone: make(chan struct{}),
		pending:    map[string]*pendingApproval{},
		answered:   map[string]approvalAnswer{},
		late:       map[string]bool{},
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

// reply answers a repeat dispatch from the record. An execution whose end
// could not be verified (silent), or that the control plane answered
// unknown for, gets no answer at all (D-063): a refusal would say nothing
// was started, and its agent may still be alive.
func (x *execution) reply() Reply {
	x.mu.Lock()
	r, forget := x.rec, x.forget
	x.mu.Unlock()
	if r.Silent || r.Forgotten || forget {
		return Reply{ExecutionID: x.id, NoAnswer: true}
	}
	return Reply{ExecutionID: x.id, State: r.State, InstanceID: r.InstanceID, End: r.End}
}

// emit appends an event to the buffer, unless the end is already recorded:
// nothing follows the end report. A failure to write is logged: the
// execution goes on, and the control plane sees the hole as a stalled
// stream.
func (x *execution) emit(ev Event) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.emitLocked(ev)
}

// emitLocked is emit with x.mu held. It returns the event as buffered, with
// its seq, and whether it was.
func (x *execution) emitLocked(ev Event) (Event, bool) {
	if x.ended || x.recovering {
		return Event{}, false
	}
	got, err := x.buf.append(ev)
	if err != nil {
		x.e.log.Error("cannot buffer an execution event", "execution_id", x.id, "kind", ev.Kind, "err", err)
		return Event{}, false
	}
	return got, true
}

// ---- sender pump ----------------------------------------------------------

func (x *execution) startPump() { go x.pump() }

// pump hands synced events to the sender in seq order, then the end report
// once every event before it was handed. For an execution another instance
// accepted it hands only the end report: its events would be refused.
func (x *execution) pump() {
	defer close(x.pumpDone)
	for {
		x.mu.Lock()
		cur, gen := x.cursor, x.gen
		x.mu.Unlock()
		var evs []Event
		if !x.otherInstance {
			var err error
			if evs, err = x.buf.after(cur); err != nil {
				x.e.log.Error("cannot sync the event buffer", "execution_id", x.id, "err", err)
			}
		}
		for _, ev := range evs {
			x.mu.Lock()
			stale := x.gen != gen
			x.mu.Unlock()
			if stale {
				break
			}
			x.e.cfg.Sender.SendEvent(x.id, ev)
			if x.pendingAsked(ev) {
				// Waiting for a person: also asked on its own, so the
				// control plane can show it (approvals.go).
				x.e.cfg.Sender.SendApprovalAsked(x.id, ev)
			}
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
	ready := r.End != nil && !r.Silent && !r.Forgotten && !x.forget && !r.EndAcked && !x.endSent && (x.otherInstance || x.cursor >= x.buf.lastSeq())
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

// markReleased marks an execution loaded already released: it has no pump
// and nothing to release.
func (x *execution) markReleased() {
	x.quitOnce.Do(func() { close(x.quit) })
	close(x.pumpDone)
	x.releaseOnce.Do(func() {})
}

// finish records the end, then lets the pump send it.
func (e *Executor) finish(x *execution, end EndReport, silent bool) {
	e.summarize(x, &end)
	x.mu.Lock()
	x.ended = true
	x.mu.Unlock()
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
	x.mu.Lock()
	x.finished = true
	forget := x.forget
	x.mu.Unlock()
	switch {
	case forget:
		e.forgetEnded(x)
	case silent:
		// A silent end is never reported, so nothing will acknowledge it.
		e.release(x)
	}
}

// headTimeout bounds resolving the head for a summary that failed.
const headTimeout = 10 * time.Second

// CommitReminder is appended to every task the agent is given, once, after
// the owner's words (plan task A10): only what the agent commits comes
// back. The worker never commits for it, since that would run git in the
// agent's workspace (S8).
const CommitReminder = "When you finish, commit your work to the current branch; uncommitted changes are not kept."

// PromptText is the prompt the agent gets for task: the task, then
// CommitReminder in a paragraph of its own. A code fence the task leaves
// open (a line starting with ``` or ~~~) is closed first, so the reminder
// never lands inside it.
func PromptText(task string) string {
	if fence := openFence(task); fence != "" {
		task += "\n" + fence
	}
	return task + "\n\n" + CommitReminder
}

// openFence returns the opening run of a Markdown code fence left open at
// the end of text, or "" when none is: a fence opens with three or more
// backticks or tildes at a line's start (after at most three spaces), and
// closes with a run of the same character at least as long.
func openFence(text string) string {
	open := ""
	for _, line := range strings.Split(text, "\n") {
		l := strings.TrimLeft(line, " ")
		if len(line)-len(l) > 3 || len(l) < 3 || (l[0] != '`' && l[0] != '~') {
			continue
		}
		n := len(l) - len(strings.TrimLeft(l, l[:1]))
		if n < 3 {
			continue
		}
		run := l[:n]
		switch {
		case open == "":
			open = run
		case run[0] == open[0] && len(run) >= len(open) && strings.TrimSpace(l[n:]) == "":
			open = ""
		}
	}
	return open
}

// summarize puts the branch's diff summary in the end report (plan task
// A10), computed in the worker's own repository. Only what the agent
// committed is on the branch: the worker never commits for it, and never
// runs git in its workspace (S8). Under the run user, a fetch back that
// failed (its clone is kept, named by Worktree) leaves the branch where it
// was: the summary then holds the base alone and claims nothing about the
// branch. A summary that fails still names the head when it resolves, with
// no sha256 and whatever list it reached, so the control plane shows a diff of
// that head as unrecorded and of any other as changed.
func (e *Executor) summarize(x *execution, end *EndReport) {
	if end.Branch == "" || end.BaseCommit == "" {
		return
	}
	rec := x.record()
	if rec.Dispatch.Isolation == IsolationRunUser && end.Worktree != "" {
		end.Diff = &DiffSummary{BaseCommit: end.BaseCommit, OmittedIncomplete: true}
		return
	}
	// Bounded: the wait for one of the worker's diff slots included, so a
	// busy worker never holds an execution's end for long.
	ctx, cancel := context.WithTimeout(context.Background(), e.cfg.SummaryTimeout)
	defer cancel()
	repo := rec.Dispatch.Workspace.RepoPath
	s, err := git.Summarize(ctx, repo, end.BaseCommit, end.Branch)
	if err != nil {
		e.log.Warn("cannot summarize an execution's diff", "execution_id", x.id, "err", err)
		// No sha256: nothing is claimed about the diff. The list, if git got
		// that far, says what may have cost it (D-068.4).
		end.Diff = &DiffSummary{BaseCommit: end.BaseCommit, OmittedFiles: s.Omitted, OmittedIncomplete: s.OmittedIncomplete}
		hctx, hcancel := context.WithTimeout(context.Background(), headTimeout)
		defer hcancel()
		if head, herr := git.Head(hctx, repo, end.Branch); herr == nil {
			end.Diff.HeadCommit = head
		}
		return
	}
	end.Diff = &DiffSummary{
		BaseCommit: s.BaseCommit, HeadCommit: s.HeadCommit, FilesChanged: s.FilesChanged,
		LinesAdded: s.LinesAdded, LinesDeleted: s.LinesDeleted, Bytes: s.Bytes, SHA256: s.SHA256,
		OmittedFiles: s.Omitted, OmittedIncomplete: s.OmittedIncomplete,
	}
}

// ---- running ----------------------------------------------------------------

// writeSignIn writes the sign-in's files into the agent's config
// directory, new, with exactly mode whatever the umask: the run user's
// group reads them under IsolationRunUser (spec §5.3). Neither their
// contents nor their path is ever in an error: it ends up in the end
// report the control plane records.
func writeSignIn(configDir string, s SignIn, mode os.FileMode) error {
	if err := s.check(); err != nil {
		return err
	}
	for name, data := range s.Files {
		path := filepath.Join(configDir, name)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			return fmt.Errorf("write the sign-in: %w", pathless(err))
		}
		_, err = f.Write(data)
		if err == nil {
			err = f.Chmod(mode)
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(path)
			return fmt.Errorf("write the sign-in's %s: %w", name, pathless(err))
		}
	}
	return nil
}

// pathless is err without the path an *fs.PathError names.
func pathless(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// removeSignIn deletes the sign-in's files the record names
// (SignInFiles) from the execution's agent config directory, as the
// worker, which wrote them and owns that directory, whatever becomes of
// the rest of it: the run user's clean-up may fail, or the run's folder
// be kept (a failed fetch back, a worker restarted without the run
// user). It follows no link the agent may have put in the way. Run at
// every end of an execution, and for every record at a start, so no
// sign-in outlives its run (D-077).
func (e *Executor) removeSignIn(rec *Record) {
	if len(rec.SignInFiles) == 0 {
		return
	}
	id := rec.Dispatch.ExecutionID
	root, dirs := e.cfg.WorkspaceRoot, []string{id, agentConfigDir}
	if rec.Dispatch.Isolation == IsolationRunUser {
		if rec.RunDir == "" {
			return
		}
		root, dirs = filepath.Dir(rec.RunDir), []string{filepath.Base(rec.RunDir), agentConfigDir}
	}
	for _, name := range rec.SignInFiles {
		if (SignIn{Files: map[string][]byte{name: nil}}).check() != nil {
			continue
		}
		if err := unlinkBeneath(root, dirs, name); err != nil {
			e.log.Error("cannot delete the agent's sign-in", "execution_id", id, "file", name, "err", err)
		}
	}
}

func (e *Executor) run(x *execution, spec AgentSpec) {
	end, failedEarly := e.execute(x, spec)
	x.settle(&end, failedEarly)
	e.finish(x, end, false)
}

// execute prepares the workspace, starts the agent in its containment, runs
// the task as one ACP prompt turn and stops whatever is left. Partial work
// and the branch are kept whatever happens. failedEarly marks a failure
// before the agent ran (the workspace, its config, its containment): a stop
// does not hide it.
func (e *Executor) execute(x *execution, spec AgentSpec) (end EndReport, failedEarly bool) {
	d := x.record().Dispatch
	if spec.BaseCommit != "" {
		// The commit the dispatch was checked at (refuseAgentSettings), not
		// wherever the ref points now. The record keeps the ref as sent.
		d.Workspace.BaseRef = spec.BaseCommit
	}
	ctx := context.Background()
	end = EndReport{Containment: e.cfg.Containment.Kind()}
	// Nothing of the agent was started yet: nothing can be left over.
	notStarted := func(reason StopReason, err error) (EndReport, bool) {
		end.Outcome, end.StopReason, end.Error = OutcomeFailed, reason, err.Error()
		end.Termination = TerminationVerified
		return end, true
	}

	defer x.promptOnce.Do(func() { close(x.promptDone) })

	var cwd, configDir string
	var run *runDirs
	if d.Isolation == IsolationRunUser {
		// The branch comes back and the run's folder goes, however the
		// execution ends.
		defer e.collect(ctx, x, &end)
		dirs, base, err := e.cfg.RunUser.prepare(ctx, x, d)
		if base != "" {
			end.Branch, end.BaseCommit = git.BranchName(x.id), base
		}
		if err != nil {
			return notStarted(StopWorkspaceFailed, err)
		}
		cwd, configDir, run = dirs.repo, dirs.config, &dirs
	} else {
		wsDir := e.workspaceDir(x.id)
		wt, err := git.AddWorktree(ctx, d.Workspace.RepoPath, filepath.Join(wsDir, "worktree"), git.BranchName(x.id), d.Workspace.BaseRef)
		if err != nil {
			return notStarted(StopWorkspaceFailed, err)
		}
		end.Worktree, end.Branch, end.BaseCommit = wt.Dir, wt.Branch, wt.BaseCommit
		if err := x.update(func(r *Record) { r.Worktree, r.Branch, r.BaseCommit = wt.Dir, wt.Branch, wt.BaseCommit }); err != nil {
			return notStarted(StopWorkspaceFailed, err)
		}
		cwd = wt.Dir

		// The agent's own config directory holds only what Credentials
		// copies into it, and is deleted when the execution ends (design
		// §8). The run user's is in its run's folder.
		configDir = filepath.Join(wsDir, agentConfigDir)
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
	}
	// The sign-in found when the dispatch was checked (D-077): the run
	// user reads its files through the run's group (spec §5.3). Their
	// names are recorded before they are written, so a restarted worker
	// deletes them too, and they are deleted first thing at the end,
	// before (and whatever becomes of) the rest of the config directory.
	if len(spec.signIn.Files) > 0 {
		names := slices.Sorted(maps.Keys(spec.signIn.Files))
		if err := x.update(func(r *Record) { r.SignInFiles = names }); err != nil {
			return notStarted(StopAgentFailed, fmt.Errorf("prepare agent config: %w", pathless(err)))
		}
		defer func() {
			rec := x.record()
			e.removeSignIn(&rec)
		}()
	}
	mode := os.FileMode(0o600)
	if run != nil {
		mode = 0o640
	}
	if err := writeSignIn(configDir, spec.signIn, mode); err != nil {
		return notStarted(StopAgentFailed, fmt.Errorf("prepare agent config: %w", err))
	}
	if spec.signIn.Source != "" {
		e.log.Info("the agent's sign-in", "execution_id", x.id, "agent_type", d.AgentType, "source", spec.signIn.Source)
	}
	spec.Env = append(slices.Clip(spec.Env), spec.signIn.Env...)

	x.mu.Lock()
	x.workdir = cwd
	x.mu.Unlock()

	stderr := &writeCapped{left: stderrCap}
	if f, err := os.OpenFile(filepath.Join(e.store.dir(x.id), "agent.stderr"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600); err == nil {
		stderr.f = f
	}
	defer func() { _ = stderr.Close() }()

	if r := x.stopped(); r != "" {
		end.Outcome, end.StopReason, end.Termination = outcomeFor(r), r, TerminationVerified
		return end, false
	}
	pspec := supervisor.Spec{
		ExecutionID: x.id,
		Path:        spec.Path,
		Args:        spec.Args,
		Dir:         cwd,
		Env:         agentEnv(os.Environ(), spec, configDir),
		Stderr:      stderr,
		// The backstop that holds without the worker (design §5).
		RuntimeMax: d.Limits.Duration + e.cfg.BackstopGrace,
	}
	if run != nil {
		r := e.cfg.RunUser
		prog, args, env, err := r.command(os.Environ(), spec, *run, x.id)
		if err == nil {
			err = r.canRun(ctx, prog)
		}
		if err != nil {
			return notStarted(StopAgentFailed, err)
		}
		pspec.Path, pspec.Args, pspec.Env = r.Sudo, args, env
	}
	proc, err := e.cfg.Containment.Start(pspec)
	if err != nil {
		// Something may have run before the start failed: only the
		// containment can say that nothing is left.
		end.Outcome, end.StopReason, end.Error = OutcomeFailed, StopAgentFailed, err.Error()
		end.Termination = TerminationUnverified
		var se *supervisor.StartError
		if errors.As(err, &se) {
			if se.Termination.Verified {
				end.Termination = TerminationVerified
			}
			end.LeftoverPIDs = se.Termination.Leftover
			if se.Termination.Detail != "" {
				e.log.Warn("the agent's containment failed to start", "execution_id", x.id,
					"verified", se.Termination.Verified, "leftover_pids", se.Termination.Leftover, "detail", se.Termination.Detail)
			}
		}
		return end, true
	}
	x.mu.Lock()
	x.proc = proc
	x.mu.Unlock()
	// The wall clock runs on this process's monotonic clock from the start
	// (design §4).
	deadline := time.AfterFunc(d.Limits.Duration, func() { e.stop(x, StopWallClock) })
	defer deadline.Stop()
	started := e.cfg.Now().UTC()
	h := proc.Handle
	if err := x.update(func(r *Record) {
		r.State = StateRunning
		r.StartedAt = &started
		r.Process = &h
	}); err != nil {
		e.log.Error("cannot record a started execution", "execution_id", x.id, "err", err)
	}

	result := turnResult{}
	if x.stopped() == "" {
		result = e.converse(ctx, x, spec, proc, cwd)
	}
	x.promptOnce.Do(func() { close(x.promptDone) })
	end.Outcome, end.StopReason, end.AgentStopReason, end.Error = result.Outcome, result.StopReason, result.AgentStopReason, result.Error
	// The turn is over: a stop before now decides the outcome, and one
	// while the agent exits changes nothing.
	x.settle(&end, false)

	term := e.terminate(x, false)
	end.Termination = TerminationUnverified
	switch {
	case term.Verified && sameUser(d):
		end.TerminationNote = sameUserNote
	case term.Verified:
		end.Termination = TerminationVerified
	}
	end.LeftoverPIDs = term.Leftover
	x.mu.Lock()
	end.Usage = x.usage
	x.mu.Unlock()
	return end, false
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
	x.mu.Lock()
	x.conn = conn
	x.mu.Unlock()

	// A stop during the handshake ends it at once.
	hctx, cancel := context.WithTimeout(ctx, e.cfg.HandshakeTimeout)
	defer cancel()
	go func() {
		select {
		case <-x.stopCh:
			cancel()
		case <-hctx.Done():
		}
	}()
	init, err := conn.Initialize(hctx, acp.InitializeRequest{
		ProtocolVersion:    acp.ProtocolVersion(acp.WireProtocolVersion),
		ClientInfo:         &acp.Implementation{Name: "ro-worker", Version: version.Version},
		ClientCapabilities: acp.ClientCapabilities{}, // no filesystem, no terminal
	})
	if err != nil {
		return failed(StopAgentFailed, fmt.Errorf("initialize: %w", err))
	}
	sess, err := conn.NewSessionWithResponseHook(hctx,
		acp.NewSessionRequest{Cwd: cwd, McpServers: []acp.McpServer{}, Meta: spec.SessionMeta},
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
	rec := x.record()
	st := &Started{
		SessionID: string(sess.SessionId), Mode: mode, Containment: string(e.cfg.Containment.Kind()), Isolation: isolationOf(rec.Dispatch),
		Worktree: cwd, Branch: rec.Branch, BaseCommit: rec.BaseCommit,
	}
	if init.AgentInfo != nil {
		st.AgentName, st.AgentVersion = init.AgentInfo.Name, init.AgentInfo.Version
	}
	x.emit(Event{Kind: KindStarted, Started: st})
	if x.stopped() != "" {
		return turnResult{}
	}

	// The prompt's context is never cancelled to stop a turn: that would
	// lose the turn's stopReason (spike). Stopping sends session/cancel.
	resp, err := conn.Prompt(ctx, acp.PromptRequest{
		SessionId: sess.SessionId,
		Prompt:    []acp.ContentBlock{acp.TextBlock(PromptText(x.record().Dispatch.Task))},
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
