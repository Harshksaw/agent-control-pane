package pty_test

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/pty"
)

// testTmux returns a Tmux on a private socket, so a test cannot touch a
// developer's own tmux server, and kills that server when the test ends.
func testTmux(t *testing.T) pty.Tmux {
	t.Helper()
	if err := (pty.Tmux{}).Available(); err != nil {
		t.Skipf("tmux not installed: %v", err)
	}
	tm := pty.Tmux{Socket: "ro_test_" + ids.New(ids.TerminalSession), Session: "probe"}
	t.Cleanup(func() {
		_ = exec.Command("tmux", "-L", tm.Socket, "kill-server").Run()
	})
	return tm
}

func TestCaptureReturnsPaneContents(t *testing.T) {
	ctx := context.Background()
	tm := testTmux(t)

	prog, args := tm.NewSessionArgs(t.TempDir(), "sh", []string{"-c", "printf 'marker-one\\n'; sleep 30"})
	s, err := pty.Start(ctx, pty.Spec{Prog: prog, Args: args, Cols: 100, Rows: 30})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = s.Close() }()
	readUntil(t, s, "marker-one")

	got, err := tm.Capture(ctx, 100)
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	if !strings.Contains(string(got), "marker-one") {
		t.Fatalf("capture = %q, want it to contain marker-one", got)
	}
}

func TestResizePropagatesToTheWindow(t *testing.T) {
	ctx := context.Background()
	tm := testTmux(t)

	prog, args := tm.NewSessionArgs(t.TempDir(), "sh", []string{"-c", "sleep 30"})
	s, err := pty.Start(ctx, pty.Spec{Prog: prog, Args: args, Cols: 100, Rows: 30})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = s.Close() }()

	// The worker hides the status bar right after Start (Task 7). With it on,
	// tmux keeps a row for itself and the window is one row shorter than the
	// client.
	if err := tm.StatusOff(ctx); err != nil {
		t.Fatalf("status off: %v", err)
	}
	if err := s.Resize(132, 43); err != nil {
		t.Fatalf("resize: %v", err)
	}

	// tmux applies the new client size asynchronously.
	deadline := time.Now().Add(5 * time.Second)
	var size string
	for time.Now().Before(deadline) {
		out, err := exec.CommandContext(ctx, "tmux", "-L", tm.Socket,
			"display-message", "-p", "-t", tm.Session, "#{window_width}x#{window_height}").Output()
		if err == nil {
			size = strings.TrimSpace(string(out))
			if size == "132x43" {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("window size = %q, want 132x43", size)
}

func TestSessionSurvivesClosingTheClient(t *testing.T) {
	ctx := context.Background()
	tm := testTmux(t)

	prog, args := tm.NewSessionArgs(t.TempDir(), "sh", []string{"-c", "printf 'still-here\\n'; sleep 30"})
	s, err := pty.Start(ctx, pty.Spec{Prog: prog, Args: args, Cols: 100, Rows: 30})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	readUntil(t, s, "still-here")
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	got, err := tm.Capture(ctx, 100)
	if err != nil {
		t.Fatalf("capture after close: %v", err)
	}
	if !strings.Contains(string(got), "still-here") {
		t.Fatalf("session did not survive the client closing: %q", got)
	}
}

func TestStatusOffGivesUpWhenThereIsNoSession(t *testing.T) {
	tm := testTmux(t)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	if err := tm.StatusOff(ctx); err == nil {
		t.Fatal("status off succeeded with no session, want an error")
	}
}

// A worker whose environment says TERM=dumb must still give tmux a real
// terminal: output appears and the window follows resizes.
func TestTmuxWorksWhenTheEnvironmentSaysDumb(t *testing.T) {
	ctx := context.Background()
	tm := testTmux(t)

	env := []string{"TERM=dumb"}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "TERM=") {
			env = append(env, kv)
		}
	}
	prog, args := tm.NewSessionArgs(t.TempDir(), "sh", []string{"-c", "printf 'dumb-marker\\n'; sleep 30"})
	s, err := pty.Start(ctx, pty.Spec{Prog: prog, Args: args, Env: env, Cols: 100, Rows: 30})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = s.Close() }()
	readUntil(t, s, "dumb-marker")

	if err := tm.StatusOff(ctx); err != nil {
		t.Fatalf("status off: %v", err)
	}
	if err := s.Resize(120, 40); err != nil {
		t.Fatalf("resize: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	var size string
	for time.Now().Before(deadline) {
		out, err := exec.CommandContext(ctx, "tmux", "-L", tm.Socket,
			"display-message", "-p", "-t", tm.Session, "#{window_width}x#{window_height}").Output()
		if err == nil {
			if size = strings.TrimSpace(string(out)); size == "120x40" {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("window size = %q, want 120x40", size)
}
