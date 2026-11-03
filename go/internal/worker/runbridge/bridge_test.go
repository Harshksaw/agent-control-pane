//go:build unix

package runbridge_test

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/runbridge"
)

// A dispatch is accepted before any of its events, the events arrive in
// order with the end after them, end_recorded releases the execution, and
// a repeat dispatch is answered from the record.
func TestDispatchEventsAcksAndEnd(t *testing.T) {
	e := newEnv(t, runbridge.Options{})
	_, c := e.connect()
	if held := c.held(t); len(held) != 0 {
		t.Fatalf("held on a new worker = %v, want an empty list", held)
	}
	id := ids.New(ids.Execution)
	c.send(dispatch(id, e.repo, "scenario:tool"))
	acc := c.recv(t).GetExecutionAccepted()
	if acc.GetExecutionId() != id || acc.GetState() != executionv1.ExecutionAccepted_STATE_ACCEPTED || acc.GetInstanceId() != instanceID {
		t.Fatalf("accepted = %v", acc)
	}
	evs, end := c.stream(t, id, 1)
	st := evs[0].GetStarted()
	if st == nil || st.GetWorktreePath() == "" || st.GetBranch() != "ro/"+id || st.GetBaseCommit() == "" ||
		st.GetIsolation() != executionv1.Isolation_ISOLATION_HOST {
		t.Fatalf("first event = %v, want started with the worktree", evs[0])
	}
	if end.GetOutcome() != executionv1.Outcome_OUTCOME_SUCCEEDED || end.GetStopReason() != executionv1.StopReason_STOP_REASON_END_TURN ||
		end.GetDiff().GetBranch() != "ro/"+id {
		t.Fatalf("end = %v", end)
	}
	if held := e.ex().Held(); len(held) != 1 {
		t.Fatalf("held before the end is recorded = %+v", held)
	}

	c.send(ack(id, end.GetLastSeq(), true))
	waitFor(t, func() bool { return len(e.ex().Held()) == 0 })

	c.send(dispatch(id, e.repo, "scenario:tool"))
	again := c.recv(t).GetExecutionAccepted()
	if again.GetState() != executionv1.ExecutionAccepted_STATE_ENDED || again.GetInstanceId() != instanceID ||
		again.GetEnded().GetLastSeq() != end.GetLastSeq() {
		t.Fatalf("repeat dispatch = %v", again)
	}
	c.quiet(t)
}

// After a reconnect HeldExecutions goes first; continue replays from the
// control plane's seq exactly once, in order, then the end; and once the
// end is recorded the next connection holds nothing.
func TestReconnectContinueReplaysOnceInOrder(t *testing.T) {
	e := newEnv(t, runbridge.Options{})
	cp, c := e.connect()
	c.held(t)
	id := ids.New(ids.Execution)
	c.send(dispatch(id, e.repo, "scenario:flood count=20"))
	c.recv(t) // accepted
	all, end := c.stream(t, id, 1)
	if len(all) < 20 {
		t.Fatalf("%d events", len(all))
	}

	c.drop()
	c2 := cp.next(t)
	held := c2.held(t)
	if len(held) != 1 || held[0].GetExecutionId() != id || held[0].GetLastSeq() != end.GetLastSeq() ||
		held[0].GetState() != executionv1.ExecutionAccepted_STATE_ENDED {
		t.Fatalf("held = %v", held)
	}
	c2.send(reply(id, executionv1.HeldExecutionsReply_ACTION_CONTINUE, 5))
	again, end2 := c2.stream(t, id, 6)
	if uint64(len(again)) != end.GetLastSeq()-5 || end2.GetLastSeq() != end.GetLastSeq() {
		t.Fatalf("replayed %d events up to %d, want 6..%d", len(again), end2.GetLastSeq(), end.GetLastSeq())
	}
	c2.quiet(t)

	c2.send(ack(id, end.GetLastSeq(), true))
	waitFor(t, func() bool { return len(e.ex().Held()) == 0 })
	c2.drop()
	c3 := cp.next(t)
	if held := c3.held(t); len(held) != 0 {
		t.Fatalf("held after the end was recorded = %v", held)
	}
}

// startWaiting dispatches an execution whose agent waits until cancelled,
// and returns once its turn is under way.
func startWaiting(t *testing.T, e *env, c *cpConn) string {
	t.Helper()
	id := ids.New(ids.Execution)
	c.send(dispatch(id, e.repo, "scenario:wait file="+filepath.Join(t.TempDir(), "never")))
	if c.recv(t).GetExecutionAccepted() == nil {
		t.Fatal("not accepted")
	}
	for {
		ev := c.recv(t).GetExecutionEvent()
		if ev.GetToolCall() != nil {
			return id
		}
	}
}

