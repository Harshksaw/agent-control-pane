//go:build unix

package runbridge_test

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/runbridge"
)

// manualTimers is an AfterFunc whose retries fire only when the test says,
// and that counts the retries stopped.
type manualTimers struct {
	fired   chan func()
	stopped atomic.Int32
}

func newManualTimers() *manualTimers { return &manualTimers{fired: make(chan func(), 16)} }

func (m *manualTimers) after(_ time.Duration, f func()) func() bool {
	m.fired <- f
	return func() bool { m.stopped.Add(1); return true }
}

// next waits for the next retry to be scheduled and returns what fires it.
func (m *manualTimers) next(t *testing.T) func() {
	t.Helper()
	select {
	case f := <-m.fired:
		return f
	case <-time.After(30 * time.Second):
		t.Fatal("no retry was scheduled")
		return nil
	}
}

func waitEnded(t *testing.T, q *fakeQueue) {
	t.Helper()
	select {
	case <-q.ended:
	case <-time.After(30 * time.Second):
		t.Fatalf("no end; the queue took %d messages", len(q.snapshot()))
	}
}

// M1. The acceptance was lost on the first connection, so the control
// plane both answers continue and re-sends the dispatch on the next. The
// continue's events may go out before the acceptance; the acceptance is
// then followed by the whole stream again, from the acknowledged seq.
func TestAcceptanceIsFollowedByTheWholeStream(t *testing.T) {
	e := newEnv(t, runbridge.Options{})
	cp, c := e.connect()
	c.held(t)
	id := ids.New(ids.Execution)
	c.send(dispatch(id, e.repo, "scenario:tool"))
	c.recv(t)
	_, end := c.stream(t, id, 1)
	c.drop()

	c2 := cp.next(t)
	c2.held(t)
	c2.send(reply(id, executionv1.HeldExecutionsReply_ACTION_CONTINUE, 0))
	c2.stream(t, id, 1) // [held event ... end], no acceptance yet
	c2.send(dispatch(id, e.repo, "scenario:tool"))
	if m := c2.recv(t); m.GetExecutionAccepted() == nil {
		t.Fatalf("got %v, want the acceptance", m)
	}
	_, end2 := c2.stream(t, id, 1)
	if end2.GetLastSeq() != end.GetLastSeq() {
		t.Fatalf("end after the acceptance = %v", end2)
	}
}

// Each acceptance replays the execution, which may repeat what its pump
// had just sent: on one take-up each seq, and the end, go out once.
func TestEachSeqAndTheEndGoOutOnce(t *testing.T) {
	e := newEnv(t, runbridge.Options{})
	for range 5 {
		q := &fakeQueue{ended: make(chan struct{})}
		e.b.Connected(nil, q.send)
		id := ids.New(ids.Execution)
		e.b.Handle(dispatch(id, e.repo, "scenario:tool"))
		waitEnded(t, q)
		time.Sleep(100 * time.Millisecond)
		took := q.snapshot()
		checkContiguous(t, took, id)
		// The pump's repeat of the end, as a rewind racing it makes, is
		// not sent twice.
		e.b.SendEnded(id, executor.EndReport{LastSeq: took[len(took)-1].GetExecutionEnded().GetLastSeq()})
		if n := len(q.snapshot()); n != len(took) {
			t.Fatalf("the end went out again: %d messages, then %d", len(took), n)
		}
		e.b.Disconnected()
	}
}

// M2. A dispatch for an execution the control plane answered unknown for
// gets no answer, while it is still stopping and after (D-063).
func TestDispatchOfAForgottenExecutionIsNotAnswered(t *testing.T) {
	e := newEnv(t, runbridge.Options{})
	cp, c := e.connect()
	c.held(t)
	id := startWaiting(t, e, c)
	c.drop()
	c2 := cp.next(t)
	c2.held(t)
	c2.send(reply(id, executionv1.HeldExecutionsReply_ACTION_UNKNOWN, 0))
	c2.send(dispatch(id, e.repo, "scenario:tool"))
	c2.quiet(t)
	e.wait(id)
	c2.send(dispatch(id, e.repo, "scenario:tool"))
	c2.quiet(t)
}

