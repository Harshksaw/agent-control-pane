package gateway_test

import (
	"errors"
	"testing"
	"time"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
)

func TestSendToAnOfflineWorker(t *testing.T) {
	reg := gateway.NewRegistry()
	err := reg.Send("worker_x", &workerv1.ControlPlaneMessage{})
	if !errors.Is(err, gateway.ErrWorkerOffline) {
		t.Fatalf("err = %v, want ErrWorkerOffline", err)
	}
}

// A reconnect registers a new connection before the old one has finished
// closing. The old one's cleanup must not remove the new entry or report the
// worker gone, and the old connection is retired.
func TestNewerConnectionReplacesOlder(t *testing.T) {
	reg := gateway.NewRegistry()
	oldQ, newQ := gateway.NewOutboundForTest(4), gateway.NewOutboundForTest(4)

	unregisterOld := reg.Register("worker_x", oldQ)
	unregisterNew := reg.Register("worker_x", newQ)
	select {
	case <-oldQ.Retired():
	default:
		t.Fatal("the replaced connection was not retired")
	}
	select {
	case <-newQ.Retired():
		t.Fatal("the new connection was retired")
	default:
	}

	unregisterOld(func() { t.Fatal("gone ran for a replaced connection") })

	if err := reg.Send("worker_x", &workerv1.ControlPlaneMessage{}); err != nil {
		t.Fatalf("send after old cleanup: %v, want the new connection to remain", err)
	}
	if newQ.Len() != 1 || oldQ.Len() != 0 {
		t.Fatalf("queued old=%d new=%d, want the message on the new connection", oldQ.Len(), newQ.Len())
	}

	gone := 0
	unregisterNew(func() { gone++ })
	if gone != 1 {
		t.Fatalf("gone ran %d times for the live connection, want 1", gone)
	}
	if err := reg.Send("worker_x", &workerv1.ControlPlaneMessage{}); !errors.Is(err, gateway.ErrWorkerOffline) {
		t.Fatalf("err = %v, want ErrWorkerOffline", err)
	}
}

// Only the current generation may route: a message from a replaced
// connection is dropped, even if it was read before the old one closed.
func TestReplacedConnectionCannotRoute(t *testing.T) {
	reg := gateway.NewRegistry()
	oldQ, newQ := gateway.NewOutboundForTest(4), gateway.NewOutboundForTest(4)
	reg.Register("worker_x", oldQ)
	reg.Register("worker_x", newQ)

	if reg.RouteForTest("worker_x", oldQ, func() { t.Fatal("routed a message from the replaced connection") }) {
		t.Fatal("route reported success for the replaced connection")
	}
	ran := false
	if !reg.RouteForTest("worker_x", newQ, func() { ran = true }) || !ran {
		t.Fatal("the current connection could not route")
	}
}

// A new connection cannot register while the old one is still announcing
// that the worker has gone, so viewers see "offline" before the reconnect.
func TestRegisterWaitsForTheOldConnectionsGoodbye(t *testing.T) {
	reg := gateway.NewRegistry()
	unregisterOld := reg.Register("worker_x", gateway.NewOutboundForTest(4))

	inGone, release := make(chan struct{}), make(chan struct{})
	go unregisterOld(func() {
		close(inGone)
		<-release
	})
	<-inGone

	registered := make(chan struct{})
	go func() {
		reg.Register("worker_x", gateway.NewOutboundForTest(4))
		close(registered)
	}()
	select {
	case <-registered:
		t.Fatal("the new connection registered while the old one was still saying goodbye")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case <-registered:
	case <-time.After(5 * time.Second):
		t.Fatal("the new connection never registered")
	}
}

func TestFullQueueIsReportedNotBlocked(t *testing.T) {
	reg := gateway.NewRegistry()
	reg.Register("worker_x", gateway.NewOutboundForTest(1))
	_ = reg.Send("worker_x", &workerv1.ControlPlaneMessage{})
	if err := reg.Send("worker_x", &workerv1.ControlPlaneMessage{}); !errors.Is(err, gateway.ErrQueueFull) {
		t.Fatalf("err = %v, want ErrQueueFull", err)
	}
}

