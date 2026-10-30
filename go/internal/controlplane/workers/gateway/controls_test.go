package gateway_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

func autoCommand(id string) *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_UpdateCommand{UpdateCommand: &workerv1.UpdateCommand{
		RequestId: id, Mode: workerv1.UpdateCommand_MODE_AUTO_UPDATE_OFF,
	}}}
}

func restartCommand(id string) *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_WorkerRestart{WorkerRestart: &workerv1.WorkerRestart{RequestId: id}}}
}

// The worker controls of D-057 ride on the updates handler.
func TestWelcomeListsTheWorkerControlsWithTheUpdatesHandler(t *testing.T) {
	want := []string{workerws.FeatureAutoUpdateSetting, workerws.FeatureWorkerRestart}
	tg, _ := startGatewayUpdates(t, nil)
	w := dialInstance(t, tg, ids.New(ids.Worker), "", want...)
	for _, f := range want {
		if slices.Contains(w.welcome.GetFeatures(), f) {
			t.Fatalf("features = %v without a handler, want no %q", w.welcome.GetFeatures(), f)
		}
	}
	tg, _ = startGatewayUpdates(t, newFakeUpdates())
	w = dialInstance(t, tg, ids.New(ids.Worker), "", want...)
	for _, f := range want {
		if !slices.Contains(w.welcome.GetFeatures(), f) {
			t.Fatalf("features = %v, want %q", w.welcome.GetFeatures(), f)
		}
	}
}

// An older worker would read an unknown mode as a check, and has no restart:
// neither is sent to a connection that did not negotiate it.
func TestRegistrySendsWorkerControlsOnlyOnANegotiatedConnection(t *testing.T) {
	tg, reg := startGatewayUpdates(t, newFakeUpdates())

	old := dialInstance(t, tg, ids.New(ids.Worker), "", workerws.FeatureUpdateControl)
	registered(t, old)
	if connected, c := reg.Controls(old.id); !connected || c != (gateway.Controls{Updates: true}) {
		t.Fatalf("Controls(old) = %v, %+v", connected, c)
	}
	for _, msg := range []*workerv1.ControlPlaneMessage{autoCommand("ureq_a"), restartCommand("ureq_r")} {
		if err := reg.Send(old.id, msg); !errors.Is(err, gateway.ErrFeatureNotNegotiated) {
			t.Fatalf("Send(%v) to an older worker = %v, want ErrFeatureNotNegotiated", msg, err)
		}
	}

	w := dialInstance(t, tg, ids.New(ids.Worker), "",
		workerws.FeatureUpdateControl, workerws.FeatureAutoUpdateSetting, workerws.FeatureWorkerRestart)
	registered(t, w)
	if connected, c := reg.Controls(w.id); !connected || c != (gateway.Controls{Updates: true, AutoUpdateSetting: true, Restart: true}) {
		t.Fatalf("Controls = %v, %+v", connected, c)
	}
	if err := reg.Send(w.id, autoCommand("ureq_a")); err != nil {
		t.Fatal(err)
	}
	if got := w.read().GetUpdateCommand(); got.GetMode() != workerv1.UpdateCommand_MODE_AUTO_UPDATE_OFF {
		t.Fatalf("worker read %v, want the auto-update command", got)
	}
	if err := reg.Send(w.id, restartCommand("ureq_r")); err != nil {
		t.Fatal(err)
	}
	if got := w.read().GetWorkerRestart(); got.GetRequestId() != "ureq_r" {
		t.Fatalf("worker read %v, want the restart", got)
	}
	if connected, _ := reg.Controls(ids.New(ids.Worker)); connected {
		t.Fatal("Controls(unknown) is connected")
	}
}

func TestRestartRepliesReachTheHandlerOnlyOnANegotiatedConnection(t *testing.T) {
	reply := &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_WorkerRestartReply{
		WorkerRestartReply: &workerv1.WorkerRestartReply{RequestId: "ureq_r", Accepted: true},
	}}
	u := newFakeUpdates()
	tg, _ := startGatewayUpdates(t, u)

	plain := dialInstance(t, tg, ids.New(ids.Worker), "", workerws.FeatureUpdateControl)
	registered(t, plain)
	plain.write(reply)
	plain.write(plain.heartbeat(1))
	if ack := plain.read().GetHeartbeatAck(); ack == nil {
		t.Fatal("no heartbeat ack")
	}
	select {
	case r := <-u.restarts:
		t.Fatalf("handler got %v from a worker that never listed worker_restart", r)
	default:
	}

	w := dialInstance(t, tg, ids.New(ids.Worker), "", workerws.FeatureWorkerRestart)
	registered(t, w)
	w.write(reply)
	select {
	case r := <-u.restarts:
		if r.GetRequestId() != "ureq_r" || !r.GetAccepted() {
			t.Fatalf("handler got %v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the restart reply never reached the handler")
	}
	// A connection that negotiated only worker_restart is still one the
	// handler hears go.
	_ = w.conn.CloseNow()
	select {
	case <-u.gone:
	case <-time.After(5 * time.Second):
		t.Fatal("ConnGone never ran for a worker_restart connection")
	}
}
