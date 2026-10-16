package e2e

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/daemon"
)

// copyStateDir copies a joined worker's state directory (identity and
// credential) into a new temp dir, as restoring a backup on another machine
// or cloning a VM would. The copy has its own lock file, so the host-local
// state-directory lock does not stop it: only the control plane can.
func copyStateDir(t *testing.T, cfg daemon.Config) daemon.Config {
	t.Helper()
	dir := t.TempDir()
	entries, err := os.ReadDir(cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(cfg.StateDir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, e.Name()), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg.StateDir = dir
	cfg.Session.WorkspaceDir = dir
	cfg.ControlPlaneURL = ""
	return cfg
}

func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// typedReaches checks a keystroke from a fresh tab reaches w's terminal:
// w's process is the one speaking for the worker.
func typedReaches(t *testing.T, owner *user, w *workerProc, keys string) {
	t.Helper()
	sess := owner.waitForSession(w.ID)
	tb := owner.openStream(sess.ID, 100, 30)
	tb.ReadSnapshot()
	tb.Type(keys)
	if in, ok := w.backend.ReadInput(5 * time.Second); !ok || string(in) != keys {
		t.Fatalf("terminal got %q, want %q", in, keys)
	}
	_ = tb.conn.CloseNow()
}

// secondCopyIsHeldOff starts a copy of first's state directory and checks
// that it is refused over and over, keeps running, and never takes over.
func secondCopyIsHeldOff(t *testing.T, cp *controlPlane, owner *user, first *workerProc, firstCfg daemon.Config) (*workerProc, string) {
	t.Helper()
	reg := cp.stack.Connections
	typedReaches(t, owner, first, "first\r")
	firstInstance, ok := reg.Instance(first.ID)
	if !ok || firstInstance == "" {
		t.Fatalf("first worker instance = %q %v, want it connected with an instance id", firstInstance, ok)
	}

	second := startWorker(t, copyStateDir(t, firstCfg))
	if second.ID != first.ID {
		t.Fatalf("the copy is worker %s, want the same identity %s", second.ID, first.ID)
	}
	waitFor(t, 10*time.Second, "the second copy to be refused several times", func() bool {
		c, ok := reg.InstanceConflict(first.ID)
		return ok && c.Refusals >= 3 && c.ConnectedInstanceID == firstInstance && c.RefusedInstanceID != firstInstance
	})
	select {
	case err := <-second.done:
		t.Fatalf("the second copy exited (%v), want it to keep retrying", err)
	default:
	}
	if got, _ := reg.Instance(first.ID); got != firstInstance {
		t.Fatalf("live instance = %q, want the first copy's %q", got, firstInstance)
	}
	typedReaches(t, owner, first, "still first\r")
	return second, firstInstance
}

// F12: two workers with one identity, from a state directory copied to
// another "machine". The second is refused and retries, never replaces the
// first, and gets in once the first says goodbye.
func TestASecondCopyOfAWorkerGetsInAfterTheFirstSaysGoodbye(t *testing.T) {
	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)
	firstCfg := joinWorker(t, cp, owner.joinCode())
	first := startWorker(t, firstCfg)
	second, firstInstance := secondCopyIsHeldOff(t, cp, owner, first, firstCfg)

	first.stop(t)
	reg := cp.stack.Connections
	waitFor(t, 10*time.Second, "the second copy to get in", func() bool {
		got, ok := reg.Instance(first.ID)
		return ok && got != firstInstance
	})
	if _, ok := reg.InstanceConflict(first.ID); ok {
		t.Error("the conflict outlived the first copy's connection")
	}
	typedReaches(t, owner, second, "second\r")
}

// F12 after a crash or partition: the first copy falls silent without a
// goodbye. The second gets in only once the heartbeat timeout ends the
// first's connection; then the first, coming back, is the one refused.
func TestASecondCopyOfAWorkerGetsInAfterTheFirstTimesOut(t *testing.T) {
	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)
	proxy := startProxy(t, cp)
	firstCfg := joinWorker(t, cp, owner.joinCode())
	runCfg := firstCfg
	runCfg.ControlPlaneURL = proxy.URL
	first := startWorker(t, runCfg)
	second, firstInstance := secondCopyIsHeldOff(t, cp, owner, first, firstCfg)

	// The first copy's link goes silent, and it cannot reconnect.
	proxy.Pause()
	proxy.Freeze()
	frozenAt := time.Now()
	reg := cp.stack.Connections
	var secondInstance string
	waitFor(t, 20*time.Second, "the second copy to get in", func() bool {
		got, ok := reg.Instance(first.ID)
		secondInstance = got
		return ok && got != firstInstance
	})
	// The end-to-end control plane's session timeout is 5 s.
	if waited := time.Since(frozenAt); waited < 4*time.Second {
		t.Fatalf("the second copy got in %v after the first fell silent, before the heartbeat timeout", waited)
	}
	typedReaches(t, owner, second, "second\r")

	// The first copy's link comes back. Now it is the second copy.
	proxy.Cut()
	proxy.Resume()
	waitFor(t, 10*time.Second, "the first copy to be refused", func() bool {
		c, ok := reg.InstanceConflict(first.ID)
		return ok && c.RefusedInstanceID == firstInstance && c.ConnectedInstanceID == secondInstance
	})
	if got, _ := reg.Instance(first.ID); got != secondInstance {
		t.Fatalf("live instance = %q, want the second copy's %q", got, secondInstance)
	}
	select {
	case err := <-first.done:
		t.Fatalf("the first copy exited (%v), want it to keep retrying", err)
	default:
	}
}
