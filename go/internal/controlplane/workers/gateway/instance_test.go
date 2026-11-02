package gateway_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

// expectClose reads until the connection closes and returns the close error.
func (w *testWorker) expectClose() websocket.CloseError {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		var msg workerv1.ControlPlaneMessage
		err := workerws.Read(ctx, w.conn, &msg)
		if err == nil {
			continue
		}
		var ce websocket.CloseError
		if !errors.As(err, &ce) {
			w.t.Fatalf("read: %v, want a close frame", err)
		}
		return ce
	}
}

// expectRefusedAsAnotherInstance checks a hello reply and the close after it.
func expectRefusedAsAnotherInstance(t *testing.T, w *testWorker, reply *workerv1.ControlPlaneMessage) {
	t.Helper()
	if r := reply.GetRejected(); r.GetReason() != workerv1.WorkerRejected_REASON_ANOTHER_INSTANCE_CONNECTED {
		t.Fatalf("reply = %v, want WorkerRejected{REASON_ANOTHER_INSTANCE_CONNECTED}", reply)
	}
	if ce := w.expectClose(); ce.Code != workerws.CloseRejected {
		t.Fatalf("after the refusal: close %v, want %d", ce, workerws.CloseRejected)
	}
}

// stillServes checks w's connection is live and its session open: a
// heartbeat is acked (a superseded session would be closed instead), and
// the registry reaches it.
func stillServes(t *testing.T, w *testWorker, reg *gateway.Registry, seq uint64) {
	t.Helper()
	w.write(w.heartbeat(seq))
	if ack := w.read().GetHeartbeatAck(); ack.GetSequence() != seq {
		t.Fatalf("heartbeat %d: got %v, want its ack", seq, ack)
	}
	if err := reg.Send(w.id, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionInput{
		SessionInput: &workerv1.SessionInput{SessionId: testSessionID, Data: []byte("x")},
	}}); err != nil {
		t.Fatalf("send: %v", err)
	}
	if w.read().GetSessionInput() == nil {
		t.Fatal("the registry did not reach the live connection")
	}
}

// A reconnect from the same instance replaces the connection, as before
// instance ids existed.
func TestSameInstanceReplacesTheConnection(t *testing.T) {
	tg, reg := startGateway(t, newFakeSessions(nil))
	id := ids.New(ids.Worker)
	old := dialInstance(t, tg, id, "inst_a")
	fresh := dialInstance(t, tg, id, "inst_a")
	if ce := old.expectClose(); ce.Code != workerws.CloseSessionEnded || !strings.HasPrefix(ce.Reason, "superseded") {
		t.Fatalf("old connection: %v, want close %d \"superseded…\"", ce, workerws.CloseSessionEnded)
	}
	stillServes(t, fresh, reg, 1)
	if _, ok := reg.InstanceConflict(id); ok {
		t.Fatal("a reconnect was recorded as a second copy")
	}
}

// A second copy of a worker is refused while the first is connected, and
// never replaces it or ends its session.
func TestAnotherInstanceIsRefusedWhileTheConnectionIsLive(t *testing.T) {
	tg, reg := startGateway(t, newFakeSessions(nil))
	id := ids.New(ids.Worker)
	first := dialInstance(t, tg, id, "inst_a")
	eventually(t, "the first instance to register", func() bool {
		got, ok := reg.Instance(id)
		return ok && got == "inst_a"
	})

	for i := range 3 {
		second, reply := helloAs(t, tg, id, "inst_b")
		expectRefusedAsAnotherInstance(t, second, reply)
		stillServes(t, first, reg, uint64(i+1))
	}
	if got, _ := reg.Instance(id); got != "inst_a" {
		t.Fatalf("live instance = %q, want inst_a", got)
	}
	c, ok := reg.InstanceConflict(id)
	if !ok || c.Refusals != 3 || c.RefusedInstanceID != "inst_b" || c.ConnectedInstanceID != "inst_a" {
		t.Fatalf("conflict = %+v %v, want three refusals of inst_b", c, ok)
	}
}

