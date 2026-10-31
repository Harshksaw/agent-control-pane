package hometools

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/pty"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session"
)

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// fakeHome is a Home slot whose pane process a test sets; pid 0 means no
// Home agent runs.
type fakeHome struct {
	mu  sync.Mutex
	id  string
	pid int
}

func (f *fakeHome) set(pid int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pid = pid
}

func (f *fakeHome) Home(context.Context) (string, pty.Pane, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pid == 0 {
		return "", pty.Pane{}, session.ErrNoHome
	}
	return f.id, pty.Pane{PID: f.pid}, nil
}

// echo answers every call with its tool and arguments, and counts them.
type echo struct {
	mu    sync.Mutex
	calls int
}

func (e *echo) Handle(_ context.Context, tool string, args json.RawMessage) (any, error) {
	e.mu.Lock()
	e.calls++
	e.mu.Unlock()
	if tool == "fail" {
		return nil, errors.New("it failed")
	}
	return map[string]any{"tool": tool, "args": args}, nil
}

func (e *echo) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.calls
}

// stateDir is a private state directory, as the worker's is.
func stateDir(t *testing.T) string {
	t.Helper()
	if !Supported {
		t.Skip("the Home socket's checks need Linux")
	}
	d := t.TempDir()
	if err := os.Chmod(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

// serve starts a server in a new state directory whose Home pane is this
// test's own process, so the test's calls come from inside the Home tab.
// adjust, if set, changes the server before it serves.
func serve(t *testing.T, adjust func(*Server)) (dir string, home *fakeHome, h *echo) {
	t.Helper()
	dir = stateDir(t)
	home, h = &fakeHome{id: "tsess_home", pid: os.Getpid()}, &echo{}
	s, err := newServer(dir, home, h, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	if adjust != nil {
		adjust(s)
	}
	s.start()
	t.Cleanup(func() { _ = s.Close() })
	return dir, home, h
}

func TestACallFromInsideTheHomeTabIsAnswered(t *testing.T) {
	dir, _, h := serve(t, nil)
	raw, err := Call(context.Background(), dir, "list_agents", map[string]string{"x": "y"})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Tool string
		Args map[string]string
	}
	if err := json.Unmarshal(raw, &got); err != nil || got.Tool != "list_agents" || got.Args["x"] != "y" {
		t.Fatalf("result %s, %v", raw, err)
	}
	if _, err := Call(context.Background(), dir, "fail", nil); err == nil || err.Error() != "it failed" {
		t.Fatalf("a failing tool: %v", err)
	}
	if h.count() != 2 {
		t.Fatalf("%d calls handled", h.count())
	}
}

// The socket and token are the worker user's alone, and the token is 32
// random bytes, hex. Close removes the socket.
func TestTheSocketAndTokenArePrivate(t *testing.T) {
	dir := stateDir(t)
	s, err := Listen(dir, &fakeHome{}, &echo{}, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	sock, err := os.Lstat(filepath.Join(dir, SocketFile))
	if err != nil || sock.Mode().Type() != os.ModeSocket || sock.Mode().Perm() != 0o600 {
		t.Fatalf("socket: %v, %v", sock, err)
	}
	tok, err := os.Lstat(filepath.Join(dir, TokenFile))
	if err != nil || tok.Mode().Perm() != 0o600 {
		t.Fatalf("token: %v, %v", tok, err)
	}
	first, _ := readToken(dir)
	if len(first) != 64 || strings.Trim(first, "0123456789abcdef") != "" {
		t.Fatalf("token %q is not 32 bytes of hex", first)
	}
	if err := RenewToken(dir); err != nil {
		t.Fatal(err)
	}
	if second, _ := readToken(dir); second == first || len(second) != 64 {
		t.Fatalf("renewed token %q", second)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, SocketFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket after Close: %v", err)
	}
	// A restarted worker replaces the socket and keeps the token: the
	// running Home agent's server reads it on every call.
	kept, _ := readToken(dir)
	s, err = Listen(dir, &fakeHome{}, &echo{}, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if again, _ := readToken(dir); again != kept {
		t.Fatal("a restart renewed the token")
	}
}

// Check 1: a peer of another user is refused.
func TestAnotherUserIsRefused(t *testing.T) {
	dir, _, h := serve(t, func(s *Server) { s.uid = os.Getuid() + 1 })
	if _, err := Call(context.Background(), dir, "list_agents", nil); !errors.Is(err, errRefused) {
		t.Fatalf("Call = %v, want refused", err)
	}
	if h.count() != 0 {
		t.Fatal("a refused call was handled")
	}
}

// Check 2: a process outside the Home pane's tree is refused, and no Home
// agent at all is said so.
func TestAPeerOutsideTheHomeTabIsRefused(t *testing.T) {
	dir, home, h := serve(t, nil)
	other := exec.Command("sleep", "30")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Process.Kill(); _ = other.Wait() }()
	// The Home pane is a process this test does not descend from.
	home.set(other.Process.Pid)
	if _, err := Call(context.Background(), dir, "list_agents", nil); !errors.Is(err, errRefused) {
		t.Fatalf("Call = %v, want refused", err)
	}
	home.set(0)
	if _, err := Call(context.Background(), dir, "list_agents", nil); err == nil || err.Error() != session.ErrNoHome.Error() {
		t.Fatalf("Call with no Home agent = %v", err)
	}
	if h.count() != 0 {
		t.Fatal("a refused call was handled")
	}
}

// Check 3: a wrong token, or one from before the Home tab restarted, is
// refused.
func TestAWrongOrStaleTokenIsRefused(t *testing.T) {
	dir, _, h := serve(t, nil)
	old, _ := readToken(dir)
	if got := rawCall(t, dir, old); !strings.Contains(got, `"result"`) {
		t.Fatalf("the current token: %q", got)
	}
	if err := RenewToken(dir); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{old, "", strings.Repeat("0", 64), old + "0"} {
		if got := rawCall(t, dir, token); got != "" {
			t.Errorf("token %q answered %q", token, got)
		}
	}
	if h.count() != 1 {
		t.Fatalf("%d calls handled, want the first only", h.count())
	}
	// Without a token file the server refuses everything.
	if err := os.Remove(filepath.Join(dir, TokenFile)); err != nil {
		t.Fatal(err)
	}
	if got := rawCall(t, dir, ""); got != "" {
		t.Fatalf("no token file: %q", got)
	}
}

// rawCall sends token and one call, and returns the answer line, "" when
// the server closed without one.
func rawCall(t *testing.T, dir, token string) string {
	t.Helper()
	c, err := net.Dial("unix", filepath.Join(dir, SocketFile))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	h, _ := json.Marshal(hello{Token: token})
	_, _ = c.Write(append(h, '\n'))
	_, _ = c.Write([]byte(`{"tool":"list_agents"}` + "\n"))
	line, _ := bufio.NewReader(c).ReadString('\n')
	return line
}

func TestWithoutASocketTheHomeTabIsNotRunning(t *testing.T) {
	dir := stateDir(t)
	if _, err := Call(context.Background(), dir, "list_agents", nil); !errors.Is(err, session.ErrNoHome) {
		t.Fatalf("no token, no socket: %v", err)
	}
	if err := RenewToken(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := Call(context.Background(), dir, "list_agents", nil); !errors.Is(err, session.ErrNoHome) {
		t.Fatalf("a token, no socket: %v", err)
	}
}

// The process shapes H0 saw between the Home pane and the MCP server, and
// the walks that must fail closed.
func TestDescendsWalksUpToThePane(t *testing.T) {
	tree := map[int]int{
		100: 10,           // claude-code: the server is the pane's child
		201: 200, 200: 20, // codex: server <- codex <- node (the pane)
		301: 300, 300: 30, // opencode: server <- opencode <- opencode (the pane)
		400: 1,             // reparented to init: it left the tree
		500: 501, 501: 500, // a loop, which /proc cannot hold, ends too
		10: 1, 20: 1, 30: 1,
	}
	s := &Server{parent: func(pid int) (int, error) {
		if p, ok := tree[pid]; ok {
			return p, nil
		}
		return 0, os.ErrNotExist // the process is gone
	}}
	for _, c := range []struct {
		pid, pane int
		want      bool
	}{
		{100, 10, true}, {201, 20, true}, {301, 30, true}, {10, 10, true},
		{100, 20, false}, {400, 10, false}, {500, 10, false}, {999, 10, false}, {1, 10, false},
	} {
		if got := s.descends(c.pid, c.pane); got != c.want {
			t.Errorf("descends(%d, %d) = %v, want %v", c.pid, c.pane, got, c.want)
		}
	}
}

// The real /proc: this process descends from its parent and from itself,
// not from a child it started.
func TestParentReadsProc(t *testing.T) {
	if !Supported {
		t.Skip("Linux only")
	}
	if p, err := parent(os.Getpid()); err != nil || p != os.Getppid() {
		t.Fatalf("parent = %d, %v; want %d", p, err, os.Getppid())
	}
	s := &Server{parent: parent}
	child := exec.Command("sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Process.Kill(); _ = child.Wait() }()
	if !s.descends(os.Getpid(), os.Getppid()) || !s.descends(child.Process.Pid, os.Getpid()) || s.descends(os.Getpid(), child.Process.Pid) {
		t.Fatal("descends disagrees with /proc")
	}
}
