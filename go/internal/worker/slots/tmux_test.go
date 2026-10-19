package slots_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/pty"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/slots"
)

// The case D-035 fixes: an agent started as codex keeps running when the
// worker restarts with RO_AGENT=claude-code, and the worker then announces
// codex, which is what runs, instead of a mismatch.
func TestARestartedWorkerAnnouncesWhatTmuxRuns(t *testing.T) {
	if err := (pty.Tmux{}).Available(); err != nil {
		t.Skipf("tmux not installed: %v", err)
	}
	ctx := context.Background()
	tm := pty.Tmux{Socket: "ro_test_" + ids.New(ids.TerminalSession), Session: "ro-main"}
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", tm.Socket, "kill-server").Run() })
	root := t.TempDir()
	website := filepath.Join(root, "website")
	if err := os.Mkdir(website, 0o755); err != nil {
		t.Fatal(err)
	}

	// The worker that started it recorded codex in website.
	prog, args := tm.NewSessionArgs(website, "sh", []string{"-c", "sleep 30"},
		pty.UserOption{Name: slots.OptionAgent, Value: "codex"}, pty.UserOption{Name: slots.OptionDir, Value: website})
	s, err := pty.Start(ctx, pty.Spec{Prog: prog, Args: args, Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	deadline := time.Now().Add(5 * time.Second)
	for v, _ := tm.Option(ctx, slots.OptionAgent); v != "codex"; v, _ = tm.Option(ctx, slots.OptionAgent) {
		if time.Now().After(deadline) {
			t.Fatal("option not recorded")
		}
		time.Sleep(20 * time.Millisecond)
	}

	// The next worker is configured for claude-code in another folder.
	cfg := slots.Slot{Agent: "claude-code", Dir: root}
	d := slots.DecideMain(ctx, tm, t.TempDir(), cfg, known, resolveIn(root))
	if d.Source != slots.FromTmux || d.Agent != "codex" || d.Dir != website || !d.Record {
		t.Fatalf("DecideMain = %+v; want codex in %s from tmux", d, website)
	}
}
