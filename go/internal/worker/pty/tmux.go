package pty

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Tmux builds tmux commands for one session. Socket is optional and exists so
// tests can run against a private server; empty means tmux's default.
type Tmux struct {
	Socket  string
	Session string
	// HistoryLimit is the scrollback, in lines, a newly created session
	// keeps. Zero leaves tmux's default (2000). It is the only record of what
	// the agent did while no viewer was attached (D-013).
	HistoryLimit int
	// ViewerFeatures makes the client declare what the viewer supports (-T).
	// The viewer is always xterm.js, whatever TERM says. Without it tmux
	// drops OSC 8, so a URL the agent wraps over several rows opens only its
	// first row. The flag is per client: a developer's own tmux server and
	// its other clients are left alone. Set it only when
	// SupportsViewerFeatures says so; older tmux refuses the whole command.
	ViewerFeatures bool
	// Env holds NAME=value pairs for the program in a session this command
	// creates (new-session -e). A session that already exists keeps its own.
	Env []string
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
//
// With a HistoryLimit, the same invocation first sets history-limit globally.
// tmux applies the option only to windows created after it is set, so it has
// to come before new-session, in one command sequence. A session that already
// exists keeps the limit it was created with until it is recreated. The option
// is global to the tmux server, so later sessions on it get the limit too.
//
// Each UserOption is set on the session after new-session, in the same
// invocation, so a session the worker creates carries them from the start.
// With -A attaching to an existing session they are set again, so pass them
// only when their values describe that session too. No argument may be a
// lone ";" or end in one: tmux reads either as the end of the command
// (CommandSafe).
func (t Tmux) NewSessionArgs(dir, prog string, args []string, opts ...UserOption) (string, []string) {
	out := t.base()
	if t.ViewerFeatures {
		out = append(out, "-T", viewerFeatures)
	}
	if t.HistoryLimit > 0 {
		out = append(out, "start-server", ";",
			"set-option", "-g", "history-limit", strconv.Itoa(t.HistoryLimit), ";")
	}
	out = append(out, "new-session", "-A", "-s", t.Session, "-c", dir)
	for _, e := range t.Env {
		out = append(out, "-e", e)
	}
	out = append(out, prog)
	out = append(out, args...)
	for _, o := range opts {
		out = append(out, ";", "set-option", "-t", t.exact(), o.Name, o.Value)
	}
	return "tmux", out
}

// CommandSafe reports whether args can be passed to tmux as a program's
// arguments: tmux ends a command at an argument that is a lone ";" or ends
// in one, and runs the rest as a command of its own.
func CommandSafe(args []string) bool {
	for _, a := range args {
		if strings.HasSuffix(a, ";") {
			return false
		}
	}
	return true
}

// viewerFeatures are the terminal features the worker's client declares.
// clipboard lets tmux's own copies (copy mode, and load-buffer -w, which
// Claude Code's copy uses) reach the viewer as OSC 52. It does not let a
// program that prints OSC 52 set the viewer's clipboard: set-clipboard stays
// at its default, external.
const viewerFeatures = "clipboard,hyperlinks"

// SupportsViewerFeatures reports whether tmux keeps OSC 8 hyperlinks, new in
// 3.4; -T came in 3.2. Agents that detect hyperlink support turn them on
// under tmux 3.4 by themselves. Both the tmux binary on PATH, which reads
// -T, and a server that is already running, which may be older, must be new
// enough. Nothing it cannot read counts as new enough.
func (t Tmux) SupportsViewerFeatures(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, versionWait)
	defer cancel()
	out, err := exec.CommandContext(ctx, "tmux", "-V").Output()
	if err != nil || !versionAtLeast(string(out), 3, 4) {
		return false
	}
	args := append(t.base(), "display-message", "-p", "#{version}")
	if out, err := exec.CommandContext(ctx, "tmux", args...).Output(); err == nil {
		return versionAtLeast(string(out), 3, 4)
	}
	return true // no server yet: this binary starts it
}

// versionWait bounds the version check, which must not hold up an attach.
const versionWait = 2 * time.Second

// versionAtLeast reads a tmux version: "tmux 3.4" or "tmux next-3.6" from
// tmux -V, or "3.4" from #{version}. One it cannot read, such as OpenBSD's
// "tmux openbsd-7.6", counts as too old, which only leaves the features off.
func versionAtLeast(v string, major, minor int) bool {
	m := tmuxVersion.FindStringSubmatch(v)
	if m == nil {
		return false
	}
	gotMajor, _ := strconv.Atoi(m[1])
	gotMinor, _ := strconv.Atoi(m[2])
	return gotMajor > major || gotMajor == major && gotMinor >= minor
}

var tmuxVersion = regexp.MustCompile(`^(?:tmux )?(?:next-)?(\d+)\.(\d+)`)

// UserOption is a tmux user option ("@name") set on a session. The worker
// uses them to record what a session runs (D-035), since tmux outlives the
// worker.
type UserOption struct {
	Name  string // starts with "@"
	Value string
}

