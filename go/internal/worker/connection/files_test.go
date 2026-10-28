package connection_test

import (
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/connection"
)

var filesMsg = &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_FilesRequest{
	FilesRequest: &workerv1.FilesRequest{RequestId: "req_1", Kind: &workerv1.FilesRequest_List{List: &workerv1.ListDirectory{}}},
}}

// The file browser follows a connection only when the welcome lists
// file_browser, and receives file requests, which never reach the terminal
// session or the executor (D-047).
func TestFilesFollowFileBrowserConnections(t *testing.T) {
	srv, _ := featureControlPlane(t, 0, []string{workerws.FeatureTerminalSessions, workerws.FeatureManagedRuns, workerws.FeatureFileBrowser}, filesMsg)
	session, executions, files := newRecordingHooks(), newRecordingHooks(), newRecordingHooks()
	cfg := baseConfig(srv.URL)
	cfg.Session, cfg.Executions, cfg.Files = session, executions, files
	runUntilDone(t, cfg)

	waitConnected(t, files)
	select {
	case m := <-files.handled:
		if m.GetFilesRequest().GetRequestId() != "req_1" {
			t.Fatalf("Handle got %v, want the file request", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the file request never reached the file browser")
	}
	select {
	case m := <-session.handled:
		t.Fatalf("the terminal session got %v", m)
	case m := <-executions.handled:
		t.Fatalf("the executor got %v", m)
	case <-time.After(100 * time.Millisecond):
	}
}

// Without file_browser in the welcome the file browser is never told of the
// connection, so it cannot send, and file requests are dropped.
func TestFilesIgnoreConnectionsWithoutFileBrowser(t *testing.T) {
	srv, _ := featureControlPlane(t, 0, testFeatures, filesMsg)
	session, files := newRecordingHooks(), newRecordingHooks()
	cfg := baseConfig(srv.URL)
	cfg.Session, cfg.Files = session, files
	runUntilDone(t, cfg)

	waitConnected(t, session)
	select {
	case <-files.connected:
		t.Fatal("the file browser followed a connection without file_browser")
	case m := <-files.handled:
		t.Fatalf("the file browser got %v without file_browser", m)
	case m := <-session.handled:
		t.Fatalf("the terminal session got %v", m)
	case <-time.After(300 * time.Millisecond):
	}
}

// File replies wait on the data queue with terminal output, so a long
// preview never delays a heartbeat; only heartbeats and announces jump it.
func TestFileRepliesGoOnTheDataQueue(t *testing.T) {
	for _, tc := range []struct {
		msg     *workerv1.WorkerMessage
		control bool
	}{
		{&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_Heartbeat{Heartbeat: &workerv1.WorkerHeartbeat{}}}, true},
		{&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionAnnounce{SessionAnnounce: &workerv1.SessionAnnounce{}}}, true},
		{&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_FilesReply{FilesReply: &workerv1.FilesReply{}}}, false},
		{&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionOutput{SessionOutput: &workerv1.SessionOutput{}}}, false},
	} {
		if got := connection.ControlFrameForTest(tc.msg); got != tc.control {
			t.Errorf("controlFrame(%T) = %v, want %v", tc.msg.GetBody(), got, tc.control)
		}
	}
}
