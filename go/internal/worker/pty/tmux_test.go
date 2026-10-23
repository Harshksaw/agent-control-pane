package pty_test

import (
	"context"
	"os"
	"os/exec"
	"slices"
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

// capture-pane separates lines with a bare \n, which a terminal reads as
// "down one row, same column", so a snapshot written as it is draws a
// staircase. Capture returns terminal bytes instead.
func TestCaptureIsReadyToWriteToATerminal(t *testing.T) {
	ctx := context.Background()
	tm := testTmux(t)

	prog, args := tm.NewSessionArgs(t.TempDir(), "sh", []string{"-c", "printf 'line-one\\nline-two\\n'; sleep 30"})
	s, err := pty.Start(ctx, pty.Spec{Prog: prog, Args: args, Cols: 100, Rows: 30})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = s.Close() }()
	readUntil(t, s, "line-two")
	if err := tm.StatusOff(ctx); err != nil {
		t.Fatalf("status off: %v", err)
	}

	got, err := tm.Capture(ctx, 100)
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	if !strings.Contains(string(got), "line-one\r\nline-two") {
		t.Fatalf("capture = %q, want lines joined by \\r\\n", got)
	}
	if bare := strings.ReplaceAll(string(got), "\r\n", ""); strings.Contains(bare, "\n") {
		t.Fatalf("capture = %q, has a \\n without a \\r", got)
	}
	// One line per pane row and nothing after the last: an extra newline
	// would scroll the redraw one row out of line with tmux's own cursor
	// positioning.
	if n := strings.Count(string(got), "\r\n") + 1; n != 30 {
		t.Fatalf("capture has %d lines, want 30 (the pane's rows): %q", n, got)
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

// history-limit applies only to windows created after it is set, so it has
// to be set in the same invocation as new-session (D-013).
func TestNewSessionAppliesTheHistoryLimit(t *testing.T) {
	ctx := context.Background()
	tm := testTmux(t)
	tm.HistoryLimit = 12345

	prog, args := tm.NewSessionArgs(t.TempDir(), "sh", []string{"-c", "sleep 30"})
	s, err := pty.Start(ctx, pty.Spec{Prog: prog, Args: args, Cols: 100, Rows: 30})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = s.Close() }()
	if err := tm.StatusOff(ctx); err != nil { // also waits for the session
		t.Fatalf("status off: %v", err)
	}

	out, err := exec.CommandContext(ctx, "tmux", "-L", tm.Socket,
		"display-message", "-p", "-t", tm.Session, "#{history_limit}").Output()
	if err != nil {
		t.Fatalf("display-message: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != "12345" {
		t.Fatalf("history_limit = %q, want 12345", got)
	}
}

func TestNewSessionArgsWithoutAHistoryLimitLeavesTmuxDefault(t *testing.T) {
	_, args := pty.Tmux{Session: "s"}.NewSessionArgs("/w", "claude", nil)
	if slices.Contains(args, "history-limit") {
		t.Fatalf("args = %v, want no history-limit when none is set", args)
	}
	_, args = pty.Tmux{Session: "s", HistoryLimit: 500}.NewSessionArgs("/w", "claude", nil)
	want := []string{"start-server", ";", "set-option", "-g", "history-limit", "500", ";",
		"new-session", "-A", "-s", "s", "-c", "/w", "claude"}
	if !slices.Equal(args, want) {
		t.Fatalf("args = %q, want %q", args, want)
	}
}

func TestNewSessionArgsWithViewerFeatures(t *testing.T) {
	_, args := pty.Tmux{Session: "s", ViewerFeatures: true}.NewSessionArgs("/w", "claude", nil)
	want := []string{"-T", "clipboard,hyperlinks",
		"new-session", "-A", "-s", "s", "-e", "FORCE_HYPERLINK=1", "-c", "/w", "claude"}
	if !slices.Equal(args, want) {
		t.Fatalf("args = %q, want %q", args, want)
	}
}

// tmux before 3.2 has neither -T nor new-session -e, and refuses the whole
// command, so the agent would not start at all.
func TestVersionAtLeast(t *testing.T) {
	for v, want := range map[string]bool{
		"tmux 3.4\n":       true,
		"tmux 3.2a":        true,
		"tmux 3.10":        true,
		"tmux next-3.6":    true,
		"tmux 4.0":         true,
		"tmux 3.1c":        false,
		"tmux 2.9":         false,
		"tmux openbsd-7.6": false,
		"":                 false,
	} {
		if got := pty.VersionAtLeast(v, 3, 2); got != want {
			t.Errorf("VersionAtLeast(%q, 3, 2) = %v, want %v", v, got, want)
		}
	}
}

func TestExistsFollowsTheSession(t *testing.T) {
	ctx := context.Background()
	tm := testTmux(t)
	if tm.Exists(ctx) {
		t.Fatal("session exists before it was created")
	}
	prog, args := tm.NewSessionArgs(t.TempDir(), "sh", []string{"-c", "sleep 30"})
	s, err := pty.Start(ctx, pty.Spec{Prog: prog, Args: args, Cols: 100, Rows: 30})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = s.Close() }()
	if err := tm.StatusOff(ctx); err != nil {
		t.Fatalf("status off: %v", err)
	}
	if !tm.Exists(ctx) {
		t.Fatal("Exists = false for a running session")
	}
	// A name that is only a prefix of the session's must not match.
	if (pty.Tmux{Socket: tm.Socket, Session: "pro"}).Exists(ctx) {
		t.Fatal("Exists matched a prefix of the session name")
	}
}

// Hangup detaches a tmux client: it exits, Wait reaps it, and the session
// keeps running.
func TestHangupDetachesTheClientAndKeepsTheSession(t *testing.T) {
	ctx := context.Background()
	tm := testTmux(t)
	prog, args := tm.NewSessionArgs(t.TempDir(), "sh", []string{"-c", "sleep 30"})
	s, err := pty.Start(ctx, pty.Spec{Prog: prog, Args: args, Cols: 100, Rows: 30})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := tm.StatusOff(ctx); err != nil {
		t.Fatalf("status off: %v", err)
	}
	if err := s.Hangup(); err != nil {
		t.Fatalf("hangup: %v", err)
	}
	waited := make(chan error, 1)
	go func() { waited <- s.Wait() }()
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
		t.Fatal("tmux client did not exit on SIGHUP")
	}
	_ = s.Close()
	if !tm.Exists(ctx) {
		t.Fatal("the tmux session ended with its client")
	}
}