// exact is the target for option commands that matches the session's name
// exactly. set-option and show-options read -t as a pane, where "=name"
// alone is not found; "=name:" names the session's current window.
func (t Tmux) exact() string { return "=" + t.Session + ":" }

// Option returns the value of a user option on the session, or "" if it is
// unset. It returns "" too when the session does not exist: check Exists.
func (t Tmux) Option(ctx context.Context, name string) (string, error) {
	args := append(t.base(), "show-options", "-q", "-v", "-t", t.exact(), name)
	out, err := exec.CommandContext(ctx, "tmux", args...).Output()
	if err != nil {
		return "", fmt.Errorf("tmux show-options %s on %q: %w", name, t.Session, err)
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

// SessionInfo is one session on the tmux server with the user options the
// worker records on it.
type SessionInfo struct {
	Name string
	// Options holds the values of the options asked for, "" when unset.
	Options map[string]string
}

// ListSessions returns every session on the server with the values of the
// named user options. No server running means no sessions, not an error.
// Values are read up to a newline; the worker never records one.
func (t Tmux) ListSessions(ctx context.Context, options ...string) ([]SessionInfo, error) {
	format := "#{session_name}"
	for _, o := range options {
		format += "\t#{" + o + "}"
	}
	args := append(t.base(), "list-sessions", "-F", format)
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "tmux", args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := stderr.String()
		if strings.Contains(msg, "no server running") || strings.Contains(msg, "error connecting to") {
			return nil, nil
		}
		return nil, fmt.Errorf("tmux list-sessions: %w: %s", err, bytes.TrimSpace(stderr.Bytes()))
	}
	var list []SessionInfo
	for line := range strings.Lines(string(out)) {
		fields := strings.SplitN(strings.TrimSuffix(line, "\n"), "\t", len(options)+1)
		info := SessionInfo{Name: fields[0], Options: make(map[string]string, len(options))}
		for i, o := range options {
			if i+1 < len(fields) {
				info.Options[o] = fields[i+1]
			}
		}
		list = append(list, info)
	}
	return list, nil
}

// Pane is what tmux knows about a session's first pane.
type Pane struct {
	// PID is the process tmux started in the pane: the agent itself, as
	// tmux runs its program with no shell.
	PID int
	// Created is when the session was created.
	Created time.Time
}

// Pane returns the session's first pane: its process and when the session
// was created.
func (t Tmux) Pane(ctx context.Context) (Pane, error) {
	args := append(t.base(), "display-message", "-p", "-t", t.exact(), "#{pane_pid} #{session_created}")
	out, err := exec.CommandContext(ctx, "tmux", args...).Output()
	if err != nil {
		return Pane{}, fmt.Errorf("tmux display-message on %q: %w", t.Session, err)
	}
	pid, created, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
	p, perr := strconv.Atoi(pid)
	c, cerr := strconv.ParseInt(created, 10, 64)
	if perr != nil || cerr != nil || p <= 0 {
		return Pane{}, fmt.Errorf("tmux display-message on %q: unexpected answer %q", t.Session, out)
	}
	return Pane{PID: p, Created: time.Unix(c, 0)}, nil
}

// Kill ends the session and every process in it: tmux closes the pane, and
// the program running there gets SIGHUP, as when a terminal window closes.
// A session that is already gone is not an error.
func (t Tmux) Kill(ctx context.Context) error {
	args := append(t.base(), "kill-session", "-t", "="+t.Session)
	out, err := exec.CommandContext(ctx, "tmux", args...).CombinedOutput()
	if err != nil && t.Exists(ctx) {
		return fmt.Errorf("tmux kill-session %q: %w: %s", t.Session, err, bytes.TrimSpace(out))
	}
	return nil
}

// Exists reports whether the session is running. "=" makes the name match
// exactly; tmux otherwise accepts a prefix of another session's name.
func (t Tmux) Exists(ctx context.Context) bool {
	args := append(t.base(), "has-session", "-t", "="+t.Session)
	return exec.CommandContext(ctx, "tmux", args...).Run() == nil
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
//
// The result is ready to write to a terminal. capture-pane ends every line
// with a bare \n, which a terminal reads as "down one row, same column", so
// Capture ends lines with \r\n and drops the last newline, which would
// scroll the redraw one row out of line with tmux's cursor positioning. The
// bytes within each line are not touched.
func (t Tmux) Capture(ctx context.Context, lines int) ([]byte, error) {
	args := append(t.base(),
		"capture-pane", "-e", "-p", "-t", t.Session, "-S", "-"+strconv.Itoa(lines))
	out, err := exec.CommandContext(ctx, "tmux", args...).Output()
	if err != nil {
		return nil, err
	}
	out = bytes.TrimSuffix(out, []byte("\n"))
	return bytes.ReplaceAll(out, []byte("\n"), []byte("\r\n")), nil
}
