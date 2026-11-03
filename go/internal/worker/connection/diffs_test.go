package connection_test

import (
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/connection"
)

var diffMsg = &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_DiffRequest{
	DiffRequest: &workerv1.DiffRequest{RequestId: "req_d", ExecutionId: "exec_x"},
}}

// Run diffs follow a connection only when the welcome lists managed_runs
// and run_diffs, and get diff requests, which reach no other hook.
func TestDiffsFollowRunDiffsConnections(t *testing.T) {
	srv, _ := featureControlPlane(t, 0, []string{workerws.FeatureManagedRuns, workerws.FeatureRunDiffs, workerws.FeatureFileBrowser}, diffMsg)
	executions, files, diffs := newRecordingHooks(), newRecordingHooks(), newRecordingHooks()
	cfg := baseConfig(srv.URL)
	cfg.Executions, cfg.Files, cfg.Diffs = executions, files, diffs
	runUntilDone(t, cfg)

	waitConnected(t, diffs)
	select {
	case m := <-diffs.handled:
		if m.GetDiffRequest().GetRequestId() != "req_d" {
			t.Fatalf("Handle got %v", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the diff request never arrived")
	}
	select {
	case m := <-executions.handled:
		t.Fatalf("the executor got %v", m)
	case m := <-files.handled:
		t.Fatalf("the file browser got %v", m)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestDiffsIgnoreConnectionsWithoutBothFeatures(t *testing.T) {
	for _, features := range [][]string{
		{workerws.FeatureManagedRuns},
		{workerws.FeatureRunDiffs},
	} {
		srv, _ := featureControlPlane(t, 0, append(features, workerws.FeatureTerminalSessions), diffMsg)
		session, diffs := newRecordingHooks(), newRecordingHooks()
		cfg := baseConfig(srv.URL)
		cfg.Session, cfg.Diffs = session, diffs
		runUntilDone(t, cfg)
		waitConnected(t, session)
		select {
		case <-diffs.connected:
			t.Fatalf("run diffs followed a connection listing only %v", features)
		case m := <-diffs.handled:
			t.Fatalf("run diffs got %v", m)
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// Diff parts, and only they, go on the bulk queue.
func TestDiffRepliesGoOnTheBulkQueue(t *testing.T) {
	for _, tc := range []struct {
		msg  *workerv1.WorkerMessage
		bulk bool
	}{
		{&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_DiffReply{DiffReply: &workerv1.DiffReply{}}}, true},
		{&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_FilesReply{FilesReply: &workerv1.FilesReply{}}}, false},
		{&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_Heartbeat{Heartbeat: &workerv1.WorkerHeartbeat{}}}, false},
		{&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionOutput{SessionOutput: &workerv1.SessionOutput{}}}, false},
	} {
		if got := connection.BulkFrameForTest(tc.msg); got != tc.bulk {
			t.Errorf("bulkFrame(%T) = %v, want %v", tc.msg.GetBody(), got, tc.bulk)
		}
	}
}
