// Package runbridge connects the supervised-runs executor to the worker's
// control plane connection (plan task A4b, review F-22): it is the
// executor's Sender and the connection's Hooks for orchestrator.execution.v1,
// and translates between the two (design §4).
//
// On every connection whose welcome lists managed_runs it:
//
//   - sends HeldExecutions first, before any other execution message, an
//     empty list included;
//   - takes the control plane's answer per held execution: continue
//     (Resume from its last_contiguous_seq), cancel (Cancel, and send
//     what it has from the acknowledged seq) or unknown (Forget: stopped,
//     its worktree kept, released once ended, never reported);
//   - answers each ExecutionDispatch with ExecutionAccepted or a typed
//     ExecutionRefused, or not at all for an execution it may not report
//     on (D-063), and applies acks, end_recorded and cancels;
//   - applies a person's ApprovalDecision (the executor applies it only to
//     a pending request), and sends each request waiting for a person as
//     an ApprovalAsked of its own, again after every take-up (plan task
//     A7).
//
// An execution's events and end report go out only once the execution is
// taken up on the current connection, by an answer or an acceptance. On
// each connection the bridge forwards an execution's seqs strictly in order
// from where it was taken up: an event the queue refuses stalls the
// execution, which is replayed from its acknowledged seq shortly after, and
// seqs the connection already carries are not sent twice. Each acceptance
// takes the execution up again after it, so its events always follow it.
//
// The connection's read loop only queues what the control plane sends:
// one goroutine per bridge applies it, and the retries, in order. Applying
// may wait on the executor (fsyncs, git, a containment release bounded by
// its ReleaseTimeout), but never holds up the read loop, nor the
// executor's pumps, which call the Sender. The bridge never calls into the
// executor while holding its own lock, so it cannot deadlock with the
// executor's.
package runbridge

import (
	"cmp"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/rundiff"
)

// DefaultRetry is how long after the connection's queue refused a send the
// bridge tries again.
const DefaultRetry = time.Second

// Options configures a Bridge.
type Options struct {
	Log *slog.Logger
	// Retry is how long after the connection's queue refused one of an
	// execution's sends it is replayed from its acknowledged seq, and a
	// refused reply or HeldExecutions is sent again. Zero is DefaultRetry.
	Retry time.Duration
	// AfterFunc runs f in its own goroutine after d and returns what stops
	// it; nil is time.AfterFunc. It must not run f before returning. For
	// tests.
	AfterFunc func(d time.Duration, f func()) (stop func() bool)
}

// Bridge is the executor's Sender and the connection's Hooks for
// supervised runs. Open makes one.
type Bridge struct {
	ex       *executor.Executor
	instance string
	log      *slog.Logger
	retry    time.Duration
	after    func(time.Duration, func()) func() bool

	mu sync.Mutex
	// send is the current connection's queue, nil between connections.
	send func(*workerv1.WorkerMessage) bool
	// gen counts connections: work from an earlier one does not take an
	// execution up on this one.
	gen uint64
	// heldSent is set once HeldExecutions is queued: nothing else goes
	// before it.
	heldSent bool
	// streams are the executions taken up on the current connection.
	streams map[string]*stream
	// timers are the current connection's pending retries, by key.
	timers map[string]*timer

	diffsOnce sync.Once
	diffs     *rundiff.Server

	// The work queue: what the control plane sent, and retries, applied
	// in order by run.
	qmu   sync.Mutex
	queue []func()
	// acks are the acks waiting in the queue, merged per execution.
	acks     map[string]*pendingAck
	qwarned  bool
	wake     chan struct{}
	quit     chan struct{}
	quitOnce sync.Once
	done     chan struct{}
}

// pendingAck is the merge of an execution's acks waiting in the queue.
type pendingAck struct {
	seq         uint64
	endRecorded bool
}

// timer is one pending retry. A retry that fires runs only while it is
// still the one its key holds.
type timer struct{ stop func() bool }

type mode int

