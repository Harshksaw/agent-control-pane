package e2e

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/version"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/daemon"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session/sessiontest"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/update"
)

// controlsInfo is UpdateInfo's worker controls (D-057).
type controlsInfo struct {
	State            string `json:"state"`
	Auto             bool   `json:"auto_update"`
	Locked           bool   `json:"auto_update_locked"`
	CanSetAutoUpdate bool   `json:"can_set_auto_update"`
	CanRestart       bool   `json:"can_restart"`
}

// waitForControls polls the worker until its update state is reported and
// ok accepts it.
func waitForControls(t *testing.T, owner *user, workerID string, ok func(controlsInfo) bool) controlsInfo {
	t.Helper()
	var w struct {
		Update *controlsInfo `json:"update"`
	}
	waitFor(t, 10*time.Second, "the worker's controls", func() bool {
		w.Update = nil
		owner.call(http.MethodGet, "/api/v1/workers/"+workerID, nil, &w)
		return w.Update != nil && w.Update.State != "unknown" && ok(*w.Update)
	})
	return *w.Update
}

// send makes a request and returns its status and its JSON body, problem
// or not.
func (u *user) send(method, path string, body any) (int, map[string]any) {
	u.t.Helper()
	resp := u.request(method, path, body)
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// D-057: the owner turns a worker's auto-update off and on from the
// dashboard. The setting is the worker's own file; off holds a newer
// release back, and on installs it at once, as a welcome would.
func TestOwnerTurnsAutoUpdateOffAndOnFromTheDashboard(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script binaries")
	}
	// Not parallel: it changes package variables.
	prevVersion, prevRelease := version.Version, version.WorkerRelease
	version.Version, version.WorkerRelease = "0.0.0-dev+0123456789ab", "v0.0.2"
	t.Cleanup(func() { version.Version, version.WorkerRelease = prevVersion, prevRelease })
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	downloads := serveRelease(t, priv, "v0.0.2")

	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)
	cfg := joinWorker(t, cp, owner.joinCode())
	cfg.Binary = filepath.Join(t.TempDir(), "ro-worker")
	if err := os.WriteFile(cfg.Binary, scriptBinary("v0.0.1"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg.Version, cfg.ReleaseKeys = "v0.0.1", []ed25519.PublicKey{pub}
	cfg.AutoUpdate, cfg.DownloadURL = true, downloads+"/downloads"
	// Turned off from the dashboard before this process started.
	if err := update.SaveAutoUpdate(cfg.StateDir, false); err != nil {
		t.Fatal(err)
	}

	w := startWorker(t, cfg)
	c := waitForControls(t, owner, w.ID, func(c controlsInfo) bool { return c.State == "auto_update_off" })
	if c.Auto || c.Locked || !c.CanSetAutoUpdate || !c.CanRestart {
		t.Fatalf("controls = %+v", c)
	}

	path := "/api/v1/workers/" + w.ID + "/update/auto"
	if code, body := owner.send(http.MethodPut, path, map[string]bool{"enabled": false}); code != http.StatusOK ||
		body["auto_update"] != false || body["state"] != "auto_update_off" {
		t.Fatalf("off = %d %v", code, body)
	}
	if out, _ := os.ReadFile(cfg.Binary); !bytes.Contains(out, []byte("v0.0.1")) {
		t.Fatalf("auto-update off changed the binary: %s", out)
	}

	code, body := owner.send(http.MethodPut, path, map[string]bool{"enabled": true})
	if code != http.StatusOK || body["auto_update"] != true || (body["state"] != "downloading" && body["state"] != "restarting") {
		t.Fatalf("on = %d %v, want auto_update on and the release downloading", code, body)
	}
	if err := w.exit(t); !errors.Is(err, daemon.ErrRestartForUpdate) {
		t.Fatalf("worker exited with %v, want ErrRestartForUpdate", err)
	}
	if out, _ := os.ReadFile(cfg.Binary); !bytes.Contains(out, []byte("v0.0.2")) {
		t.Fatalf("binary not replaced: %s", out)
	}
	if on, err := update.LoadAutoUpdate(cfg.StateDir); err != nil || !on {
		t.Fatalf("setting = %v, %v; want on", on, err)
	}
}

// RO_AUTO_UPDATE=off on the machine locks the switch: the dashboard sees it
// locked, and turning it on is refused without touching the worker's state.
func TestAMachineThatTurnedAutoUpdateOffKeepsItOff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script binaries")
	}
	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)
	cfg := joinWorker(t, cp, owner.joinCode())
	cfg.Binary = filepath.Join(t.TempDir(), "ro-worker")
	if err := os.WriteFile(cfg.Binary, scriptBinary("v0.0.1"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg.AutoUpdate = false // RO_AUTO_UPDATE=off

	w := startWorker(t, cfg)
	if c := waitForControls(t, owner, w.ID, func(controlsInfo) bool { return true }); c.Auto || !c.Locked || !c.CanSetAutoUpdate {
		t.Fatalf("controls = %+v, want locked off", c)
	}
	code, body := owner.send(http.MethodPut, "/api/v1/workers/"+w.ID+"/update/auto", map[string]bool{"enabled": true})
	if code != http.StatusConflict || body["code"] != "locked" {
		t.Fatalf("on = %d %v, want 409 locked", code, body)
	}
	if _, err := os.Stat(filepath.Join(cfg.StateDir, update.AutoUpdateFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a locked worker wrote its setting: %v", err)
	}
	if c := waitForControls(t, owner, w.ID, func(controlsInfo) bool { return true }); c.Auto || !c.Locked {
		t.Fatalf("after the refusal: %+v", c)
	}
}

// busyRuns stands in for the supervised-run executor: only Busy matters.
type busyRuns struct{ busy atomic.Bool }

func (b *busyRuns) Connected([]string, func(*workerv1.WorkerMessage) bool) {}
func (b *busyRuns) Disconnected()                                          {}
func (b *busyRuns) Handle(*workerv1.ControlPlaneMessage)                   {}
func (b *busyRuns) Busy() bool                                             { return b.busy.Load() }

// D-057: Restart worker. Refused while a supervised run is active; then
// accepted, and the worker re-execs. Its agent keeps running (tmux, here the
// same fake terminal), the new process announces it again under the same
// session, and a fresh tab reaches it. A second restart within a minute is
// refused.
func TestOwnerRestartsAWorkerAndItsAgentSurvives(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no re-exec here, so no Restart worker")
	}
	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)
	cfg := joinWorker(t, cp, owner.joinCode())
	cfg.Binary = filepath.Join(t.TempDir(), "ro-worker")
	if err := os.WriteFile(cfg.Binary, scriptBinary("v0.0.1"), 0o755); err != nil {
		t.Fatal(err)
	}
	runs := &busyRuns{}
	cfg.Executions = runs
	agent := sessiontest.NewBackend([]byte(scrollback))

	w := startWorkerOn(t, cfg, agent)
	before := owner.waitForSession(w.ID)
	waitForControls(t, owner, w.ID, func(c controlsInfo) bool { return c.CanRestart })
	path := "/api/v1/workers/" + w.ID + "/restart"

	runs.busy.Store(true)
	if code, body := owner.send(http.MethodPost, path, nil); code != http.StatusConflict || body["code"] != "busy" || body["detail"] != "a run is active" {
		t.Fatalf("restart during a run = %d %v, want 409 busy", code, body)
	}
	runs.busy.Store(false)
	code, body := owner.send(http.MethodPost, path, nil)
	if id, _ := body["request_id"].(string); code != http.StatusAccepted || id == "" {
		t.Fatalf("restart = %d %v, want 202 with a request id", code, body)
	}
	if err := w.exit(t); !errors.Is(err, daemon.ErrRestart) {
		t.Fatalf("worker exited with %v, want ErrRestart", err)
	}
	if !agent.Alive(context.Background()) {
		t.Fatal("the restart ended the agent")
	}

	// What main's re-exec does: the same binary and config, a new process,
	// the agent's terminal still there.
	w = startWorkerOn(t, cfg, agent)
	waitFor(t, 10*time.Second, "the new process to attach to the agent", func() bool { return agent.Starts() == 2 })
	if after := owner.waitForSession(w.ID); after.ID != before.ID {
		t.Fatalf("the session changed across the restart: %s -> %s", before.ID, after.ID)
	}
	tb := owner.openStream(before.ID, 100, 30)
	if got := tb.ReadSnapshot(); got != scrollback {
		t.Fatalf("snapshot after the restart = %q", got)
	}
	tb.Type("still here")
	if in, ok := agent.ReadInput(5 * time.Second); !ok || string(in) != "still here" {
		t.Fatalf("the agent got %q, %v after the restart", in, ok)
	}

	waitForControls(t, owner, w.ID, func(c controlsInfo) bool { return c.CanRestart })
	if code, body := owner.send(http.MethodPost, path, nil); code != http.StatusTooManyRequests || body["code"] != "too_soon" {
		t.Fatalf("a second restart = %d %v, want 429 too_soon", code, body)
	}
}

