package gateway_test

import (
	"errors"
	"testing"
	"time"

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