const (
	// Dispatched on this connection and not accepted yet: nothing is sent.
	pending mode = iota
	// Sending.
	active
	// The queue refused a send: nothing is sent until the retry replays it.
	stalled
)

// stream is one execution taken up on the current connection.
type stream struct {
	mode mode
	// next is the seq the control plane takes next from this connection.
	next uint64
	// floor is the seq the worker had acknowledged when the execution was
	// taken up: the buffer holds nothing up to it. While next is at or
	// below it, a gap event covering next..floor goes first (a continue
	// below what the control plane acknowledged before).
	floor uint64
	// endOnly marks an execution another instance accepted: the control
	// plane takes only its end report from this one.
	endOnly bool
	// endSent is set once the end report went out since the execution was
	// last taken up: a rewind's repeat of it is not sent again.
	endSent bool
}

// Open builds the executor on cfg with the bridge as its Sender. cfg.Sender
// is ignored.
func Open(cfg executor.Config, o Options) (*Bridge, error) {
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.Retry <= 0 {
		o.Retry = DefaultRetry
	}
	if o.AfterFunc == nil {
		o.AfterFunc = func(d time.Duration, f func()) func() bool { return time.AfterFunc(d, f).Stop }
	}
	b := &Bridge{
		instance: cfg.InstanceID, log: o.Log.With("component", "runbridge"), retry: o.Retry, after: o.AfterFunc,
		streams: map[string]*stream{}, timers: map[string]*timer{}, acks: map[string]*pendingAck{},
		wake: make(chan struct{}, 1), quit: make(chan struct{}), done: make(chan struct{}),
	}
	cfg.Sender = b
	ex, err := executor.New(cfg)
	if err != nil {
		return nil, err
	}
	// Before any connection and before run, so before anything reads it
	// but the Sender, which never does.
	b.ex = ex
	go b.run()
	return b, nil
}

// Executor is the bridge's executor.
func (b *Bridge) Executor() *executor.Executor { return b.ex }

// RunUser reports whether executions can run as the run user: the hello
// lists isolation_run_user then.
func (b *Bridge) RunUser() bool { return b.ex.RunUser() }

// Diffs is the connection's Hooks for run diffs (plan task A10), over the
// executor's records; one per bridge. The hello lists run_diffs with it.
func (b *Bridge) Diffs() *rundiff.Server {
	b.diffsOnce.Do(func() { b.diffs = rundiff.New(b.DiffTarget, b.log) })
	return b.diffs
}

// DiffTarget finds an execution's repository, branch and base in its
// record. An execution only another machine's record holds is unknown,
// as it is to every other method.
func (b *Bridge) DiffTarget(executionID string) (rundiff.Target, error) {
	rec, err := b.ex.Record(executionID)
	if errors.Is(err, executor.ErrUnknownExecution) {
		return rundiff.Target{}, rundiff.ErrUnknown
	}
	if err != nil {
		return rundiff.Target{}, err
	}
	return rundiff.Target{
		Repo: rec.Dispatch.Workspace.RepoPath, Branch: rec.Branch, Base: rec.BaseCommit,
		Ended: rec.State == executor.StateEnded,
	}, nil
}

// Busy reports whether an execution has not ended yet. A self-update and a
// restart wait for it.
func (b *Bridge) Busy() bool { return b.ex.Busy() }

// Shutdown stops every execution for reason (StopRevoked on the exit-3
// path, F11) and waits until each has ended and its end is recorded.
// Control plane messages not applied yet are dropped: the control plane
// sends them again after the next start's hello.
func (b *Bridge) Shutdown(reason executor.StopReason) error {
	b.mu.Lock()
	b.resetLocked()
	b.mu.Unlock()
	b.quitOnce.Do(func() { close(b.quit) })
	<-b.done
	return b.ex.Shutdown(reason)
}

// Close is Shutdown for the worker's own shutdown.
func (b *Bridge) Close() error { return b.Shutdown(executor.StopWorkerShutdown) }

// ---- the work queue -----------------------------------------------------