// Admit runs open and registers under one lock: a failing open registers
// nothing, and a second Admit waits until the first has registered.
func TestAdmitOpensAndRegistersAsOneStep(t *testing.T) {
	reg := gateway.NewRegistry()
	if _, err := reg.Admit("worker_x", gateway.NewOutboundForTest(1), func() error { return errors.New("refused") }); err == nil {
		t.Fatal("a failing open still admitted")
	}
	if err := reg.Send("worker_x", &workerv1.ControlPlaneMessage{}); !errors.Is(err, gateway.ErrWorkerOffline) {
		t.Fatalf("after a failed admit: send = %v, want offline", err)
	}

	first, second := gateway.NewOutboundForTest(4), gateway.NewOutboundForTest(4)
	inOpen := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = reg.Admit("worker_x", first, func() error { close(inOpen); <-release; return nil })
	}()
	<-inOpen
	secondDone := make(chan struct{})
	go func() {
		defer close(secondDone)
		_, _ = reg.Admit("worker_x", second, func() error { return nil })
	}()
	select {
	case <-secondDone:
		t.Fatal("a second admit ran while the first was still opening")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	<-done
	<-secondDone
	// Registered in open order: the second replaced the first.
	select {
	case <-first.Retired():
	default:
		t.Fatal("the first connection was not retired by the second")
	}
}

// A connection from another instance of the worker is refused while the live
// one stands: open never runs (so no session is superseded), nothing is
// replaced, and the refusal is recorded until the live connection ends.
func TestAdmitRefusesAnotherInstance(t *testing.T) {
	reg := gateway.NewRegistry()
	first := gateway.NewOutboundForInstance(4, "inst_a", false)
	unregisterFirst, err := reg.Admit("worker_x", first, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		second := gateway.NewOutboundForInstance(4, "inst_b", false)
		if _, err := reg.Admit("worker_x", second, func() error { t.Fatal("open ran for another instance"); return nil }); !errors.Is(err, gateway.ErrAnotherInstance) {
			t.Fatalf("admit another instance: %v, want ErrAnotherInstance", err)
		}
	}
	select {
	case <-first.Retired():
		t.Fatal("the live connection was retired by another instance")
	default:
	}
	if id, ok := reg.Instance("worker_x"); !ok || id != "inst_a" {
		t.Fatalf("instance = %q %v, want inst_a", id, ok)
	}
	c, ok := reg.InstanceConflict("worker_x")
	if !ok || c.ConnectedInstanceID != "inst_a" || c.RefusedInstanceID != "inst_b" || c.Refusals != 2 || c.LastRefusedAt.IsZero() {
		t.Fatalf("conflict = %+v %v, want two refusals of inst_b against inst_a", c, ok)
	}

	// The same instance reconnecting is admitted and replaces the
	// connection, and keeps the conflict: the other copy is still out there.
	again := gateway.NewOutboundForInstance(4, "inst_a", false)
	unregisterAgain, err := reg.Admit("worker_x", again, func() error { return nil })
	if err != nil {
		t.Fatalf("same instance: %v", err)
	}
	<-first.Retired()
	unregisterFirst(nil)
	if _, ok := reg.InstanceConflict("worker_x"); !ok {
		t.Fatal("a replaced connection's cleanup cleared the conflict")
	}

	// Once the live connection ends, the other instance gets in.
	unregisterAgain(nil)
	if _, ok := reg.InstanceConflict("worker_x"); ok {
		t.Fatal("the conflict outlived the live connection")
	}
	if _, err := reg.Admit("worker_x", gateway.NewOutboundForInstance(4, "inst_b", false), func() error { return nil }); err != nil {
		t.Fatalf("another instance after the live connection ended: %v", err)
	}
}

