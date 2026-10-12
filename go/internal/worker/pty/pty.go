// Package pty owns pseudo-terminal sessions for interactive agent CLIs.
//
// A Session is a child process attached to a pty. The worker holds the master
// end, which makes it a terminal as far as the child is concerned: the child's
// isatty check succeeds, so it keeps colour, progress rendering and
// interactive prompts rather than degrading to pipe behaviour.
package pty

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"

	creack "github.com/creack/pty"
)

// Spec describes the process to run and the terminal size to give it.
type Spec struct {
	Prog string
	Args []string
	Dir  string
	Env  []string
	Cols uint16
	Rows uint16
}

// Session is a running child process and the master end of its pty.
type Session struct {
	cmd *exec.Cmd
	f   *os.File
}

// Start launches the process attached to a new pty.
func Start(ctx context.Context, s Spec) (*Session, error) {
	cmd := exec.CommandContext(ctx, s.Prog, s.Args...)
	cmd.Dir = s.Dir
	env := s.Env
	if len(env) == 0 {
		env = os.Environ()
	}
	cmd.Env = withTerm(env)
	f, err := creack.StartWithSize(cmd, &creack.Winsize{Cols: s.Cols, Rows: s.Rows})
	if err != nil {
		return nil, err
	}
	return &Session{cmd: cmd, f: f}, nil
}

// DefaultTerm is the terminal type given to the child when the environment
// names none. The viewer is xterm.js, so this is what the child is really
// talking to.
const DefaultTerm = "xterm-256color"

// withTerm sets TERM to DefaultTerm unless env already names a usable
// terminal. The worker is the terminal here, so it must say which one: a
// worker run by systemd or CI inherits no TERM, and tmux refuses to start a
// client without one. "dumb" counts as unusable too: it is what some service
// managers and editors set, and it would tell the agent not to use colour,
// cursor movement or the alternate screen, all of which xterm.js supports.
func withTerm(env []string) []string {
	out := make([]string, 0, len(env)+1)
	term := ""
	hasTerm := false
	for _, kv := range env {
		v, isTerm := strings.CutPrefix(kv, "TERM=")
		if !isTerm {
			out = append(out, kv)
			continue
		}
		term = v
		hasTerm = true
	}
	if hasTerm && term != "" && term != "dumb" {
		return env
	}
	return append(out, "TERM="+DefaultTerm)
}

func (s *Session) Read(p []byte) (int, error)  { return s.f.Read(p) }
func (s *Session) Write(p []byte) (int, error) { return s.f.Write(p) }

// Resize tells the child its terminal changed size. The child receives
// SIGWINCH; a tmux client responds by resizing its window.
func (s *Session) Resize(cols, rows uint16) error {
	return creack.Setsize(s.f, &creack.Winsize{Cols: cols, Rows: rows})
}

// Wait blocks until the child exits and reaps it. Call it exactly once for
// every Start: without it the child stays a zombie after it exits.
func (s *Session) Wait() error { return s.cmd.Wait() }

// Pid is the child's process id.
func (s *Session) Pid() int { return s.cmd.Process.Pid }

// Hangup sends the child SIGHUP, which is what a terminal closing does. A
// tmux client detaches on it; the tmux server, and therefore the session,
// survives.
//
// Close does not do this. A Read in progress keeps the master open in the
// kernel, so closing it neither hangs up the child nor ends that Read. To shut
// a session down, Hangup, let the Read return its error, Wait, then Close.
func (s *Session) Hangup() error { return s.cmd.Process.Signal(syscall.SIGHUP) }

// Kill ends the child with SIGKILL, for a child that ignored Hangup.
func (s *Session) Kill() error { return s.cmd.Process.Kill() }

// Close releases the master end. It does not reap the child; see Wait and
// Hangup.
func (s *Session) Close() error { return s.f.Close() }