// cancel, as the reconnect answer, stops the execution, and its events
// and end go out on the new connection.
func TestReconnectCancelStops(t *testing.T) {
	e := newEnv(t, runbridge.Options{})
	cp, c := e.connect()
	c.held(t)
	id := startWaiting(t, e, c)
	c.drop()
	c2 := cp.next(t)
	held := c2.held(t)
	if len(held) != 1 || held[0].GetState() != executionv1.ExecutionAccepted_STATE_RUNNING {
		t.Fatalf("held = %v", held)
	}
	c2.send(reply(id, executionv1.HeldExecutionsReply_ACTION_CANCEL, 0))
	_, end := c2.stream(t, id, 1)
	if end.GetOutcome() != executionv1.Outcome_OUTCOME_CANCELLED || end.GetStopReason() != executionv1.StopReason_STOP_REASON_CANCEL_REQUESTED {
		t.Fatalf("end = %v", end)
	}
	// A cancel repeated after the end changes nothing.
	c2.send(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_ExecutionCancel{ExecutionCancel: &executionv1.ExecutionCancel{ExecutionId: id}}})
	c2.send(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_ExecutionCancel{ExecutionCancel: &executionv1.ExecutionCancel{ExecutionId: ids.New(ids.Execution)}}})
	c2.quiet(t)
}

// unknown, as the reconnect answer, stops the execution and keeps its
// worktree; it is never reported, and once ended it is not held.
func TestReconnectUnknownStopsAndForgets(t *testing.T) {
	e := newEnv(t, runbridge.Options{})
	cp, c := e.connect()
	c.held(t)
	id := startWaiting(t, e, c)
	c.drop()
	c2 := cp.next(t)
	if held := c2.held(t); len(held) != 1 {
		t.Fatalf("held = %v", held)
	}
	c2.send(reply(id, executionv1.HeldExecutionsReply_ACTION_UNKNOWN, 0))
	rec := e.wait(id)
	if rec.End.StopReason != executor.StopUnknownExecution {
		t.Fatalf("end = %+v", rec.End)
	}
	if _, err := os.Stat(rec.Worktree); err != nil {
		t.Fatalf("worktree gone: %v", err)
	}
	waitFor(t, func() bool { return len(e.ex().Held()) == 0 })
	c2.quiet(t)

	c2.drop()
	c3 := cp.next(t)
	if held := c3.held(t); len(held) != 0 {
		t.Fatalf("held after unknown = %v", held)
	}
}

// Executions the reply does not mention stay held, and nothing is sent
// for them.
func TestUnansweredExecutionsStayHeldAndSilent(t *testing.T) {
	e := newEnv(t, runbridge.Options{})
	cp, c := e.connect()
	c.held(t)
	id := ids.New(ids.Execution)
	c.send(dispatch(id, e.repo, "scenario:tool"))
	c.recv(t)
	c.stream(t, id, 1)
	c.drop()
	c2 := cp.next(t)
	c2.held(t)
	c2.send(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_HeldExecutionsReply{HeldExecutionsReply: &executionv1.HeldExecutionsReply{}}})
	c2.quiet(t)
	if held := e.ex().Held(); len(held) != 1 {
		t.Fatalf("held = %+v", held)
	}
}