// The second copy gets in once the first says goodbye.
func TestAnotherInstanceGetsInAfterAGoodbye(t *testing.T) {
	fake := newFakeSessions(nil)
	tg, reg := startGateway(t, fake)
	id := ids.New(ids.Worker)
	first := dialInstance(t, tg, id, "inst_a")
	eventually(t, "the first instance to register", func() bool { _, ok := reg.Instance(id); return ok })
	second, reply := helloAs(t, tg, id, "inst_b")
	expectRefusedAsAnotherInstance(t, second, reply)

	_ = first.conn.Close(websocket.StatusNormalClosure, "worker shutting down")
	select {
	case <-fake.gone:
	case <-time.After(5 * time.Second):
		t.Fatal("the first connection never ended")
	}
	w := dialInstance(t, tg, id, "inst_b")
	stillServes(t, w, reg, 1)
	if _, ok := reg.InstanceConflict(id); ok {
		t.Fatal("the conflict outlived the connection it was with")
	}
}

// The second copy gets in once the first falls silent and the heartbeat
// timeout ends its connection, as after a crash or a partition.
func TestAnotherInstanceGetsInAfterTheHeartbeatTimeout(t *testing.T) {
	tg, reg := startGateway(t, newFakeSessions(nil))
	id := ids.New(ids.Worker)
	_ = dialInstance(t, tg, id, "inst_a") // never heartbeats again
	eventually(t, "the first instance to register", func() bool { _, ok := reg.Instance(id); return ok })

	start := time.Now()
	deadline := start.Add(10 * time.Second)
	refusals := 0
	for {
		w, reply := helloAs(t, tg, id, "inst_b")
		if reply.GetWelcome() != nil {
			w.welcome, w.sessionID = reply.GetWelcome(), reply.GetWelcome().GetWorkerSessionId()
			stillServes(t, w, reg, 1)
			break
		}
		expectRefusedAsAnotherInstance(t, w, reply)
		refusals++
		if time.Now().After(deadline) {
			t.Fatal("the second instance never got in")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if refusals == 0 {
		t.Fatal("the second instance got in before the first timed out")
	}
	// The gateway's session timeout is 3 s.
	if waited := time.Since(start); waited < 2*time.Second {
		t.Fatalf("got in after %v, before the heartbeat timeout", waited)
	}
}

func TestOverlongInstanceIDIsAnInvalidHello(t *testing.T) {
	tg, reg := startGateway(t, nil)
	id := ids.New(ids.Worker)
	w, reply := helloAs(t, tg, id, strings.Repeat("x", 65))
	if r := reply.GetRejected(); r.GetReason() != workerv1.WorkerRejected_REASON_INVALID_HELLO {
		t.Fatalf("reply = %v, want REASON_INVALID_HELLO", reply)
	}
	if ce := w.expectClose(); ce.Code != workerws.CloseRejected {
		t.Fatalf("close %v, want %d", ce, workerws.CloseRejected)
	}
	if _, ok := reg.Instance(id); ok {
		t.Fatal("the invalid hello was registered")
	}
}

// fakeExecutions records what the gateway hands the runs service.
type fakeExecutions struct {
	mu   sync.Mutex
	from []gateway.Sender
	got  chan *workerv1.WorkerMessage
}

func newFakeExecutions() *fakeExecutions {
	return &fakeExecutions{got: make(chan *workerv1.WorkerMessage, 16)}
}

func (f *fakeExecutions) FromWorker(_ context.Context, from gateway.Sender, msg *workerv1.WorkerMessage) {
	f.mu.Lock()
	f.from = append(f.from, from)
	f.mu.Unlock()
	f.got <- msg
}

func (f *fakeExecutions) senders() []gateway.Sender {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.from)
}

func dispatchMsg() *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_ExecutionDispatch{
		ExecutionDispatch: &executionv1.ExecutionDispatch{ExecutionId: "exec_x"},
	}}
}

