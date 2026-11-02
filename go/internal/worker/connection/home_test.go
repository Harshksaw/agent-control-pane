package connection_test

import (
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

var homeResultMsg = &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_HomeCommandResult{
	HomeCommandResult: &workerv1.HomeCommandResult{RequestId: "treq_1", State: workerv1.HomeCommandResult_STATE_PENDING},
}}

// The Home agent's commands follow a connection only when the welcome lists
// home_agent, and their answers reach no other runtime (D-046).
func TestHomeFollowsHomeAgentConnections(t *testing.T) {
	srv, _ := featureControlPlane(t, 0, []string{workerws.FeatureTerminalSessions, workerws.FeatureHomeAgent}, homeResultMsg)
	session, home := newRecordingHooks(), newRecordingHooks()
	cfg := baseConfig(srv.URL)
	cfg.Session, cfg.Home = session, home
	runUntilDone(t, cfg)

	waitConnected(t, home)
	select {
	case m := <-home.handled:
		if m.GetHomeCommandResult().GetRequestId() != "treq_1" {
			t.Fatalf("Handle got %v, want the Home command's answer", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the answer never reached the Home commands")
	}
	select {
	case m := <-session.handled:
		t.Fatalf("the terminal session got %v", m)
	case <-time.After(100 * time.Millisecond):
	}
}

// Without home_agent in the welcome, the Home commands are never told of the
// connection, so they cannot send, and answers are dropped.
func TestHomeIgnoresConnectionsWithoutHomeAgent(t *testing.T) {
	srv, _ := featureControlPlane(t, 0, testFeatures, homeResultMsg)
	session, home := newRecordingHooks(), newRecordingHooks()
	cfg := baseConfig(srv.URL)
	cfg.Session, cfg.Home = session, home
	runUntilDone(t, cfg)

	waitConnected(t, session)
	select {
	case <-home.connected:
		t.Fatal("the Home commands followed a connection without home_agent")
	case m := <-home.handled:
		t.Fatalf("the Home commands got %v without home_agent", m)
	case <-time.After(300 * time.Millisecond):
	}
}