// enqueue adds f to the work queue. It never blocks.
func (b *Bridge) enqueue(f func()) {
	b.qmu.Lock()
	b.queue = append(b.queue, f)
	n := len(b.queue)
	warn := n > queueWarn && !b.qwarned
	if warn {
		b.qwarned = true
	} else if n <= queueWarn/2 {
		b.qwarned = false
	}
	b.qmu.Unlock()
	if warn {
		// Acks are merged, so only distinct control plane messages queue
		// up: dispatches, answers and cancels the executor is slow to take.
		b.log.Warn("the execution messages waiting to be applied are piling up", "queued", n)
	}
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// queueWarn is how many waiting messages are logged as piling up.
const queueWarn = 1024

// enqueueAck queues an ack, merged into one already waiting for the same
// execution: the highest seq, and end_recorded if any said it. Acks only
// move forward, so applying the merge where the first one waited loses
// nothing, and a flood of acks cannot grow the queue. A later ack may so
// overtake a continue queued after the first: the continue is then below
// the acknowledged seq, and a gap covers the difference.
func (b *Bridge) enqueueAck(a *executionv1.ExecutionEventsAck) {
	id := a.GetExecutionId()
	b.qmu.Lock()
	if p, ok := b.acks[id]; ok {
		p.seq = max(p.seq, a.GetLastContiguousSeq())
		p.endRecorded = p.endRecorded || a.GetEndRecorded()
		b.qmu.Unlock()
		return
	}
	b.acks[id] = &pendingAck{seq: a.GetLastContiguousSeq(), endRecorded: a.GetEndRecorded()}
	b.qmu.Unlock()
	b.enqueue(func() {
		b.qmu.Lock()
		p := b.acks[id]
		delete(b.acks, id)
		b.qmu.Unlock()
		b.ack(id, p.seq, p.endRecorded)
	})
}

// run applies the work queue in order until Shutdown.
func (b *Bridge) run() {
	defer close(b.done)
	for {
		select {
		case <-b.quit:
			return
		case <-b.wake:
		}
		for {
			b.qmu.Lock()
			if len(b.queue) == 0 {
				b.qmu.Unlock()
				break
			}
			f := b.queue[0]
			b.queue[0] = nil
			b.queue = b.queue[1:]
			b.qmu.Unlock()
			select {
			case <-b.quit:
				return
			default:
			}
			f()
		}
	}
}

// ---- connection.Hooks ---------------------------------------------------

// Connected sends HeldExecutions. Nothing is taken up yet: the control
// plane's answer, or an acceptance, does that.
func (b *Bridge) Connected(_ []string, send func(*workerv1.WorkerMessage) bool) {
	held := b.held()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.resetLocked()
	b.send = send
	b.sendHeldLocked(held)
}

// Disconnected forgets the connection and everything taken up on it.
func (b *Bridge) Disconnected() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.resetLocked()
}

func (b *Bridge) resetLocked() {
	for _, t := range b.timers {
		t.stop()
	}
	b.gen++
	b.send, b.heldSent = nil, false
	b.streams, b.timers = map[string]*stream{}, map[string]*timer{}
}

func (b *Bridge) held() []executor.Held {
	held := b.ex.Held()
	slices.SortFunc(held, func(a, c executor.Held) int { return cmp.Compare(a.ExecutionID, c.ExecutionID) })
	return held
}

func (b *Bridge) sendHeldLocked(held []executor.Held) {
	if b.send(heldMessage(held)) {
		b.heldSent = true
		return
	}
	b.log.Warn("the connection's queue refused the held executions; retrying", "retry_in", b.retry)
	gen := b.gen
	b.scheduleLocked("held", func() {
		held := b.held()
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.gen == gen && !b.heldSent {
			b.sendHeldLocked(held)
		}
	})
}

// sendLocked queues msg on the current connection, after HeldExecutions.
func (b *Bridge) sendLocked(msg *workerv1.WorkerMessage) bool {
	if b.send == nil || !b.heldSent {
		return false
	}
	return b.send(msg)
}

