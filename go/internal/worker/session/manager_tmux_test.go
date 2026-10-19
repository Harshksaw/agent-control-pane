package session_test

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/pty"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/slots"
)

// On real tmux: changing a slot's agent kills its session and starts a new
// one under the same name. The old runtime must report its exit and stop,
// not re-attach to the new session it would find under its name; and a
// restarted worker adopts the new session with what it records.
func TestManagerChangesAgentsOnRealTmux(t *testing.T) {
	if err := (pty.Tmux{}).Available(); err != nil {
		t.Skipf("tmux not installed: %v", err)
	}
	socket := "ro_test_" + ids.New(ids.TerminalSession)
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })
	dir := t.TempDir()

	backend := func(c session.Config) session.Backend {
		return &session.TmuxBackend{
			Tmux: pty.Tmux{Socket: socket, Session: c.TmuxSession},
			Dir:  c.WorkspaceDir, Prog: "sh", Args: []string{"-c", "echo running-" + c.Agent + "; sleep 60"},
			Options: []pty.UserOption{{Name: slots.OptionAgent, Value: c.Agent}, {Name: slots.OptionDir, Value: c.WorkspaceDir}},
		}
	}
	h := &harness{t: t}
	newManager := func() *session.Manager {
		m := session.NewManager(session.ManagerConfig{
			Main:     session.Config{Agent: "claude-code", TmuxSession: "ro-main", WorkspaceDir: dir, Record: true, Cols: 80, Rows: 24},
			StateDir: t.TempDir(), Max: 2,
			LookPath:   func(p string) (string, error) { return p, nil },
			NewBackend: backend,
			List: func(ctx context.Context) ([]pty.SessionInfo, error) {
				return pty.Tmux{Socket: socket}.ListSessions(ctx, slots.OptionAgent, slots.OptionDir)
			},
		}, quietLog())
		if err := m.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		return m
	}
	h.m = newManager()
	h.connect(parallel)
	h.assign(h.announce(), "tsess_main")

	h.start(&workerv1.SessionStart{RequestId: "treq_1", AgentType: "codex", TmuxName: "ro-main", ReplacesSessionId: "tsess_main"})
	h.exited("tsess_main")
	h.skipped = nil
	a := h.announce()
	if a.GetAgentType() != "codex" || a.GetReplacesSessionId() != "tsess_main" {
		t.Fatalf("announce = %v", a)
	}
	h.assign(a, "tsess_codex")

	// The new session runs codex; output arrives under its id only.
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, _ := pty.Tmux{Socket: socket, Session: "ro-main"}.Capture(context.Background(), 50)
		if strings.Contains(string(got), "running-codex") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("new session shows %q, want running-codex", got)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Nothing for the old session after its exit. (The old client's own
	// teardown bytes may precede the exit report; they are dropped here.)
	h.skipped = nil
	h.none(func(m *workerv1.WorkerMessage) bool {
		return m.GetSessionOutput().GetSessionId() == "tsess_main" || m.GetSessionStatus().GetSessionId() == "tsess_main"
	})

	// A worker restart adopts nothing new for ro-main (it is the main slot)
	// and DecideMain reads codex from tmux.
	_ = h.m.Close()
	d := slots.DecideMain(context.Background(), pty.Tmux{Socket: socket, Session: "ro-main"}, t.TempDir(),
		slots.Slot{Agent: "claude-code", Dir: dir}, func(string) bool { return true }, func(s string) (string, error) { return s, nil })
	if d.Source != slots.FromTmux || d.Agent != "codex" {
		t.Fatalf("after restart DecideMain = %+v, want codex from tmux", d)
	}
}