// A session records what it runs in user options set in the same invocation
// that creates it (D-035), and they can be read back one by one or for every
// session at once.
func TestNewSessionRecordsUserOptions(t *testing.T) {
	ctx := context.Background()
	tm := testTmux(t)
	tm.Session = "ro-main"
	dir := t.TempDir()

	prog, args := tm.NewSessionArgs(dir, "sh", []string{"-c", "sleep 30"},
		pty.UserOption{Name: "@ro_agent", Value: "codex"}, pty.UserOption{Name: "@ro_dir", Value: dir + "/with space"})
	s, err := pty.Start(ctx, pty.Spec{Prog: prog, Args: args, Cols: 100, Rows: 30})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = s.Close() }()
	if err := tm.StatusOff(ctx); err != nil {
		t.Fatalf("status off: %v", err)
	}

	waitFor(t, func() bool {
		v, err := tm.Option(ctx, "@ro_agent")
		return err == nil && v == "codex"
	})
	if v, err := tm.Option(ctx, "@ro_dir"); err != nil || v != dir+"/with space" {
		t.Fatalf("@ro_dir = %q, %v", v, err)
	}
	if v, err := tm.Option(ctx, "@ro_unset"); err != nil || v != "" {
		t.Fatalf("unset option = %q, %v; want empty", v, err)
	}

	// A second session without options, and one whose name the first is a
	// prefix of: options are per session and targets are exact.
	other := pty.Tmux{Socket: tm.Socket, Session: "ro-main2"}
	if err := exec.CommandContext(ctx, "tmux", "-L", tm.Socket, "new-session", "-d", "-s", other.Session, "sleep", "30").Run(); err != nil {
		t.Fatalf("second session: %v", err)
	}
	if v, err := other.Option(ctx, "@ro_agent"); err != nil || v != "" {
		t.Fatalf("second session @ro_agent = %q, %v; want empty", v, err)
	}

	list, err := tm.ListSessions(ctx, "@ro_agent", "@ro_dir")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	got := map[string][2]string{}
	for _, s := range list {
		got[s.Name] = [2]string{s.Options["@ro_agent"], s.Options["@ro_dir"]}
	}
	want := map[string][2]string{"ro-main": {"codex", dir + "/with space"}, "ro-main2": {"", ""}}
	if len(got) != len(want) || got["ro-main"] != want["ro-main"] || got["ro-main2"] != want["ro-main2"] {
		t.Fatalf("ListSessions = %v, want %v", got, want)
	}
}

// Attaching to an existing session with -A runs the option commands too, so
// they must agree with what the session runs; here they do, and nothing is
// lost.
func TestAttachingKeepsRecordedOptions(t *testing.T) {
	ctx := context.Background()
	tm := testTmux(t)
	dir := t.TempDir()
	opt := pty.UserOption{Name: "@ro_agent", Value: "opencode"}

	for range 2 {
		prog, args := tm.NewSessionArgs(dir, "sh", []string{"-c", "sleep 30"}, opt)
		s, err := pty.Start(ctx, pty.Spec{Prog: prog, Args: args, Cols: 100, Rows: 30})
		if err != nil {
			t.Fatalf("start: %v", err)
		}
		if err := tm.StatusOff(ctx); err != nil {
			t.Fatalf("status off: %v", err)
		}
		waitFor(t, func() bool {
			v, err := tm.Option(ctx, "@ro_agent")
			return err == nil && v == "opencode"
		})
		_ = s.Hangup()
		_ = s.Wait()
		_ = s.Close()
	}
	if !tm.Exists(ctx) {
		t.Fatal("session ended after its clients detached")
	}
}