// M4. A restarted worker (a new instance) sends only the end report of an
// execution the earlier instance accepted: the control plane takes no
// event from it.
func TestAnotherInstanceSendsOnlyTheEnd(t *testing.T) {
	e := newEnv(t, runbridge.Options{})
	q := &fakeQueue{ended: make(chan struct{})}
	e.b.Connected(nil, q.send)
	id := ids.New(ids.Execution)
	e.b.Handle(dispatch(id, e.repo, "scenario:tool"))
	waitEnded(t, q)
	e.b.Disconnected()

	e.restartAs("inst_b")
	q2 := &fakeQueue{ended: make(chan struct{})}
	e.b.Connected(nil, q2.send)
	e.b.Handle(reply(id, executionv1.HeldExecutionsReply_ACTION_CONTINUE, 0))
	waitEnded(t, q2)
	time.Sleep(100 * time.Millisecond)
	took := q2.snapshot()
	held := took[0].GetHeldExecutions().GetExecutions()
	if len(held) != 1 || held[0].GetExecutionId() != id || len(took) != 2 || took[1].GetExecutionEnded() == nil {
		t.Fatalf("the new instance sent %v, want HeldExecutions and the end alone", took)
	}
	// NIT-1: from another instance it is the recovery end report.
	if !took[1].GetExecutionEnded().GetRecovery() {
		t.Fatalf("end from the new instance = %v, want recovery set", took[1])
	}
	e.b.Disconnected()
}

// LOW-3 (b14). A restarted instance answers a repeat dispatch (not a
// continue) with the record's acceptance, naming the earlier instance, and
// then the end: only the end, as the recovery end report.
func TestRestartedInstanceAnswersARepeatDispatchWithTheEnd(t *testing.T) {
	e := newEnv(t, runbridge.Options{})
	q := &fakeQueue{ended: make(chan struct{})}
	e.b.Connected(nil, q.send)
	id := ids.New(ids.Execution)
	m := dispatch(id, e.repo, "scenario:tool")
	e.b.Handle(m)
	waitEnded(t, q)
	e.b.Disconnected()

	e.restartAs("inst_b")
	q2 := &fakeQueue{ended: make(chan struct{})}
	e.b.Connected(nil, q2.send)
	e.b.Handle(m)
	waitEnded(t, q2)
	time.Sleep(100 * time.Millisecond)
	took := q2.snapshot()
	if len(took) != 3 || took[1].GetExecutionAccepted().GetInstanceId() != instanceID ||
		took[1].GetExecutionAccepted().GetState() != executionv1.ExecutionAccepted_STATE_ENDED ||
		!took[2].GetExecutionEnded().GetRecovery() {
		t.Fatalf("the new instance sent %v, want HeldExecutions, the acceptance naming %s, and the recovery end", took, instanceID)
	}
	e.b.Disconnected()
}

// LOW-3 (b4, b5). Work queued on one connection does not answer on the
// next: a dispatch and an answer that wait in the queue while the
// connection changes are dropped, and the control plane sends them again.
func TestWorkFromAnEarlierConnectionIsDropped(t *testing.T) {
	e := newEnv(t, runbridge.Options{})
	q := &fakeQueue{ended: make(chan struct{})}
	e.b.Connected(nil, q.send)
	held := ids.New(ids.Execution)
	e.b.Handle(dispatch(held, e.repo, "scenario:tool"))
	waitEnded(t, q)

	release := make(chan struct{})
	e.b.EnqueueForTest(func() { <-release })
	e.b.Handle(dispatch(ids.New(ids.Execution), e.repo, "scenario:tool"))
	e.b.Handle(reply(held, executionv1.HeldExecutionsReply_ACTION_CONTINUE, 0))
	e.b.Disconnected()
	q2 := &fakeQueue{ended: make(chan struct{})}
	e.b.Connected(nil, q2.send)
	close(release)
	time.Sleep(300 * time.Millisecond)
	if took := q2.snapshot(); len(took) != 1 || took[0].GetHeldExecutions() == nil {
		t.Fatalf("the new connection took %v, want HeldExecutions alone", took)
	}
	e.b.Disconnected()
}

