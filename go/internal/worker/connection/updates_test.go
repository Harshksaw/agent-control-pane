package connection_test

import (
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

var updateMsg = &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_UpdateCommand{
	UpdateCommand: &workerv1.UpdateCommand{RequestId: "ureq_1", Mode: workerv1.UpdateCommand_MODE_CHECK},
}}

// Update control follows a connection only when the welcome lists
// update_control, and its commands reach no other runtime (D-056).
func TestUpdatesFollowUpdateControlConnections(t *testing.T) {
	srv, _ := featureControlPlane(t, 0, []string{workerws.FeatureTerminalSessions, workerws.FeatureUpdateControl}, updateMsg)
	session, updates := newRecordingHooks(), newRecordingHooks()
	cfg := baseConfig(srv.URL)
	cfg.Session, cfg.Updates = session, updates
	runUntilDone(t, cfg)

	waitConnected(t, updates)
	select {
	case m := <-updates.handled:
		if m.GetUpdateCommand().GetRequestId() != "ureq_1" {
			t.Fatalf("Handle got %v, want the update command", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the update command never reached update control")
	}
	select {
	case m := <-session.handled:
		t.Fatalf("the terminal session got %v", m)
	case <-time.After(100 * time.Millisecond):
	}
}

// Without update_control in the welcome, update control is never told of the
// connection, so it cannot send, and update commands are dropped.
func TestUpdatesIgnoreConnectionsWithoutUpdateControl(t *testing.T) {
	srv, _ := featureControlPlane(t, 0, testFeatures, updateMsg)
	session, updates := newRecordingHooks(), newRecordingHooks()
	cfg := baseConfig(srv.URL)
	cfg.Session, cfg.Updates = session, updates
	runUntilDone(t, cfg)

	waitConnected(t, session)
	select {
	case <-updates.connected:
		t.Fatal("update control followed a connection without update_control")
	case m := <-updates.handled:
		t.Fatalf("update control got %v without update_control", m)
	case <-time.After(300 * time.Millisecond):
	}
}