func TestListSessionsWithNoServerIsEmpty(t *testing.T) {
	tm := testTmux(t)
	list, err := tm.ListSessions(context.Background(), "@ro_agent")
	if err != nil || len(list) != 0 {
		t.Fatalf("ListSessions with no server = %v, %v; want none and no error", list, err)
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met within 5s")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// tmux drops OSC 8 for a client it does not know supports it, so a URL the
// agent wraps over several rows opened only its first row in the viewer. The
// server here was started by someone else first, as a developer's would be.
func TestHyperlinksReachTheViewer(t *testing.T) {
	ctx := context.Background()
	tm := testTmux(t)
	if !tm.SupportsViewerFeatures(ctx) {
		t.Skip("tmux older than 3.2")
	}
	tm.ViewerFeatures = true
	if out, err := exec.CommandContext(ctx, "tmux", "-L", tm.Socket, "-f", "/dev/null",
		"new-session", "-d", "-s", "other", "sleep 30").CombinedOutput(); err != nil {
		t.Fatalf("start another session: %v: %s", err, out)
	}

	script := `printf 'fh=%s;\n' "$FORCE_HYPERLINK"; ` +
		`printf '\033]8;;https://example.com/wrapped/target\033\\link\033]8;;\033\\\n'; sleep 30`
	prog, args := tm.NewSessionArgs(t.TempDir(), "sh", []string{"-c", script})
	s, err := pty.Start(ctx, pty.Spec{Prog: prog, Args: args, Cols: 100, Rows: 30})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = s.Close() }()
	got := readUntil(t, s, "https://example.com/wrapped/target")
	if !strings.Contains(got, "fh=1;") {
		t.Fatalf("output = %q, want the agent to see FORCE_HYPERLINK=1", got)
	}
}

// Claude Code copies with tmux load-buffer -w, which reaches the viewer as
// OSC 52. A program that prints OSC 52 itself must not set the viewer's
// clipboard: catting a file could otherwise replace it.
func TestOnlyTmuxCopiesReachTheViewerClipboard(t *testing.T) {
	ctx := context.Background()
	tm := testTmux(t)
	tm.ViewerFeatures = tm.SupportsViewerFeatures(ctx)

	// base64: raw-copy, tmux-copy.
	script := `printf '\033]52;c;cmF3LWNvcHk=\a'; printf tmux-copy | tmux load-buffer -w -; ` +
		`sleep 0.2; printf 'copy-done\n'; sleep 30`
	prog, args := tm.NewSessionArgs(t.TempDir(), "sh", []string{"-c", script})
	s, err := pty.Start(ctx, pty.Spec{Prog: prog, Args: args, Cols: 100, Rows: 30})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = s.Close() }()
	got := readUntil(t, s, "copy-done")
	if !strings.Contains(got, "dG11eC1jb3B5") {
		t.Fatalf("output = %q, want tmux's copy as OSC 52", got)
	}
	if strings.Contains(got, "cmF3LWNvcHk=") {
		t.Fatalf("output = %q, want a program's own OSC 52 dropped", got)
	}
}

// The features belong to the worker's client and its session: a developer's
// own tmux server, and the sessions they start on it, are left as they were.
func TestViewerFeaturesLeaveTheServerAlone(t *testing.T) {
	ctx := context.Background()
	tm := testTmux(t)
	if !tm.SupportsViewerFeatures(ctx) {
		t.Skip("tmux older than 3.2")
	}
	tm.ViewerFeatures = true
	prog, args := tm.NewSessionArgs(t.TempDir(), "sh", []string{"-c", "printf 'up\\n'; sleep 30"})
	s, err := pty.Start(ctx, pty.Spec{Prog: prog, Args: args, Cols: 100, Rows: 30})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = s.Close() }()
	readUntil(t, s, "up")

	tmux := func(args ...string) string {
		out, _ := exec.CommandContext(ctx, "tmux", append([]string{"-L", tm.Socket}, args...)...).CombinedOutput()
		return string(out)
	}
	if got := tmux("show-options", "-s", "terminal-features"); strings.Contains(got, "hyperlinks") {
		t.Fatalf("server terminal-features = %q, want them untouched", got)
	}
	if got := tmux("show-environment", "-g", "FORCE_HYPERLINK"); strings.Contains(got, "FORCE_HYPERLINK=") {
		t.Fatalf("global environment = %q, want FORCE_HYPERLINK only in the session", got)
	}
}