// LOW-1. Acks waiting in the queue are merged per execution: the highest
// seq, and end_recorded if any said it.
func TestQueuedAcksAreMerged(t *testing.T) {
	e := newEnv(t, runbridge.Options{})
	q := &fakeQueue{ended: make(chan struct{})}
	e.b.Connected(nil, q.send)
	id := ids.New(ids.Execution)
	e.b.Handle(dispatch(id, e.repo, "scenario:tool"))
	waitEnded(t, q)
	release := make(chan struct{})
	e.b.EnqueueForTest(func() { <-release })
	e.b.Handle(ack(id, 2, false))
	e.b.Handle(ack(id, 5, false))
	e.b.Handle(ack(id, 3, true))
	close(release)
	waitFor(t, func() bool { return len(e.ex().Held()) == 0 })
	if a, _ := e.ex().Acked(id); a != 5 {
		t.Fatalf("acked = %d, want 5", a)
	}
	e.b.Disconnected()
}

// LOW-3 (b12), NIT-3. A dispatch the queue refuses gets one retry however
// often it is re-sent, and an acceptance for it cancels the retry.
func TestOneRetryPerDispatchCancelledByItsAcceptance(t *testing.T) {
	timers := newManualTimers()
	e := newEnv(t, runbridge.Options{AfterFunc: timers.after})
	refusals := 2
	q := &fakeQueue{ended: make(chan struct{}), refuse: func(_ int, m *workerv1.WorkerMessage) bool {
		if m.GetExecutionAccepted() != nil && refusals > 0 {
			refusals--
			return true
		}
		return false
	}}
	e.b.Connected(nil, q.send)
	id := ids.New(ids.Execution)
	m := dispatch(id, e.repo, "scenario:tool")
	e.b.Handle(m)
	e.b.Handle(m)
	timers.next(t)
	waitFor(t, func() bool { q.mu.Lock(); defer q.mu.Unlock(); return refusals == 0 })
	time.Sleep(100 * time.Millisecond)
	if n := len(timers.fired); n != 0 {
		t.Fatalf("%d more retries for the same dispatch", n)
	}
	e.b.Handle(m) // accepted now
	waitEnded(t, q)
	if n := timers.stopped.Load(); n != 1 {
		t.Fatalf("%d retries stopped, want the dispatch's", n)
	}
	e.b.Disconnected()
}

// M4. The end report never goes before every event up to it.
func TestEndNeverGoesBeforeItsEvents(t *testing.T) {
	e := newEnv(t, runbridge.Options{})
	q := &fakeQueue{ended: make(chan struct{})}
	e.b.Connected(nil, q.send)
	id := ids.New(ids.Execution)
	e.b.Handle(dispatch(id, e.repo, "scenario:wait file="+filepath.Join(t.TempDir(), "never")))
	waitFor(t, func() bool { return len(q.snapshot()) >= 4 }) // held, accepted, started, tool call
	e.b.SendEnded(id, executor.EndReport{LastSeq: 100})
	time.Sleep(50 * time.Millisecond)
	for _, m := range q.snapshot() {
		if m.GetExecutionEnded() != nil {
			t.Fatalf("an end with last seq 100 went after seq %d", len(q.snapshot())-2)
		}
	}
	e.b.Disconnected()
}

