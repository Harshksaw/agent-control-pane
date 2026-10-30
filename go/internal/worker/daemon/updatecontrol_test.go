package daemon

import (
	"context"
	"crypto/ed25519"
	"io"
	"log/slog"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/update"
)

// An updater on a development build: it never installs, and says so.
func devUpdater(t *testing.T, autoOff bool) *update.Updater {
	t.Helper()
	return update.New(context.Background(), update.Config{
		Binary: t.TempDir() + "/ro-worker", StateDir: t.TempDir(), DownloadBase: "https://example.invalid/downloads",
		Current: "0.0.0-dev", AutoUpdateOff: autoOff, Keys: []ed25519.PublicKey{nil},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}, func(string) {})
}

func nextStatus(t *testing.T, ch <-chan *workerv1.WorkerMessage) *workerv1.UpdateStatus {
	t.Helper()
	select {
	case m := <-ch:
		return m.GetUpdateStatus()
	case <-time.After(5 * time.Second):
		t.Fatal("no UpdateStatus was sent")
		return nil
	}
}

func TestUpdateControlReportsOnConnectAndAnswersCommands(t *testing.T) {
	u := devUpdater(t, true)
	u.Offer("v0.4.0")
	c := newUpdateControl(u)
	sent := make(chan *workerv1.WorkerMessage, 8)
	c.Connected(nil, func(m *workerv1.WorkerMessage) bool { sent <- m; return true })

	st := nextStatus(t, sent)
	if st.GetRequestId() != "" || st.GetState() != workerv1.UpdateStatus_STATE_DEV_BUILD ||
		st.GetOfferedVersion() != "v0.4.0" || st.GetCurrentVersion() != "0.0.0-dev" || st.GetAutoUpdate() {
		t.Fatalf("on connect: %v", st)
	}
	c.Handle(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_UpdateCommand{
		UpdateCommand: &workerv1.UpdateCommand{RequestId: "ureq_7", Mode: workerv1.UpdateCommand_MODE_INSTALL},
	}})
	var answered bool
	for len(sent) > 0 || !answered {
		st := nextStatus(t, sent)
		if st.GetRequestId() == "ureq_7" {
			answered = true
			if st.GetState() != workerv1.UpdateStatus_STATE_DEV_BUILD {
				t.Fatalf("answer: %v", st)
			}
		}
	}
}

func TestUpdateControlSendsNothingWhenDisconnected(t *testing.T) {
	c := newUpdateControl(devUpdater(t, false))
	sent := make(chan *workerv1.WorkerMessage, 8)
	c.Connected(nil, func(m *workerv1.WorkerMessage) bool { sent <- m; return true })
	<-sent
	c.Disconnected()
	c.Handle(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_UpdateCommand{UpdateCommand: &workerv1.UpdateCommand{RequestId: "x"}}})
	select {
	case m := <-sent:
		t.Fatalf("sent %v after Disconnected", m)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestEveryPhaseHasAState(t *testing.T) {
	for _, p := range []update.Phase{
		update.PhaseUpToDate, update.PhasePending, update.PhaseWaitingForRun, update.PhaseAutoUpdateOff,
		update.PhaseNotWritable, update.PhaseFailedHere, update.PhaseDownloading, update.PhaseRestarting,
		update.PhaseDevBuild, update.PhaseNoReleaseKey,
	} {
		if stateProto(p) == workerv1.UpdateStatus_STATE_ERROR || stateProto(p) == workerv1.UpdateStatus_STATE_UNSPECIFIED {
			t.Errorf("%q maps to %v", p, stateProto(p))
		}
	}
	if stateProto(update.PhaseError) != workerv1.UpdateStatus_STATE_ERROR {
		t.Error("error does not map to ERROR")
	}
}

func TestHelloListsUpdateControlOnlyWithABinary(t *testing.T) {
	has := func(f []string) bool {
		for _, x := range f {
			if x == "update_control" {
				return true
			}
		}
		return false
	}
	if has(helloFeatures(false, false, false)) || !has(helloFeatures(false, false, true)) {
		t.Fatal("update_control must be listed exactly when the worker has a binary to replace")
	}
}

func TestHelloAlwaysListsUsage(t *testing.T) {
	for _, f := range [][]string{helloFeatures(false, false, false), helloFeatures(true, true, true)} {
		found := false
		for _, x := range f {
			found = found || x == "usage"
		}
		if !found {
			t.Errorf("features %v lack usage", f)
		}
	}
}
