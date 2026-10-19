package session

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/pty"
)

// TestSessionID is the id the test constructors assign.
const TestSessionID = "tsess_00000000000000000000000000"

var testConfig = Config{
	Agent: "claude-code", TmuxSession: "probe", WorkspaceDir: "/tmp",
	SnapshotLines: 100, Cols: 80, Rows: 24,
}

func testLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// NewForTest returns a runtime with no terminal. With a non-nil send it is
// as if Connected had run with terminal support and TestSessionID had been
// assigned; with nil it is offline and unassigned.
func NewForTest(t *testing.T, send func(*workerv1.WorkerMessage) bool) *Runtime {
	t.Helper()
	r := NewWithBackend(testConfig, testLog(), nil)
	t.Cleanup(func() { _ = r.Close() })
	if send != nil {
		r.mu.Lock()
		r.send, r.sessionID = send, TestSessionID
		r.mu.Unlock()
	}
	return r
}

// NewWithBackendForTest returns a started runtime on b. A non-nil send is
// connected and assigned as in NewForTest.
func NewWithBackendForTest(t *testing.T, b Backend, send func(*workerv1.WorkerMessage) bool) *Runtime {
	t.Helper()
	r := NewWithBackend(testConfig, testLog(), b)
	t.Cleanup(func() { _ = r.Close() })
	if send != nil {
		r.Connected([]string{workerws.FeatureTerminalSessions}, send)
		r.OnAssigned(&workerv1.SessionAssigned{SessionId: TestSessionID})
	}
	if err := r.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	return r
}

// PumpOnce publishes b as the pty would, in maxChunk reads.
func (r *Runtime) PumpOnce(b []byte) {
	for len(b) > 0 {
		n := min(len(b), maxChunk)
		r.publish(append([]byte(nil), b[:n]...))
		b = b[n:]
	}
}

// EmitSnapshot sends data to viewerID as an attach would.
func (r *Runtime) EmitSnapshot(viewerID string, data []byte) {
	r.mu.Lock()
	gen, id := r.gen, r.sessionID
	r.mu.Unlock()
	r.emitSnapshot(context.Background(), gen, id, viewerID, data)
}

// execBackend runs a program directly on a pty, with no tmux: the session
// ends when the program does.
type execBackend struct {
	prog string
	args []string
}

func (b execBackend) Start(ctx context.Context, cols, rows uint16) (Terminal, error) {
	return pty.Start(context.Background(), pty.Spec{Prog: b.prog, Args: b.args, Cols: cols, Rows: rows})
}
func (execBackend) Capture(context.Context, int) ([]byte, error) { return nil, nil }
func (execBackend) Alive(context.Context) bool                   { return false }
func (execBackend) Kill(context.Context) error                   { return nil }

// NewPTYForTest returns an unstarted runtime that runs prog on a real pty
// without tmux.
func NewPTYForTest(t *testing.T, prog string, args ...string) *Runtime {
	t.Helper()
	r := NewWithBackend(testConfig, testLog(), execBackend{prog: prog, args: args})
	t.Cleanup(func() { _ = r.Close() })
	return r
}

// NewTmuxForTest returns an unstarted runtime that runs prog in tmux session
// "probe" on a private socket, with the given history limit.
func NewTmuxForTest(t *testing.T, socket string, historyLimit int, prog string, args ...string) *Runtime {
	t.Helper()
	cfg := testConfig
	cfg.WorkspaceDir = t.TempDir()
	cfg.HistoryLimit = historyLimit
	b := &TmuxBackend{
		Tmux: pty.Tmux{Socket: socket, Session: "probe", HistoryLimit: historyLimit},
		Dir:  cfg.WorkspaceDir, Prog: prog, Args: args, Log: testLog(),
	}
	r := NewWithBackend(cfg, testLog(), b)
	t.Cleanup(func() { _ = r.Close() })
	return r
}

// ChildPID is the pid of the current pty client.
func (r *Runtime) ChildPID(t *testing.T) int {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.term.(interface{ Pid() int })
	if !ok {
		t.Fatalf("terminal %T has no pid", r.term)
	}
	return p.Pid()
}

// SetKillAfterForTest shortens how long Close waits after SIGHUP.
func SetKillAfterForTest(r *Runtime, d time.Duration) { r.killAfter = d }

// BackendOptionsForTest returns the tmux options New's backend sets.
func BackendOptionsForTest(t *testing.T, cfg Config) []pty.UserOption {
	t.Helper()
	r, err := New(cfg, testLog())
	if err != nil {
		t.Fatal(err)
	}
	return r.backend.(*TmuxBackend).Options
}