// Every refusal carries the protocol's reason.
func TestRefusalsAreTyped(t *testing.T) {
	e := newEnv(t, runbridge.Options{})
	_, c := e.connect()
	c.held(t)
	cases := map[string]struct {
		mutate func(*executionv1.ExecutionDispatch)
		want   executionv1.ExecutionRefused_Reason
	}{
		"bad id":         {func(d *executionv1.ExecutionDispatch) { d.ExecutionId = "exec_bad" }, executionv1.ExecutionRefused_REASON_INVALID},
		"no policy":      {func(d *executionv1.ExecutionDispatch) { d.Policy = 0 }, executionv1.ExecutionRefused_REASON_INVALID},
		"no isolation":   {func(d *executionv1.ExecutionDispatch) { d.Isolation = 0 }, executionv1.ExecutionRefused_REASON_INVALID},
		"no wall clock":  {func(d *executionv1.ExecutionDispatch) { d.Limits = nil }, executionv1.ExecutionRefused_REASON_INVALID},
		"no task":        {func(d *executionv1.ExecutionDispatch) { d.Task = "" }, executionv1.ExecutionRefused_REASON_INVALID},
		"container":      {func(d *executionv1.ExecutionDispatch) { d.Isolation = executionv1.Isolation_ISOLATION_CONTAINER }, executionv1.ExecutionRefused_REASON_ISOLATION_UNAVAILABLE},
		"run user":       {func(d *executionv1.ExecutionDispatch) { d.Isolation = executionv1.Isolation_ISOLATION_RUN_USER }, executionv1.ExecutionRefused_REASON_ISOLATION_UNAVAILABLE},
		"real agent":     {func(d *executionv1.ExecutionDispatch) { d.AgentType = "claude-code" }, executionv1.ExecutionRefused_REASON_ISOLATION_UNAVAILABLE},
		"no repo":        {func(d *executionv1.ExecutionDispatch) { d.Workspace.RepoPath = filepath.Join(t.TempDir(), "none") }, executionv1.ExecutionRefused_REASON_NO_SUCH_REPO},
		"unknown agent":  {func(d *executionv1.ExecutionDispatch) { d.Task = "unknown-agent" }, executionv1.ExecutionRefused_REASON_UNKNOWN_AGENT},
		"bad isolation":  {func(d *executionv1.ExecutionDispatch) { d.Isolation = 42 }, executionv1.ExecutionRefused_REASON_INVALID},
		"unknown policy": {func(d *executionv1.ExecutionDispatch) { d.Policy = 42 }, executionv1.ExecutionRefused_REASON_INVALID},
	}
	for name, tc := range cases {
		m := dispatch(ids.New(ids.Execution), e.repo, "scenario:tool")
		d := m.GetExecutionDispatch()
		tc.mutate(d)
		c.send(m)
		got := c.recv(t)
		r := got.GetExecutionRefused()
		if r == nil || r.GetExecutionId() != d.GetExecutionId() || r.GetReason() != tc.want || r.GetDetail() == "" {
			t.Errorf("%s: got %v, want refused as %s", name, got, tc.want)
		}
	}
	if e.ex().Busy() || len(e.ex().Held()) != 0 {
		t.Fatal("a refused dispatch left something behind")
	}
}

// fakeQueue is a connection's send function whose queue refuses what the
// test says, recording what it took.
type fakeQueue struct {
	mu     sync.Mutex
	took   []*workerv1.WorkerMessage
	calls  int
	refuse func(n int, m *workerv1.WorkerMessage) bool
	// ended is closed at the first end report; a test that must see one
	// alone checks what the queue took.
	ended     chan struct{}
	endedOnce sync.Once
}

func (q *fakeQueue) send(m *workerv1.WorkerMessage) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.calls++
	if q.refuse != nil && q.refuse(q.calls, m) {
		return false
	}
	q.took = append(q.took, m)
	if m.GetExecutionEnded() != nil {
		q.endedOnce.Do(func() { close(q.ended) })
	}
	return true
}

func (q *fakeQueue) snapshot() []*workerv1.WorkerMessage {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]*workerv1.WorkerMessage(nil), q.took...)
}

// checkContiguous checks that the queue took HeldExecutions, then the
// acceptance, then every seq exactly once in order, then the end.
func checkContiguous(t *testing.T, took []*workerv1.WorkerMessage, id string) {
	t.Helper()
	if len(took) < 3 || took[0].GetHeldExecutions() == nil || took[1].GetExecutionAccepted() == nil {
		t.Fatalf("queue took %d messages, starting %v", len(took), took[:min(2, len(took))])
	}
	next := uint64(1)
	for _, m := range took[2 : len(took)-1] {
		ev := m.GetExecutionEvent()
		if ev == nil || ev.GetExecutionId() != id || ev.GetSeq() != next {
			t.Fatalf("got %v, want seq %d", m, next)
		}
		next++
	}
	if end := took[len(took)-1].GetExecutionEnded(); end == nil || end.GetLastSeq() != next-1 {
		t.Fatalf("last = %v, want the end after seq %d", took[len(took)-1], next-1)
	}
}

// A send the queue refuses stalls the execution, which is replayed from
// its acknowledged seq: the control plane still gets every seq once, in
// order, then the end, whatever the queue refused (the acceptance and the
// end included).
func TestFullQueueReplaysContiguously(t *testing.T) {
	e := newEnv(t, runbridge.Options{Retry: 5 * time.Millisecond})
	q := &fakeQueue{ended: make(chan struct{}), refuse: func(n int, m *workerv1.WorkerMessage) bool {
		return m.GetHeldExecutions() == nil && n%3 == 0
	}}
	e.b.Connected(nil, q.send)
	id := ids.New(ids.Execution)
	e.b.Handle(dispatch(id, e.repo, "scenario:flood count=60"))
	select {
	case <-q.ended:
	case <-time.After(30 * time.Second):
		t.Fatalf("no end; took %d messages", len(q.snapshot()))
	}
	checkContiguous(t, q.snapshot(), id)
	e.b.Disconnected()
}

