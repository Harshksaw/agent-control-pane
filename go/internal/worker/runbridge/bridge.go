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
//     on (D-063), and applies acks, end_recorded and cancels.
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

	// The work queue: what the control plane sent, and retries, applied
	// in order by run.
	qmu      sync.Mutex
	queue    []func()
	wake     chan struct{}
	quit     chan struct{}
	quitOnce sync.Once
	done     chan struct{}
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
		streams: map[string]*stream{}, timers: map[string]*timer{},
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
	b.qmu.Unlock()
	select {
	case b.wake <- struct{}{}:
	default:
	}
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
	case *workerv1.ControlPlaneMessage_ExecutionEventsAck:
		// What the control plane stored holds whichever connection said so.
		b.ack(body.ExecutionEventsAck)
	case *workerv1.ControlPlaneMessage_ExecutionCancel:
		id := body.ExecutionCancel.GetExecutionId()
		b.logErr("cancel", id, b.ex.Cancel(id))
	case *workerv1.ControlPlaneMessage_ApprovalDecision:
		// TODO(A7): apply it to the pending request.
		b.log.Info("ignoring an approval decision: approvals are not wired yet (plan task A7)",
			"execution_id", body.ApprovalDecision.GetExecutionId(), "approval_id", body.ApprovalDecision.GetApprovalId())
	default:
		b.log.Debug("ignoring an unknown execution message", "body", fmt.Sprintf("%T", msg.GetBody()))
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
	b.takeUpLocked(id, acked+1, r.InstanceID != b.instance)
	b.mu.Unlock()
	b.rewound(id, gen, "dispatch", b.ex.Replay(id))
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
			b.log.Warn("the control plane holds less than it acknowledged before; resending from the acknowledged seq",
				"execution_id", id, "last_contiguous_seq", lc, "acked_seq", acked)
		}
		if !b.takeUp(id, gen, max(lc, acked)+1, endOnly) {
			return
		}
		b.rewound(id, gen, "continue", b.ex.Resume(id, lc))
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
		if !b.takeUp(id, gen, acked+1, endOnly) {
			return
		}
		b.rewound(id, gen, "cancel", b.ex.Replay(id))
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

// takeUp starts an execution's stream on connection gen at seq next, and
// says whether that connection is still the current one. The caller then
// rewinds the executor (Resume or Replay), whose replay starts at or
// before next.
func (b *Bridge) takeUp(id string, gen, next uint64, endOnly bool) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.gen != gen {
		return false
	}
	b.takeUpLocked(id, next, endOnly)
	return true
}

func (b *Bridge) takeUpLocked(id string, next uint64, endOnly bool) {
	st := b.streams[id]
	if st == nil {
		st = &stream{}
		b.streams[id] = st
	}
	st.mode, st.next, st.endOnly, st.endSent = active, next, endOnly, false
	// The rewind that follows replays whatever a stall held back.
	b.cancelLocked("stall/" + id)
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

func (b *Bridge) ack(a *executionv1.ExecutionEventsAck) {
	id := a.GetExecutionId()
	if err := b.ex.Ack(id, a.GetLastContiguousSeq()); err != nil {
		b.logErr("ack", id, err)
		return
	}
	if a.GetEndRecorded() {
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
	if st == nil || st.mode != active || st.endOnly || ev.Last() < st.next || ev.Seq > st.next {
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
	msg := endedMessage(id, end)
	b.mu.Lock()
	defer b.mu.Unlock()
	st := b.streams[id]
	if st == nil || st.mode != active || st.endSent || (!st.endOnly && st.next <= end.LastSeq) {
		return
	}
	if !b.sendLocked(msg) {
		b.stallLocked(id, st)
		return
	}
	st.endSent = true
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
		}
		b.mu.Unlock()
		if resume {
			b.rewound(id, gen, "replay", b.ex.Replay(id))
		}
	})
}
