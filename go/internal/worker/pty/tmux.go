package pty

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"time"
)

// Tmux builds tmux commands for one session. Socket is optional and exists so
// tests can run against a private server; empty means tmux's default.
type Tmux struct {
	Socket  string
	Session string
}

// Available reports whether tmux is installed, so the worker can fail at
// startup with a clear message rather than obscurely at first attach.
func (t Tmux) Available() error {
	if _, err := exec.LookPath("tmux"); err != nil {
		return fmt.Errorf("tmux is required but was not found on PATH: %w", err)
	}
	return nil
}

func (t Tmux) base() []string {
	if t.Socket == "" {
		return nil
	}
	return []string{"-L", t.Socket}
}

// NewSessionArgs returns the command that attaches to the session, creating it
// first if it does not exist. -A is what makes the session self-healing across
// worker restarts and reboots.
func (t Tmux) NewSessionArgs(dir, prog string, args []string) (string, []string) {
	out := append(t.base(), "new-session", "-A", "-s", t.Session, "-c", dir, prog)
	return "tmux", append(out, args...)
}

// StatusOff hides tmux's status bar, so it neither consumes a row of the
// viewer's terminal nor appears in captured output.
//
// It is called straight after Start, when the tmux client may not have created
// the session yet, so it retries until the option is set, ctx ends, or
// statusOffWait passes.
func (t Tmux) StatusOff(ctx context.Context) error {
	args := append(t.base(), "set-option", "-t", t.Session, "status", "off")
	deadline := time.Now().Add(statusOffWait)
	for {
		out, err := exec.CommandContext(ctx, "tmux", args...).CombinedOutput()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return fmt.Errorf("tmux status off for session %q: %w: %s", t.Session, err, bytes.TrimSpace(out))
		}
		select {
		case <-ctx.Done():
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// statusOffWait bounds how long StatusOff waits for the session to appear.
const statusOffWait = 5 * time.Second

// Capture returns the pane's current contents including escape sequences, up
// to lines of scrollback. This is the only source of terminal history.
func (t Tmux) Capture(ctx context.Context, lines int) ([]byte, error) {
	args := append(t.base(),
		"capture-pane", "-e", "-p", "-t", t.Session, "-S", "-"+strconv.Itoa(lines))
	return exec.CommandContext(ctx, "tmux", args...).Output()
}