// M4. Nothing goes before HeldExecutions: a dispatch that arrives while
// the queue refused it is answered only after the HeldExecutions retry.
func TestNothingPrecedesHeldExecutions(t *testing.T) {
	timers := newManualTimers()
	e := newEnv(t, runbridge.Options{AfterFunc: timers.after})
	refusedHeld := false
	q := &fakeQueue{ended: make(chan struct{}), refuse: func(_ int, m *workerv1.WorkerMessage) bool {
		if m.GetHeldExecutions() != nil && !refusedHeld {
			refusedHeld = true
			return true
		}
		return false
	}}
	e.b.Connected(nil, q.send)
	fireHeld := timers.next(t)
	id := ids.New(ids.Execution)
	e.b.Handle(dispatch(id, e.repo, "scenario:tool"))
	fireDispatch := timers.next(t)
	if took := q.snapshot(); len(took) != 0 {
		t.Fatalf("sent before HeldExecutions: %v", took)
	}
	fireHeld()
	waitFor(t, func() bool { return len(q.snapshot()) == 1 })
	fireDispatch()
	waitEnded(t, q)
	checkContiguous(t, q.snapshot(), id)
	e.b.Disconnected()
}

// M4. Events emitted while the acceptance is held back (the queue refused
// it) are sent after it.
func TestEventsHeldBackBeforeTheAcceptanceFollowIt(t *testing.T) {
	timers := newManualTimers()
	e := newEnv(t, runbridge.Options{AfterFunc: timers.after})
	refused := false
	q := &fakeQueue{ended: make(chan struct{}), refuse: func(_ int, m *workerv1.WorkerMessage) bool {
		if m.GetExecutionAccepted() != nil && !refused {
			refused = true
			return true
		}
		return false
	}}
	e.b.Connected(nil, q.send)
	id := ids.New(ids.Execution)
	e.b.Handle(dispatch(id, e.repo, "scenario:tool"))
	fire := timers.next(t)
	e.wait(id)
	time.Sleep(100 * time.Millisecond)
	if took := q.snapshot(); len(took) != 1 {
		t.Fatalf("before the acceptance the queue took %v", took)
	}
	fire()
	waitEnded(t, q)
	checkContiguous(t, q.snapshot(), id)
	e.b.Disconnected()
}

// M4, LOW-5. continue with a seq below what the control plane
// acknowledged before: the control plane takes only lc+1, and the buffer
// no longer holds lc+1..acked, so a gap covering them goes first, then the
// events from acked+1.
//
// Cases: events after the ack; a one-seq gap (lc = acked-1); and an ended
// execution whose every event was acknowledged, where only the gap and the
// end follow.
func TestContinueBelowTheAckResendsFromTheAck(t *testing.T) {
	cases := map[string]struct {
		acked func(last uint64) uint64
		lc    func(acked uint64) uint64
	}{
		"events after the ack": {func(uint64) uint64 { return 5 }, func(uint64) uint64 { return 2 }},
		"one-seq gap":          {func(uint64) uint64 { return 5 }, func(a uint64) uint64 { return a - 1 }},
		"everything acked":     {func(last uint64) uint64 { return last }, func(a uint64) uint64 { return a - 2 }},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, runbridge.Options{})
			cp, c := e.connect()
			c.held(t)
			id := ids.New(ids.Execution)
			c.send(dispatch(id, e.repo, "scenario:flood count=10"))
			c.recv(t)
			_, end := c.stream(t, id, 1)
			last := end.GetLastSeq()
			acked := tc.acked(last)
			c.send(ack(id, acked, false))
			waitFor(t, func() bool { a, _ := e.ex().Acked(id); return a == acked })
			c.drop()
			c2 := cp.next(t)
			c2.held(t)
			lc := tc.lc(acked)
			c2.send(reply(id, executionv1.HeldExecutionsReply_ACTION_CONTINUE, lc))
			evs, end2 := c2.stream(t, id, lc+1)
			if g := evs[0].GetGap(); g == nil || evs[0].GetSeq() != lc+1 || g.GetCoversFrom() != lc+1 || g.GetCoversTo() != acked {
				t.Fatalf("first event = %v, want a gap covering %d..%d", evs[0], lc+1, acked)
			}
			if uint64(len(evs)) != last-acked+1 || end2.GetLastSeq() != last {
				t.Fatalf("resent %d events up to %d", len(evs), end2.GetLastSeq())
			}
		})
	}
}