// A recovery end report: the gateway does not judge which instance accepted
// the execution; that is the runs service's call.
func endedMsg() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ExecutionEnded{ExecutionEnded: &executionv1.ExecutionEnded{
		ExecutionId: "exec_x", Outcome: executionv1.Outcome_OUTCOME_CANCELLED,
		StopReason: executionv1.StopReason_STOP_REASON_WORKER_RESTARTED, Recovery: true,
	}}}
}

func TestWelcomeListsManagedRunsOnlyWithAnExecutionHandler(t *testing.T) {
	tg, _ := startGateway(t, newFakeSessions(nil))
	w := dialInstance(t, tg, ids.New(ids.Worker), "inst_a", workerws.FeatureManagedRuns)
	if f := w.welcome.GetFeatures(); slices.Contains(f, workerws.FeatureManagedRuns) {
		t.Fatalf("features = %v without an execution handler", f)
	}

	tg, _ = startGatewayWith(t, newFakeSessions(nil), newFakeExecutions())
	w = dialInstance(t, tg, ids.New(ids.Worker), "inst_a")
	if f := w.welcome.GetFeatures(); !slices.Contains(f, workerws.FeatureManagedRuns) || !slices.Contains(f, workerws.FeatureTerminalSessions) {
		t.Fatalf("features = %v, want terminal_sessions and managed_runs", f)
	}
}

// A worker that did not list managed_runs (every ro-worker today) is never
// sent an execution message, and its execution messages are not routed.
func TestWorkerWithoutManagedRunsIsNeverSentRuns(t *testing.T) {
	ex := newFakeExecutions()
	tg, reg := startGatewayWith(t, newFakeSessions(nil), ex)
	w := dialInstance(t, tg, ids.New(ids.Worker), "inst_a", "pty", "tmux")
	eventually(t, "the worker to register", func() bool { _, ok := reg.Instance(w.id); return ok })

	if err := reg.Send(w.id, dispatchMsg()); !errors.Is(err, gateway.ErrFeatureNotNegotiated) {
		t.Fatalf("dispatch: %v, want ErrFeatureNotNegotiated", err)
	}
	w.write(endedMsg())
	w.write(w.heartbeat(1))
	if ack := w.read().GetHeartbeatAck(); ack.GetSequence() != 1 {
		t.Fatalf("got %v, want only the heartbeat ack", ack)
	}
	if got := ex.senders(); len(got) != 0 {
		t.Fatalf("routed %d execution messages from a worker without managed_runs", len(got))
	}
}

