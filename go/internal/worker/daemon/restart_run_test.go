package daemon_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/daemon"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session/sessiontest"
)

// The owner's Restart worker (D-057): the worker answers, and only then
// stops with ErrRestart for main to re-exec. Started again, as main's re-exec
// would, it is a new instance that re-attaches to the terminal it left
// running and announces it again.
func TestWorkerRestartsAtTheOwnersRequestAndReannouncesItsSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no re-exec here, so no worker_restart")
	}
	cp := newFakeControlPlane(t, workerws.FeatureWorkerRestart)
	fb := sessiontest.NewBackend([]byte("scrollback"))
	cfg := daemon.Config{
		WorkerID: ids.New(ids.Worker), StateDir: t.TempDir(),
		MinBackoff: 10 * time.Millisecond, MaxBackoff: 50 * time.Millisecond,
		// A development build: the updater never installs anything.
		Binary: filepath.Join(t.TempDir(), "ro-worker"), Version: "0.0.0-dev", AutoUpdate: true,
	}
	if err := os.WriteFile(cfg.Binary, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	saveCredential(t, cfg.StateDir, cp.URL)
	cfg.Session.Agent, cfg.Session.TmuxSession, cfg.Session.WorkspaceDir = "claude-code", "ro-main", "/srv/repo"

	start := func() (chan error, context.CancelFunc) {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- daemon.RunWithBackend(ctx, cfg, quietLog(), fb) }()
		return done, cancel
	}
	done, cancel := start()
	defer cancel()

	hello := <-cp.hellos
	if !slices.Contains(hello.GetCapabilities().GetFeatures(), workerws.FeatureWorkerRestart) {
		t.Fatalf("features = %v, want worker_restart", hello.GetCapabilities().GetFeatures())
	}
	cp.next(t, func(m *workerv1.WorkerMessage) bool { return m.GetSessionAnnounce() != nil })
	<-cp.conns

	cp.toWorker(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_WorkerRestart{
		WorkerRestart: &workerv1.WorkerRestart{RequestId: "ureq_restart"}}})
	r := cp.next(t, func(m *workerv1.WorkerMessage) bool { return m.GetWorkerRestartReply() != nil }).GetWorkerRestartReply()
	if !r.GetAccepted() || r.GetRequestId() != "ureq_restart" {
		t.Fatalf("reply = %v, want accepted", r)
	}
	select {
	case err := <-done:
		if !errors.Is(err, daemon.ErrRestart) {
			t.Fatalf("worker stopped with %v, want ErrRestart", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the worker did not stop to restart")
	}

	// What main's re-exec does: the same config, a new process.
	done, cancel2 := start()
	defer func() {
		cancel2()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("worker did not stop")
		}
	}()
	again := <-cp.hellos
	if again.GetInstanceId() == hello.GetInstanceId() {
		t.Fatal("the restarted worker kept its instance id")
	}
	a := cp.next(t, func(m *workerv1.WorkerMessage) bool { return m.GetSessionAnnounce() != nil }).GetSessionAnnounce()
	if a.GetTmuxName() != "ro-main" || a.GetAgentType() != "claude-code" {
		t.Fatalf("announce after the restart = %v", a)
	}
	if !fb.Alive(context.Background()) || fb.Starts() != 2 {
		t.Fatalf("terminal alive %v after %d attaches; want the same session, attached again", fb.Alive(context.Background()), fb.Starts())
	}
}