// A hello without an instance id (an older ro-worker) matches only another
// without one, so it cannot push out an instance that has one, nor the
// reverse.
func TestEmptyInstanceMatchesOnlyEmpty(t *testing.T) {
	reg := gateway.NewRegistry()
	if _, err := reg.Admit("worker_x", gateway.NewOutboundForInstance(4, "", false), func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Admit("worker_x", gateway.NewOutboundForInstance(4, "", false), func() error { return nil }); err != nil {
		t.Fatalf("an older worker reconnecting: %v", err)
	}
	if _, err := reg.Admit("worker_x", gateway.NewOutboundForInstance(4, "inst_a", false), func() error { return nil }); !errors.Is(err, gateway.ErrAnotherInstance) {
		t.Fatalf("an instance over an older worker's connection: %v, want ErrAnotherInstance", err)
	}

	reg = gateway.NewRegistry()
	if _, err := reg.Admit("worker_y", gateway.NewOutboundForInstance(4, "inst_a", false), func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Admit("worker_y", gateway.NewOutboundForInstance(4, "", false), func() error { return nil }); !errors.Is(err, gateway.ErrAnotherInstance) {
		t.Fatalf("an older worker over an instance's connection: %v, want ErrAnotherInstance", err)
	}
}

// Execution messages are queued only for a connection that negotiated
// managed_runs; anything else is unaffected.
func TestSendHoldsBackExecutionMessagesWithoutManagedRuns(t *testing.T) {
	dispatch := &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_ExecutionDispatch{
		ExecutionDispatch: &executionv1.ExecutionDispatch{ExecutionId: "exec_x"},
	}}
	input := &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionInput{
		SessionInput: &workerv1.SessionInput{SessionId: "tsess_x", Data: []byte("x")},
	}}

	reg := gateway.NewRegistry()
	old := gateway.NewOutboundForInstance(4, "inst_a", false)
	reg.Register("worker_old", old)
	if err := reg.Send("worker_old", dispatch); !errors.Is(err, gateway.ErrFeatureNotNegotiated) {
		t.Fatalf("dispatch to a worker without managed_runs: %v, want ErrFeatureNotNegotiated", err)
	}
	if err := reg.Send("worker_old", input); err != nil {
		t.Fatalf("terminal input: %v", err)
	}
	if old.Len() != 1 {
		t.Fatalf("queued %d, want only the terminal input", old.Len())
	}

	runs := gateway.NewOutboundForInstance(4, "inst_b", true)
	reg.Register("worker_runs", runs)
	if err := reg.Send("worker_runs", dispatch); err != nil || runs.Len() != 1 {
		t.Fatalf("dispatch to a worker with managed_runs: %v, queued %d", err, runs.Len())
	}
}

func TestSendHoldsBackTerminalCommandsWithoutParallelTerminals(t *testing.T) {
	start := &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionStart{
		SessionStart: &workerv1.SessionStart{RequestId: "treq_x", AgentType: "codex", Directory: "/srv"},
	}}
	end := &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionEnd{
		SessionEnd: &workerv1.SessionEnd{RequestId: "treq_y", SessionId: "tsess_x"},
	}}

	reg := gateway.NewRegistry()
	if connected, _, _ := reg.Terminals("worker_old"); connected {
		t.Fatal("an unregistered worker is connected")
	}
	old, _ := gateway.NewTestOutbound(4)
	reg.Register("worker_old", old)
	for _, m := range []*workerv1.ControlPlaneMessage{start, end} {
		if err := reg.Send("worker_old", m); !errors.Is(err, gateway.ErrFeatureNotNegotiated) {
			t.Fatalf("%T to a worker without parallel terminals: %v, want ErrFeatureNotNegotiated", m.GetBody(), err)
		}
	}
	if connected, parallel, _ := reg.Terminals("worker_old"); !connected || parallel {
		t.Fatalf("Terminals = %v, %v; want connected without parallel", connected, parallel)
	}

	par, ch := gateway.NewTestParallelOutbound(4, 3)
	reg.Register("worker_new", par)
	for _, m := range []*workerv1.ControlPlaneMessage{start, end} {
		if err := reg.Send("worker_new", m); err != nil {
			t.Fatalf("%T to a parallel worker: %v", m.GetBody(), err)
		}
	}
	if len(ch) != 2 {
		t.Fatalf("queued %d, want 2", len(ch))
	}
	if connected, parallel, max := reg.Terminals("worker_new"); !connected || !parallel || max != 3 {
		t.Fatalf("Terminals = %v, %v, %d; want connected, parallel, 3", connected, parallel, max)
	}
}
