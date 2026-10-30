package connection_test

import (
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

var restartMsg = &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_WorkerRestart{
	WorkerRestart: &workerv1.WorkerRestart{RequestId: "ureq_9"},
}}

// restartHooks answers every WorkerRestart and records the replies the
// connection says it has written.
type restartHooks struct {
	*recordingHooks
	written chan *workerv1.WorkerRestartReply
}

func (h *restartHooks) Handle(msg *workerv1.ControlPlaneMessage) {
	h.recordingHooks.Handle(msg)
	_, _, send := h.snapshot()
	send(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_WorkerRestartReply{
		WorkerRestartReply: &workerv1.WorkerRestartReply{RequestId: msg.GetWorkerRestart().GetRequestId(), Accepted: true},
	}})
}

func (h *restartHooks) Written(r *workerv1.WorkerRestartReply) { h.written <- r }

// Restart requests reach the restart hook only on a connection whose welcome
// lists worker_restart, and the hook hears when its reply is on the wire
// (D-057).
func TestRestartFollowsWorkerRestartConnections(t *testing.T) {
	srv, _ := featureControlPlane(t, 0, []string{workerws.FeatureTerminalSessions, workerws.FeatureWorkerRestart}, restartMsg)
	session := newRecordingHooks()
	restart := &restartHooks{recordingHooks: newRecordingHooks(), written: make(chan *workerv1.WorkerRestartReply, 4)}
	cfg := baseConfig(srv.URL)
	cfg.Session, cfg.Restart = session, restart
	runUntilDone(t, cfg)

	waitConnected(t, restart.recordingHooks)
	select {
	case r := <-restart.written:
		if r.GetRequestId() != "ureq_9" || !r.GetAccepted() {
			t.Fatalf("Written(%v), want the accepted reply to ureq_9", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the restart reply was never reported written")
	}
	select {
	case m := <-session.handled:
		t.Fatalf("the terminal session got %v", m)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestRestartIgnoresConnectionsWithoutWorkerRestart(t *testing.T) {
	srv, _ := featureControlPlane(t, 0, testFeatures, restartMsg)
	session := newRecordingHooks()
	restart := &restartHooks{recordingHooks: newRecordingHooks(), written: make(chan *workerv1.WorkerRestartReply, 4)}
	cfg := baseConfig(srv.URL)
	cfg.Session, cfg.Restart = session, restart
	runUntilDone(t, cfg)

	waitConnected(t, session)
	select {
	case <-restart.connected:
		t.Fatal("the restart hook followed a connection without worker_restart")
	case m := <-restart.handled:
		t.Fatalf("the restart hook got %v without worker_restart", m)
	case <-time.After(300 * time.Millisecond):
	}
}
