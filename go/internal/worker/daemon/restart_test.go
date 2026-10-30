package daemon

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/update"
)

func discardLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func restartCommand(id string) *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_WorkerRestart{WorkerRestart: &workerv1.WorkerRestart{RequestId: id}}}
}

// newRestart returns a restartControl on a queue of n frames, and how often
// it has restarted.
func newRestart(busy, updating func() bool, n int) (*restartControl, chan *workerv1.WorkerRestartReply, *atomic.Int32) {
	var restarts atomic.Int32
	c := &restartControl{busy: busy, updating: updating, log: discardLog(), restart: func() { restarts.Add(1) }}
	sent := make(chan *workerv1.WorkerRestartReply, n)
	c.Connected(nil, func(m *workerv1.WorkerMessage) bool {
		select {
		case sent <- m.GetWorkerRestartReply():
			return true
		default:
			return false
		}
	})
	return c, sent, &restarts
}

// An accepted restart begins only once its acceptance has been written.
func TestRestartWaitsUntilTheAcceptanceIsWritten(t *testing.T) {
	c, sent, restarts := newRestart(func() bool { return false }, nil, 4)
	c.Handle(restartCommand("ureq_1"))
	r := <-sent
	if !r.GetAccepted() || r.GetRequestId() != "ureq_1" || r.GetReason() != "" {
		t.Fatalf("reply = %v", r)
	}
	if restarts.Load() != 0 {
		t.Fatal("restarted before the reply was written")
	}
	// Another request's reply does not start it.
	c.Written(&workerv1.WorkerRestartReply{RequestId: "ureq_other", Accepted: true})
	if restarts.Load() != 0 {
		t.Fatal("restarted on another request's reply")
	}
	c.Written(r)
	c.Written(r)
	if restarts.Load() != 1 {
		t.Fatalf("restarts = %d, want 1", restarts.Load())
	}
}

func TestRestartIsRefusedDuringARunOrAnUpdate(t *testing.T) {
	for name, tc := range map[string]struct {
		busy, updating bool
		reason         string
	}{
		"run active": {busy: true, reason: reasonRunActive},
		"updating":   {updating: true, reason: reasonUpdating},
	} {
		t.Run(name, func(t *testing.T) {
			c, sent, restarts := newRestart(func() bool { return tc.busy }, func() bool { return tc.updating }, 4)
			c.Handle(restartCommand("ureq_2"))
			r := <-sent
			if r.GetAccepted() || r.GetReason() != tc.reason || r.GetRequestId() != "ureq_2" {
				t.Fatalf("reply = %v, want refused with %q", r, tc.reason)
			}
			c.Written(r)
			if restarts.Load() != 0 {
				t.Fatal("a refused restart restarted")
			}
		})
	}
}

// An acceptance the control plane never heard does not restart the worker.
func TestRestartForgetsAnAcceptanceThatWasNotSent(t *testing.T) {
	c, sent, restarts := newRestart(nil, nil, 1)
	c.Handle(restartCommand("ureq_3"))
	r := <-sent
	c.Disconnected()
	c.Written(r)
	if restarts.Load() != 0 {
		t.Fatal("restarted after the connection ended before the write")
	}

	// A full queue: nothing is queued, so nothing will be written.
	c, sent, restarts = newRestart(nil, nil, 1)
	sent <- nil
	c.Handle(restartCommand("ureq_4"))
	c.Written(&workerv1.WorkerRestartReply{RequestId: "ureq_4", Accepted: true})
	if restarts.Load() != 0 {
		t.Fatal("restarted on a reply that was never queued")
	}
}

func TestHelloListsWorkerRestartOnlyWhereItCanReexec(t *testing.T) {
	if slices.Contains(helloFeatures(false, false, true, false), workerws.FeatureWorkerRestart) ||
		!slices.Contains(helloFeatures(false, false, false, true), workerws.FeatureWorkerRestart) {
		t.Fatal("worker_restart must be listed exactly when the worker can restart")
	}
	if canRestart(Config{}) {
		t.Fatal("restart offered without a binary to re-exec")
	}
	if canRestart(Config{Binary: "/usr/local/bin/ro-worker"}) != canReexec {
		t.Fatal("restart offered where main cannot re-exec")
	}
}

func TestHelloListsAutoUpdateSettingWithUpdateControl(t *testing.T) {
	if slices.Contains(helloFeatures(false, false, false, false), workerws.FeatureAutoUpdateSetting) ||
		!slices.Contains(helloFeatures(false, false, true, false), workerws.FeatureAutoUpdateSetting) {
		t.Fatal("auto_update_setting must be listed exactly with update_control")
	}
}

// RO_AUTO_UPDATE=off wins; otherwise the file; otherwise on (D-057).
func TestAutoUpdatePrecedence(t *testing.T) {
	for name, tc := range map[string]struct {
		machineOff bool
		file       string // "" for none
		wantOff    bool
	}{
		"locked, file on":    {machineOff: true, file: "on", wantOff: true},
		"locked, no file":    {machineOff: true, wantOff: true},
		"file on":            {file: "on", wantOff: false},
		"file off":           {file: "off", wantOff: true},
		"file missing":       {wantOff: false},
		"corrupt file":       {file: "maybe", wantOff: false},
		"locked, corrupt":    {machineOff: true, file: "maybe", wantOff: true},
		"off with a newline": {file: "off\n", wantOff: true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.file != "" {
				if err := os.WriteFile(filepath.Join(dir, update.AutoUpdateFile), []byte(tc.file), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cfg := Config{StateDir: dir, AutoUpdate: !tc.machineOff}
			if got := autoUpdateOff(cfg, discardLog()); got != tc.wantOff {
				t.Fatalf("autoUpdateOff = %v, want %v", got, tc.wantOff)
			}
		})
	}
}
