package daemon

import (
	"context"
	"crypto/ed25519"
	"io"
	"log/slog"
	"os"
	"slices"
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
	c := newUpdateControl(u, discardLog())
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
	c := newUpdateControl(devUpdater(t, false), discardLog())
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
	if has(helloFeatures(can{})) || !has(helloFeatures(can{updateControl: true})) {
		t.Fatal("update_control must be listed exactly when the worker has a binary to replace")
	}
}

func TestHelloListsUsageReaderInstallOnlyWhereCodeBurnWouldBeRead(t *testing.T) {
	has := func(f []string) bool {
		for _, x := range f {
			if x == "usage_reader_install" {
				return true
			}
		}
		return false
	}
	if has(helloFeatures(can{})) || !has(helloFeatures(can{usageInstall: true})) {
		t.Fatal("usage_reader_install must be listed exactly when the worker can install CodeBurn")
	}
}

func TestHelloAlwaysListsUsage(t *testing.T) {
	for _, f := range [][]string{helloFeatures(can{}), helloFeatures(can{true, true, true, true, true, true, true, true, true})} {
		found := false
		for _, x := range f {
			found = found || x == "usage"
		}
		if !found {
			t.Errorf("features %v lack usage", f)
		}
	}
}

func autoCommand(id string, on bool) *workerv1.ControlPlaneMessage {
	mode := workerv1.UpdateCommand_MODE_AUTO_UPDATE_OFF
	if on {
		mode = workerv1.UpdateCommand_MODE_AUTO_UPDATE_ON
	}
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_UpdateCommand{
		UpdateCommand: &workerv1.UpdateCommand{RequestId: id, Mode: mode},
	}}
}

// answer waits for the status that answers request id.
func answer(t *testing.T, ch <-chan *workerv1.WorkerMessage, id string) *workerv1.UpdateStatus {
	t.Helper()
	for {
		if st := nextStatus(t, ch); st.GetRequestId() == id {
			return st
		}
	}
}

func connectedUpdateControl(t *testing.T, cfg update.Config) (*updateControl, chan *workerv1.WorkerMessage) {
	t.Helper()
	cfg.Binary, cfg.DownloadBase, cfg.Current = t.TempDir()+"/ro-worker", "https://example.invalid/downloads", "0.0.0-dev"
	cfg.Keys, cfg.Log = []ed25519.PublicKey{nil}, discardLog()
	c := newUpdateControl(update.New(context.Background(), cfg, func(string) {}), discardLog())
	sent := make(chan *workerv1.WorkerMessage, 16)
	c.Connected(nil, func(m *workerv1.WorkerMessage) bool { sent <- m; return true })
	return c, sent
}

// The switch writes the worker's own setting and answers with the new state.
func TestUpdateControlTurnsAutoUpdateOffAndOn(t *testing.T) {
	state := t.TempDir()
	c, sent := connectedUpdateControl(t, update.Config{StateDir: state})
	if st := nextStatus(t, sent); !st.GetAutoUpdate() || st.GetAutoUpdateLocked() {
		t.Fatalf("on connect: %v", st)
	}

	c.Handle(autoCommand("ureq_off", false))
	if st := answer(t, sent, "ureq_off"); st.GetAutoUpdate() || st.GetAutoUpdateLocked() {
		t.Fatalf("after off: %v", st)
	}
	if on, err := update.LoadAutoUpdate(state); err != nil || on {
		t.Fatalf("setting = %v, %v; want off", on, err)
	}
	c.Handle(autoCommand("ureq_on", true))
	if st := answer(t, sent, "ureq_on"); !st.GetAutoUpdate() {
		t.Fatalf("after on: %v", st)
	}
	if on, err := update.LoadAutoUpdate(state); err != nil || !on {
		t.Fatalf("setting = %v, %v; want on", on, err)
	}
}

// RO_AUTO_UPDATE=off: the switch changes nothing, and the answer says the
// machine holds it.
func TestUpdateControlAnswersLockedWhenTheMachineTurnedItOff(t *testing.T) {
	state := t.TempDir()
	c, sent := connectedUpdateControl(t, update.Config{StateDir: state, AutoUpdateLocked: true})
	if st := nextStatus(t, sent); st.GetAutoUpdate() || !st.GetAutoUpdateLocked() {
		t.Fatalf("on connect: %v", st)
	}
	c.Handle(autoCommand("ureq_on", true))
	if st := answer(t, sent, "ureq_on"); st.GetAutoUpdate() || !st.GetAutoUpdateLocked() {
		t.Fatalf("answer: %v", st)
	}
	if entries, _ := os.ReadDir(state); len(entries) != 0 {
		t.Fatalf("a locked worker wrote into its state directory: %v", entries)
	}
}

// The default executions folder is refused even when RO_EXECUTIONS_DIR is
// unset, which is how a worker with supervised runs off leaves it.
func TestContextSlotForbidsTheDefaultExecutionsFolder(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "/data")
	got := contextSlotForbidden(Config{RunsDir: "/runs", StateDir: "/state"})
	want := []string{"/runs", "/data/remote-orchestrator/executions", "/state"}
	if !slices.Equal(got, want) {
		t.Fatalf("forbidden = %v, want %v", got, want)
	}
}