// M4. Taking an execution up again cancels its pending stall retry: the
// rewind that follows replays what the stall held back.
func TestTakeUpCancelsTheStallRetry(t *testing.T) {
	timers := newManualTimers()
	e := newEnv(t, runbridge.Options{AfterFunc: timers.after})
	refused := false
	q := &fakeQueue{ended: make(chan struct{}), refuse: func(_ int, m *workerv1.WorkerMessage) bool {
		if ev := m.GetExecutionEvent(); ev != nil && ev.GetSeq() == 3 && !refused {
			refused = true
			return true
		}
		return false
	}}
	e.b.Connected(nil, q.send)
	id := ids.New(ids.Execution)
	m := dispatch(id, e.repo, "scenario:tool")
	e.b.Handle(m)
	timers.next(t) // the stall's retry, never fired
	e.b.Handle(m)  // a repeat dispatch takes it up again
	waitEnded(t, q)
	if n := timers.stopped.Load(); n != 1 {
		t.Fatalf("%d retries stopped, want the stall's", n)
	}
	e.b.Disconnected()
}

// L2. A rewind that fails (the ack cannot be written) stalls the
// execution, and the retry replays it.
func TestFailedRewindIsRetried(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes into a read-only folder")
	}
	timers := newManualTimers()
	e := newEnv(t, runbridge.Options{AfterFunc: timers.after})
	q := &fakeQueue{ended: make(chan struct{})}
	e.b.Connected(nil, q.send)
	id := ids.New(ids.Execution)
	e.b.Handle(dispatch(id, e.repo, "scenario:tool"))
	waitEnded(t, q)
	e.b.Disconnected()

	dir := filepath.Join(e.cfg.StateDir, "executions", id)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	q2 := &fakeQueue{ended: make(chan struct{})}
	e.b.Connected(nil, q2.send)
	e.b.Handle(reply(id, executionv1.HeldExecutionsReply_ACTION_CONTINUE, 3))
	fire := timers.next(t)
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	fire()
	waitEnded(t, q2)
	took := q2.snapshot()
	if len(took) != 4 || took[1].GetExecutionEvent().GetSeq() != 4 || took[2].GetExecutionEvent().GetSeq() != 5 {
		t.Fatalf("after the retry the queue took %v, want HeldExecutions, seqs 4 and 5, and the end", took)
	}
	e.b.Disconnected()
}

// A gap the queue refused goes out at the stall's retry even when no
// event follows it: a running execution whose every event is acknowledged,
// continued from below the ack.
func TestRefusedGapIsSentAtTheRetry(t *testing.T) {
	timers := newManualTimers()
	e := newEnv(t, runbridge.Options{AfterFunc: timers.after})
	q := &fakeQueue{ended: make(chan struct{})}
	e.b.Connected(nil, q.send)
	id := ids.New(ids.Execution)
	e.b.Handle(dispatch(id, e.repo, "scenario:wait file="+filepath.Join(t.TempDir(), "never")))
	waitFor(t, func() bool { return len(q.snapshot()) >= 4 }) // held, accepted, started, tool call
	e.b.Handle(ack(id, 2, false))
	waitFor(t, func() bool { a, _ := e.ex().Acked(id); return a == 2 })
	e.b.Disconnected()

	refused := false
	q2 := &fakeQueue{ended: make(chan struct{}), refuse: func(_ int, m *workerv1.WorkerMessage) bool {
		if m.GetExecutionEvent().GetGap() != nil && !refused {
			refused = true
			return true
		}
		return false
	}}
	e.b.Connected(nil, q2.send)
	e.b.Handle(reply(id, executionv1.HeldExecutionsReply_ACTION_CONTINUE, 0))
	fire := timers.next(t)
	if took := q2.snapshot(); len(took) != 1 {
		t.Fatalf("before the retry the queue took %v", took)
	}
	fire()
	waitFor(t, func() bool { return len(q2.snapshot()) == 2 })
	g := q2.snapshot()[1].GetExecutionEvent()
	if g.GetSeq() != 1 || g.GetGap().GetCoversFrom() != 1 || g.GetGap().GetCoversTo() != 2 {
		t.Fatalf("after the retry the queue took %v, want a gap covering 1..2", g)
	}
	e.b.Disconnected()
}