// scheduleLocked queues f on the work queue after the retry delay, once
// per key, unless the connection changes or the retry is cancelled first.
func (b *Bridge) scheduleLocked(key string, f func()) {
	if _, ok := b.timers[key]; ok {
		return
	}
	t := &timer{}
	// The callback takes the lock this caller holds, so it sees t in the
	// map whenever it runs.
	t.stop = b.after(b.retry, func() {
		b.mu.Lock()
		if b.timers[key] != t {
			// Stopped, or the connection changed, after it fired.
			b.mu.Unlock()
			return
		}
		delete(b.timers, key)
		b.mu.Unlock()
		b.enqueue(f)
	})
	b.timers[key] = t
}

// cancelLocked stops the retry under key, if one is pending.
func (b *Bridge) cancelLocked(key string) {
	if t, ok := b.timers[key]; ok {
		t.stop()
		delete(b.timers, key)
	}
}

// Handle queues one execution message from the control plane, to be
// applied in order. It is called from the connection's read loop, between
// Connected and Disconnected, and never blocks.
func (b *Bridge) Handle(msg *workerv1.ControlPlaneMessage) {
	if a := msg.GetExecutionEventsAck(); a != nil {
		// What the control plane stored holds whichever connection said
		// so: no connection to check.
		b.enqueueAck(a)
		return
	}
	b.mu.Lock()
	gen := b.gen
	b.mu.Unlock()
	b.enqueue(func() { b.apply(msg, gen) })
}

// apply applies one message from connection gen.
func (b *Bridge) apply(msg *workerv1.ControlPlaneMessage, gen uint64) {
	switch body := msg.GetBody().(type) {
	case *workerv1.ControlPlaneMessage_ExecutionDispatch:
		b.dispatch(body.ExecutionDispatch, gen)
	case *workerv1.ControlPlaneMessage_HeldExecutionsReply:
		for _, a := range body.HeldExecutionsReply.GetAnswers() {
			b.answer(a, gen)
		}
	case *workerv1.ControlPlaneMessage_ExecutionCancel:
		id := body.ExecutionCancel.GetExecutionId()
		b.logErr("cancel", id, b.ex.Cancel(id))
	case *workerv1.ControlPlaneMessage_ApprovalDecision:
		b.decide(body.ApprovalDecision)
	default:
		b.log.Debug("ignoring an unknown execution message", "body", fmt.Sprintf("%T", msg.GetBody()))
	}
}

// decide applies a person's decision. It is an intent from whichever
// connection carried it: the executor applies it only if the request is
// still pending, and records it as too late otherwise.
func (b *Bridge) decide(m *executionv1.ApprovalDecision) {
	id, apprID := m.GetExecutionId(), m.GetApprovalId()
	c, ok := choice(m.GetDecision())
	if !ok {
		b.log.Warn("ignoring an approval decision without a decision", "execution_id", id, "approval_id", apprID,
			"decision", m.GetDecision().String())
		return
	}
	err := b.ex.Decide(id, apprID, c, m.GetDecidedBy())
	switch {
	case err == nil:
		b.log.Info("applied an approval decision, if still pending", "execution_id", id, "approval_id", apprID, "decision", string(c))
	case errors.Is(err, executor.ErrUnknownApproval):
		// Asked by an earlier worker process, whose execution this one
		// stopped: the control plane closes it with the recovery end.
		b.log.Info("approval decision for a request this worker process did not ask", "execution_id", id, "approval_id", apprID)
	default:
		b.logErr("approval decision", id, err)
	}
}

// askPending sends again, on connection gen, the requests of an execution
// taken up on it that wait for a person and whose events are at or below
// replayedAfter, the seq its replay starts after: the control plane may
// have missed them while it was away, or failed to store them. The replay
// itself sends the later ones again, each after its event.
func (b *Bridge) askPending(id string, gen, replayedAfter uint64) {
	pending, err := b.ex.PendingApprovals(id)
	if err != nil || len(pending) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.gen != gen {
		return
	}
	for _, ev := range pending {
		if ev.Seq <= replayedAfter {
			b.sendAskedLocked(id, ev)
		}
	}
}