func TestManagedRunsWorkerExchangesExecutionMessages(t *testing.T) {
	ex := newFakeExecutions()
	tg, reg := startGatewayWith(t, newFakeSessions(nil), ex)
	w := dialInstance(t, tg, ids.New(ids.Worker), "inst_a", workerws.FeatureManagedRuns)
	eventually(t, "the worker to register", func() bool { _, ok := reg.Instance(w.id); return ok })

	if err := reg.Send(w.id, dispatchMsg()); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if d := w.read().GetExecutionDispatch(); d.GetExecutionId() != "exec_x" {
		t.Fatalf("got %v, want the dispatch", d)
	}
	w.write(endedMsg())
	select {
	case m := <-ex.got:
		if !m.GetExecutionEnded().GetRecovery() {
			t.Fatalf("FromWorker got %v, want the recovery end report", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the end report never reached the execution handler")
	}
	want := gateway.Sender{WorkerID: w.id, InstanceID: "inst_a", WorkerSessionID: w.sessionID}
	if got := ex.senders(); !slices.Equal(got, []gateway.Sender{want}) {
		t.Fatalf("senders = %+v, want %+v", got, want)
	}
}

// A run as the run user goes only to a worker that listed
// isolation_run_user beside managed_runs (D-049); a host dispatch goes to
// either.
func TestRunUserDispatchGoesOnlyToAWorkerThatListedIt(t *testing.T) {
	tg, reg := startGatewayWith(t, newFakeSessions(nil), newFakeExecutions())
	runUser := func(isolation executionv1.Isolation) *workerv1.ControlPlaneMessage {
		m := dispatchMsg()
		m.GetExecutionDispatch().Isolation = isolation
		return m
	}

	plain := dialInstance(t, tg, ids.New(ids.Worker), "inst_a", workerws.FeatureManagedRuns)
	eventually(t, "the worker to register", func() bool { _, ok := reg.Instance(plain.id); return ok })
	if connected, ok := reg.RunUser(plain.id); !connected || ok {
		t.Fatalf("RunUser = %v, %v; want connected, not supported", connected, ok)
	}
	if err := reg.Send(plain.id, runUser(executionv1.Isolation_ISOLATION_RUN_USER)); !errors.Is(err, gateway.ErrFeatureNotNegotiated) {
		t.Fatalf("run-user dispatch: %v, want ErrFeatureNotNegotiated", err)
	}
	if err := reg.Send(plain.id, runUser(executionv1.Isolation_ISOLATION_HOST)); err != nil {
		t.Fatalf("host dispatch: %v", err)
	}
	if d := plain.read().GetExecutionDispatch(); d.GetIsolation() != executionv1.Isolation_ISOLATION_HOST {
		t.Fatalf("got %v, want the host dispatch", d)
	}

	// isolation_run_user without managed_runs means nothing.
	stray := dialInstance(t, tg, ids.New(ids.Worker), "inst_c", workerws.FeatureIsolationRunUser)
	eventually(t, "the worker to register", func() bool { _, ok := reg.Instance(stray.id); return ok })
	if _, ok := reg.RunUser(stray.id); ok {
		t.Fatal("RunUser without managed_runs")
	}

	able := dialInstance(t, tg, ids.New(ids.Worker), "inst_b", workerws.FeatureManagedRuns, workerws.FeatureIsolationRunUser)
	eventually(t, "the worker to register", func() bool { _, ok := reg.Instance(able.id); return ok })
	if connected, ok := reg.RunUser(able.id); !connected || !ok {
		t.Fatalf("RunUser = %v, %v; want connected and supported", connected, ok)
	}
	if err := reg.Send(able.id, runUser(executionv1.Isolation_ISOLATION_RUN_USER)); err != nil {
		t.Fatalf("run-user dispatch: %v", err)
	}
	if d := able.read().GetExecutionDispatch(); d.GetIsolation() != executionv1.Isolation_ISOLATION_RUN_USER {
		t.Fatalf("got %v, want the run-user dispatch", d)
	}
	if connected, _ := reg.RunUser(ids.New(ids.Worker)); connected {
		t.Fatal("RunUser of an unknown worker says connected")
	}
}

// A replaced connection's execution messages are dropped, like its session
// messages.
func TestReplacedConnectionCannotReportExecutions(t *testing.T) {
	ex := newFakeExecutions()
	tg, _ := startGatewayWith(t, nil, ex)
	id := ids.New(ids.Worker)
	old := dialInstance(t, tg, id, "inst_a", workerws.FeatureManagedRuns)
	fresh := dialInstance(t, tg, id, "inst_a", workerws.FeatureManagedRuns)
	if ce := old.expectClose(); ce.Code != workerws.CloseSessionEnded {
		t.Fatalf("old connection: %v, want close %d", ce, workerws.CloseSessionEnded)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = workerws.Write(ctx, old.conn, endedMsg())
	fresh.write(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_HeldExecutions{HeldExecutions: &executionv1.HeldExecutions{}}})
	select {
	case m := <-ex.got:
		if m.GetHeldExecutions() == nil {
			t.Fatalf("FromWorker got %v from the replaced connection", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the new connection's message never arrived")
	}
	if got := ex.senders(); len(got) != 1 || got[0].WorkerSessionID != fresh.sessionID {
		t.Fatalf("senders = %+v, want only the new connection", got)
	}
}