// The replay waits for the retry timer, which is injectable.
func TestStallWaitsForTheRetryTimer(t *testing.T) {
	timers := make(chan func(), 16)
	e := newEnv(t, runbridge.Options{AfterFunc: func(_ time.Duration, f func()) func() bool {
		timers <- f
		return func() bool { return true }
	}})
	refused := false
	q := &fakeQueue{ended: make(chan struct{}), refuse: func(_ int, m *workerv1.WorkerMessage) bool {
		// The first event with seq 3 is refused, once.
		if ev := m.GetExecutionEvent(); ev != nil && ev.GetSeq() == 3 && !refused {
			refused = true
			return true
		}
		return false
	}}
	e.b.Connected(nil, q.send)
	id := ids.New(ids.Execution)
	e.b.Handle(dispatch(id, e.repo, "scenario:tool"))
	var fire func()
	select {
	case fire = <-timers:
	case <-time.After(30 * time.Second):
		t.Fatal("no retry was scheduled")
	}
	e.wait(id)
	time.Sleep(100 * time.Millisecond)
	took := q.snapshot()
	if last := took[len(took)-1].GetExecutionEvent(); last == nil || last.GetSeq() != 2 {
		t.Fatalf("before the retry the queue took up to %v, want seq 2", took[len(took)-1])
	}
	fire()
	select {
	case <-q.ended:
	case <-time.After(30 * time.Second):
		t.Fatal("no end after the retry")
	}
	checkContiguous(t, q.snapshot(), id)
}

// Between connections nothing is sent, and a new connection sends
// HeldExecutions before anything else.
func TestNothingIsSentBetweenConnections(t *testing.T) {
	e := newEnv(t, runbridge.Options{})
	q := &fakeQueue{ended: make(chan struct{})}
	e.b.Connected(nil, q.send)
	id := ids.New(ids.Execution)
	e.b.Handle(dispatch(id, e.repo, "scenario:wait file="+filepath.Join(t.TempDir(), "never")))
	waitFor(t, func() bool { return len(q.snapshot()) >= 3 }) // held, accepted, started
	e.b.Disconnected()
	n := len(q.snapshot())
	if err := e.ex().Cancel(id); err != nil {
		t.Fatal(err)
	}
	e.wait(id)
	time.Sleep(100 * time.Millisecond)
	if got := len(q.snapshot()); got != n {
		t.Fatalf("sent %d messages while disconnected", got-n)
	}
	q2 := &fakeQueue{ended: make(chan struct{})}
	e.b.Connected(nil, q2.send)
	time.Sleep(100 * time.Millisecond)
	took := q2.snapshot()
	if len(took) != 1 || len(took[0].GetHeldExecutions().GetExecutions()) != 1 {
		t.Fatalf("new connection took %v, want HeldExecutions alone", took)
	}
	e.b.Disconnected()
}

// RunUser and Busy pass through, for the hello and for updates.
func TestRunUserAndBusyPassThrough(t *testing.T) {
	e := newEnv(t, runbridge.Options{})
	if e.b.RunUser() || e.b.Busy() {
		t.Fatal("run user or busy on an idle executor without a run user")
	}
	q := &fakeQueue{ended: make(chan struct{})}
	e.b.Connected(nil, q.send)
	id := ids.New(ids.Execution)
	e.b.Handle(dispatch(id, e.repo, "scenario:wait file="+filepath.Join(t.TempDir(), "never")))
	waitFor(t, e.b.Busy)
	e.b.Handle(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_ExecutionCancel{ExecutionCancel: &executionv1.ExecutionCancel{ExecutionId: id}}})
	e.wait(id)
	if e.b.Busy() {
		t.Fatal("busy after the end")
	}
	e.b.Disconnected()
}

// The revoke path stops every execution for StopRevoked.
func TestShutdownStopsForTheReasonGiven(t *testing.T) {
	e := newEnv(t, runbridge.Options{})
	q := &fakeQueue{ended: make(chan struct{})}
	e.b.Connected(nil, q.send)
	id := ids.New(ids.Execution)
	e.b.Handle(dispatch(id, e.repo, "scenario:wait file="+filepath.Join(t.TempDir(), "never")))
	waitFor(t, func() bool { r, _ := e.ex().Record(id); return r.State == executor.StateRunning && r.SessionID != "" })
	e.b.Disconnected()
	if err := e.b.Shutdown(executor.StopRevoked); err != nil {
		t.Fatal(err)
	}
	rec, _ := e.ex().Record(id)
	if rec.End == nil || rec.End.StopReason != executor.StopRevoked {
		t.Fatalf("end = %+v", rec.End)
	}
}