// logErr logs what an executor call for id returned. An id the worker has
// no record of is routine (a cancel for an execution it never got), and a
// stop for one being recovered is already under way.
func (b *Bridge) logErr(what, id string, err error) {
	switch {
	case err == nil, errors.Is(err, executor.ErrRecovering):
	case errors.Is(err, executor.ErrUnknownExecution):
		b.log.Debug("execution message for an execution this worker does not have", "message", what, "execution_id", id)
	default:
		b.log.Warn("cannot apply an execution message", "message", what, "execution_id", id, "err", err)
	}
}

// dispatch runs a dispatch through the executor and answers it. Once the
// acceptance is queued, the execution is taken up again from its
// acknowledged seq, even if it already was on this connection (by an
// answer, or an earlier acceptance): whatever went out before the
// acceptance goes out again after it, and the control plane ignores the
// identical repeats.
func (b *Bridge) dispatch(m *executionv1.ExecutionDispatch, gen uint64) {
	id := m.GetExecutionId()
	d, rf := fromDispatch(m)
	if rf != nil {
		b.refuse(m, gen, rf.reason, rf.detail)
		return
	}
	b.mu.Lock()
	if b.gen != gen {
		b.mu.Unlock()
		return
	}
	st, known := b.streams[id]
	if !known {
		st = &stream{mode: pending}
		b.streams[id] = st
	}
	b.mu.Unlock()

	r := b.ex.Dispatch(d)
	switch {
	case r.NoAnswer:
		b.mu.Lock()
		if !known && b.streams[id] == st {
			delete(b.streams, id)
		}
		b.mu.Unlock()
		b.log.Warn("not answering a dispatch for an execution this worker may not report on (D-063)", "execution_id", id)
		return
	case r.Refused != "":
		b.mu.Lock()
		if !known && b.streams[id] == st {
			delete(b.streams, id)
		}
		b.mu.Unlock()
		b.refuse(m, gen, refusedReason(r.Reason), r.Refused)
		return
	}
	// Read on the work queue, after every ack queued before this: the
	// replay below starts here.
	acked, err := b.ex.Acked(id)
	if err != nil {
		b.logErr("dispatch", id, err)
		return
	}
	b.mu.Lock()
	if b.gen != gen {
		b.mu.Unlock()
		return
	}
	if !b.sendLocked(acceptedMessage(r)) {
		b.log.Warn("the connection's queue refused an acceptance; retrying", "execution_id", id, "retry_in", b.retry)
		b.scheduleLocked("dispatch/"+id, func() { b.dispatch(m, gen) })
		b.mu.Unlock()
		return
	}
	// A retry still waiting for an earlier copy of this dispatch is moot.
	b.cancelLocked("dispatch/" + id)
	b.takeUpLocked(id, acked+1, acked, r.InstanceID != b.instance)
	b.mu.Unlock()
	b.rewound(id, gen, "dispatch", b.ex.Replay(id))
	b.askPending(id, gen, acked)
}

func (b *Bridge) refuse(m *executionv1.ExecutionDispatch, gen uint64, reason executionv1.ExecutionRefused_Reason, detail string) {
	id := m.GetExecutionId()
	b.log.Info("refused a dispatch", "execution_id", id, "reason", reason.String(), "detail", detail)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.gen != gen {
		return
	}
	if !b.sendLocked(refusedMessage(id, reason, detail)) {
		b.scheduleLocked("dispatch/"+id, func() { b.dispatch(m, gen) })
	}
}