// D-057: End all agents ends every agent on the worker, the main one
// included; a tab whose end is still on its way is skipped as busy, not
// failed, and ends as it was going to.
func TestEndAllAgentsSkipsABusySlot(t *testing.T) {
	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)
	proxy := startFrameProxy(t, cp)
	w := startParallelWorkerVia(t, cp, owner.joinCode(), proxy.URL)
	main := owner.waitForRunning(w.ID, func(s slotSession) bool { return s.Slot == "main" })
	for _, dir := range []string{"web", "api"} {
		if code, c := owner.post("/api/v1/workers/"+w.ID+"/terminals",
			map[string]string{"agent_type": "codex", "directory": filepath.Join(w.root, dir)}); code != http.StatusAccepted {
			t.Fatalf("start codex in %s = %d %s", dir, code, c)
		}
		owner.waitForRunning(w.ID, func(s slotSession) bool { return s.WorkspaceDir == filepath.Join(w.root, dir) })
	}
	var web, api slotSession
	for _, s := range owner.sessions(w.ID) {
		switch {
		case s.Status != "running":
		case s.WorkspaceDir == filepath.Join(w.root, "web"):
			web = s
		case s.WorkspaceDir == filepath.Join(w.root, "api"):
			api = s
		}
	}

	// End the web tab, and hold back the worker's word that it ended: its
	// slot stays busy with the pending end.
	var once sync.Once
	held := make(chan struct{})
	proxy.onWorker(func(m *workerv1.WorkerMessage) verdict {
		if st := m.GetSessionStatus(); st != nil && st.GetSessionId() == web.ID && st.GetState() == workerv1.SessionStatus_STATE_EXITED {
			once.Do(func() { close(held) })
			return hold
		}
		return pass
	})
	if code, c := owner.post("/api/v1/sessions/"+web.ID+"/end", nil); code != http.StatusAccepted {
		t.Fatalf("end web = %d %s", code, c)
	}
	select {
	case <-held:
	case <-time.After(10 * time.Second):
		t.Fatal("the worker never said the web agent ended")
	}

	code, body := owner.send(http.MethodPost, "/api/v1/workers/"+w.ID+"/terminals/end-all", nil)
	ended, _ := body["ended"].([]any)
	skipped, _ := body["skipped"].([]any)
	if code != http.StatusAccepted || len(ended) != 2 || len(skipped) != 1 {
		t.Fatalf("end all = %d %v, want two ended and one skipped", code, body)
	}
	if s, _ := skipped[0].(map[string]any); s["session_id"] != web.ID || s["reason"] != "busy" {
		t.Fatalf("skipped = %v, want the web tab as busy", skipped)
	}
	exited := func(ids ...string) func() bool {
		return func() bool {
			n := 0
			for _, s := range owner.sessions(w.ID) {
				for _, id := range ids {
					if s.ID == id && s.Status == "exited" {
						n++
					}
				}
			}
			return n == len(ids)
		}
	}
	waitFor(t, 10*time.Second, "the main and api agents to end", exited(main.ID, api.ID))

	proxy.onWorker(nil)
	proxy.Release()
	waitFor(t, 10*time.Second, "the web agent to end", exited(web.ID))
}
