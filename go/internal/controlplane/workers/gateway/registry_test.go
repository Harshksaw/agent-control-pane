package gateway_test

import (
	"errors"
	"testing"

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
// closing. The old one's cleanup must not remove the new entry.
func TestNewerConnectionReplacesOlder(t *testing.T) {
	reg := gateway.NewRegistry()
	oldQ, newQ := gateway.NewOutboundForTest(4), gateway.NewOutboundForTest(4)

	unregisterOld := reg.Register("worker_x", oldQ)
	unregisterNew := reg.Register("worker_x", newQ)
	if wasCurrent := unregisterOld(); wasCurrent {
		t.Fatal("old connection's unregister reported it was current, want false")
	}

	if err := reg.Send("worker_x", &workerv1.ControlPlaneMessage{}); err != nil {
		t.Fatalf("send after old cleanup: %v, want the new connection to remain", err)
	}
	if newQ.Len() != 1 || oldQ.Len() != 0 {
		t.Fatalf("queued old=%d new=%d, want the message on the new connection", oldQ.Len(), newQ.Len())
	}

	if wasCurrent := unregisterNew(); !wasCurrent {
		t.Fatal("new connection's unregister reported it was not current, want true")
	}
	if err := reg.Send("worker_x", &workerv1.ControlPlaneMessage{}); !errors.Is(err, gateway.ErrWorkerOffline) {
		t.Fatalf("err = %v, want ErrWorkerOffline", err)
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