// answer applies the control plane's answer for one held execution
// (design §4, step 3). An answer from an earlier connection is dropped:
// the control plane answers the current one's HeldExecutions again.
func (b *Bridge) answer(a *executionv1.HeldExecutionsReply_Answer, gen uint64) {
	if !b.current(gen) {
		return
	}
	id := a.GetExecutionId()
	switch a.GetAction() {
	case executionv1.HeldExecutionsReply_ACTION_CONTINUE:
		lc := a.GetLastContiguousSeq()
		acked, endOnly, err := b.position(id)
		if err != nil {
			b.logErr("continue", id, err)
			return
		}
		if lc < acked {
			// The buffer no longer holds lc+1..acked: a gap covers them.
			// Usually an ack the control plane sent after this answer was
			// applied first (queued acks are merged where the first one
			// waited); otherwise the control plane lost what it had
			// acknowledged.
			b.log.Info("continue from below the acknowledged seq: a gap covers what the worker no longer holds",
				"execution_id", id, "last_contiguous_seq", lc, "acked_seq", acked)
		}
		if !b.takeUp(id, gen, lc+1, acked, endOnly) {
			return
		}
		b.rewound(id, gen, "continue", b.ex.Resume(id, lc))
		b.askPending(id, gen, max(lc, acked))
	case executionv1.HeldExecutionsReply_ACTION_CANCEL:
		if err := b.ex.Cancel(id); err != nil && !errors.Is(err, executor.ErrRecovering) {
			b.logErr("cancel", id, err)
			return
		}
		acked, endOnly, err := b.position(id)
		if err != nil {
			b.logErr("cancel", id, err)
			return
		}
		if !b.takeUp(id, gen, acked+1, acked, endOnly) {
			return
		}
		b.rewound(id, gen, "cancel", b.ex.Replay(id))
		b.askPending(id, gen, acked)
	case executionv1.HeldExecutionsReply_ACTION_UNKNOWN:
		b.logErr("unknown", id, b.ex.Forget(id))
	default:
		b.log.Warn("ignoring an answer without an action", "execution_id", id, "action", a.GetAction().String())
	}
}

func (b *Bridge) current(gen uint64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.gen == gen
}

// position is where an execution's stream starts on a new connection: the
// seq the control plane acknowledged, and whether this instance may send
// only its end.
func (b *Bridge) position(id string) (acked uint64, endOnly bool, err error) {
	if acked, err = b.ex.Acked(id); err != nil {
		return 0, false, err
	}
	rec, err := b.ex.Record(id)
	if err != nil {
		return 0, false, err
	}
	return acked, rec.InstanceID != b.instance, nil
}

// takeUp starts an execution's stream on connection gen at seq next, with
// the buffer holding nothing up to floor, and says whether that connection
// is still the current one. The caller then rewinds the executor (Resume
// or Replay), whose replay starts after floor.
func (b *Bridge) takeUp(id string, gen, next, floor uint64, endOnly bool) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.gen != gen {
		return false
	}
	b.takeUpLocked(id, next, floor, endOnly)
	return true
}

func (b *Bridge) takeUpLocked(id string, next, floor uint64, endOnly bool) {
	st := b.streams[id]
	if st == nil {
		st = &stream{}
		b.streams[id] = st
	}
	st.mode, st.next, st.floor, st.endOnly, st.endSent = active, next, floor, endOnly, false
	// The rewind that follows replays whatever a stall held back.
	b.cancelLocked("stall/" + id)
	b.fillLocked(id, st)
}

// fillLocked sends the gap event that covers next..floor, the seqs the
// control plane lacks and the buffer no longer holds, before anything
// else of the stream. It reports whether the stream may go on.
func (b *Bridge) fillLocked(id string, st *stream) bool {
	if st.endOnly || st.next > st.floor {
		return true
	}
	if !b.sendLocked(gapMessage(id, st.next, st.floor, time.Now())) {
		b.stallLocked(id, st)
		return false
	}
	st.next = st.floor + 1
	return true
}

// rewound handles the result of the rewind that follows a take-up. A
// rewind that failed (its ack could not be written) did not happen: the
// execution is stalled, and the retry replays it.
func (b *Bridge) rewound(id string, gen uint64, what string, err error) {
	if err == nil || errors.Is(err, executor.ErrUnknownExecution) {
		b.logErr(what, id, err)
		return
	}
	b.log.Warn("cannot rewind an execution; retrying", "message", what, "execution_id", id, "err", err, "retry_in", b.retry)
	b.mu.Lock()
	defer b.mu.Unlock()
	if st := b.streams[id]; b.gen == gen && st != nil {
		b.stallLocked(id, st)
	}
}

func (b *Bridge) ack(id string, seq uint64, endRecorded bool) {
	if err := b.ex.Ack(id, seq); err != nil {
		b.logErr("ack", id, err)
		return
	}
	if endRecorded {
		b.logErr("end recorded", id, b.ex.EndAcked(id))
	}
}

// ---- executor.Sender ---------------------------------------------------

// SendEvent forwards an event of an execution taken up on this connection,
// in seq order. It drops one the connection already carries, and one past
// the next seq: that comes from before a rewind, which replays it.
func (b *Bridge) SendEvent(id string, ev executor.Event) {
	msg := eventMessage(id, ev)
	b.mu.Lock()
	defer b.mu.Unlock()
	st := b.streams[id]
	if st == nil || st.mode != active || st.endOnly || !b.fillLocked(id, st) || ev.Last() < st.next || ev.Seq > st.next {
		return
	}
	if !b.sendLocked(msg) {
		b.stallLocked(id, st)
		return
	}
	st.next = ev.Last() + 1
}

// SendEnded forwards the end report of an execution taken up on this
// connection, once every event up to it went out on it, and once per
// take-up.
func (b *Bridge) SendEnded(id string, end executor.EndReport) {
	b.mu.Lock()
	defer b.mu.Unlock()
	st := b.streams[id]
	if st == nil || st.mode != active || st.endSent || !b.fillLocked(id, st) || (!st.endOnly && st.next <= end.LastSeq) {
		return
	}
	// From an instance other than the accepting one, the end is the
	// recovery end report (D-064): one this instance verified itself, or
	// the end an earlier instance on this machine recorded, relayed
	// unchanged. The control plane takes no other from it. Records from
	// another machine never reach here: the executor leaves them alone.
	if !b.sendLocked(endedMessage(id, end, st.endOnly)) {
		b.stallLocked(id, st)
		return
	}
	st.endSent = true
}

// SendApprovalAsked forwards a request waiting for a person, as a message
// of its own, for an execution taken up on this connection. The pump calls
// it right after the request's event; a new connection's take-up sends the
// pending ones again (askPending).
func (b *Bridge) SendApprovalAsked(id string, ev executor.Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sendAskedLocked(id, ev)
}

// sendAskedLocked sends a pending request, once its execution is active on
// this connection. One the queue refuses is not retried on its own: its
// event carries it too, and the next take-up asks again.
func (b *Bridge) sendAskedLocked(id string, ev executor.Event) {
	st := b.streams[id]
	if st == nil || st.mode != active || st.endOnly || ev.Approval == nil {
		return
	}
	if !b.sendLocked(askedMessage(id, ev)) {
		b.log.Warn("the connection's queue refused an approval request; its event carries it, and the next connection asks again",
			"execution_id", id, "approval_id", ev.Approval.ID)
	}
}

// stallLocked stops sending the execution's events until the retry, which
// replays them from the acknowledged seq.
func (b *Bridge) stallLocked(id string, st *stream) {
	st.mode = stalled
	gen := b.gen
	b.log.Warn("cannot send an execution's events now; replaying them shortly", "execution_id", id, "next_seq", st.next, "retry_in", b.retry)
	b.scheduleLocked("stall/"+id, func() {
		b.mu.Lock()
		resume := b.streams[id] == st && st.mode == stalled
		if resume {
			st.mode = active
			// A gap the stall held back goes first, even if no event
			// follows it; refused again, it stalls again.
			resume = b.fillLocked(id, st)
		}
		b.mu.Unlock()
		if resume {
			acked, _ := b.ex.Acked(id)
			b.rewound(id, gen, "replay", b.ex.Replay(id))
			b.askPending(id, gen, acked)
		}
	})
}
