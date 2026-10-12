package daemon_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/config"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/agents"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/daemon"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session/sessiontest"
)

const sessionID = "tsess_00000000000000000000000000"

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestLoadConfigReadsTheSessionSettings(t *testing.T) {
	cfg, err := daemon.LoadConfig(config.FromMap(map[string]string{
		"RO_WORKER_STATE_DIR": t.TempDir(),
		"RO_WORKSPACE_DIR":    "/srv/repo",
		"RO_AGENT":            "claude-code",
		"RO_TMUX_SESSION":     "main-2",
	}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	s := cfg.Session
	if s.Agent != "claude-code" || s.TmuxSession != "main-2" || s.WorkspaceDir != "/srv/repo" {
		t.Fatalf("session config = %+v", s)
	}
	if s.HistoryLimit != 50000 || s.SnapshotLines != 50000 {
		t.Fatalf("history %d, snapshot %d: want both to default to 50000 (D-013)", s.HistoryLimit, s.SnapshotLines)
	}

	cfg, err = daemon.LoadConfig(config.FromMap(map[string]string{
		"RO_WORKER_STATE_DIR":   t.TempDir(),
		"RO_TMUX_HISTORY_LIMIT": "9000",
	}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Session.Agent != "claude-code" || cfg.Session.TmuxSession != "ro-main" {
		t.Fatalf("defaults = %+v", cfg.Session)
	}
	if cfg.Session.SnapshotLines != 9000 {
		t.Fatalf("snapshot lines = %d, want it to follow the history limit", cfg.Session.SnapshotLines)
	}

	if _, err := daemon.LoadConfig(config.FromMap(map[string]string{
		"RO_WORKER_STATE_DIR": t.TempDir(), "RO_SNAPSHOT_LINES": "many",
	})); err == nil {
		t.Fatal("an invalid RO_SNAPSHOT_LINES loaded without an error")
	}
}

// A worker configured with an adapter it does not have refuses to start, and
// never registers with the control plane.
func TestRunRefusesAnUnknownAdapter(t *testing.T) {
	var dials atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { dials.Add(1) }))
	defer srv.Close()

	cfg := daemon.Config{
		ControlPlaneURL: srv.URL, WorkerID: ids.New(ids.Worker), StateDir: t.TempDir(),
	}
	cfg.Session.Agent = "no-such-agent"
	cfg.Session.TmuxSession = "ro-main"
	cfg.Session.WorkspaceDir = t.TempDir()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := daemon.Run(ctx, cfg, quietLog())
	if err == nil || !strings.Contains(err.Error(), "no-such-agent") || !strings.Contains(err.Error(), "claude-code") {
		t.Fatalf("err = %v, want a refusal naming the unknown adapter and the known ones", err)
	}
	if dials.Load() != 0 {
		t.Fatal("dialled the control plane with an unknown adapter")
	}
}

func TestRunRefusesAMissingWorkspace(t *testing.T) {
	cfg := daemon.Config{ControlPlaneURL: "http://127.0.0.1:1", WorkerID: ids.New(ids.Worker), StateDir: t.TempDir()}
	cfg.Session.Agent = "claude-code"
	cfg.Session.TmuxSession = "ro-main"
	err := daemon.Run(context.Background(), cfg, quietLog())
	if err == nil || !strings.Contains(err.Error(), "RO_WORKSPACE_DIR") {
		t.Fatalf("err = %v, want a refusal naming RO_WORKSPACE_DIR", err)
	}
}

// fakeControlPlane welcomes every connection with terminal support, assigns
// sessionID to each announce, and records what the worker sends.
type fakeControlPlane struct {
	*httptest.Server
	hellos chan *workerv1.WorkerHello
	got    chan *workerv1.WorkerMessage
	conns  chan *websocket.Conn
	// current is the latest connection's outbound queue.
	current atomic.Pointer[chan *workerv1.ControlPlaneMessage]
}

// toWorker queues msg on the latest connection.
func (cp *fakeControlPlane) toWorker(msg *workerv1.ControlPlaneMessage) { *cp.current.Load() <- msg }

func newFakeControlPlane(t *testing.T) *fakeControlPlane {
	t.Helper()
	cp := &fakeControlPlane{
		hellos: make(chan *workerv1.WorkerHello, 8), got: make(chan *workerv1.WorkerMessage, 1024),
		conns: make(chan *websocket.Conn, 8),
	}
	cp.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		conn.SetReadLimit(workerws.MaxFrameBytes)
		ctx := r.Context()
		var hello workerv1.WorkerMessage
		if err := workerws.Read(ctx, conn, &hello); err != nil {
			return
		}
		cp.hellos <- hello.GetHello()
		if err := workerws.Write(ctx, conn, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_Welcome{
			Welcome: &workerv1.WorkerWelcome{
				WorkerSessionId: ids.New(ids.WorkerSession), SelectedProtocolVersion: "v1",
				HeartbeatIntervalSeconds: 1, Features: []string{workerws.FeatureTerminalSessions},
			}}}); err != nil {
			return
		}
		// One writer per connection, fed by the reader and by the test.
		out := make(chan *workerv1.ControlPlaneMessage, 64)
		cp.current.Store(&out)
		cp.conns <- conn
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case m := <-out:
					if workerws.Write(ctx, conn, m) != nil {
						return
					}
				}
			}
		}()
		for {
			var msg workerv1.WorkerMessage
			if err := workerws.Read(ctx, conn, &msg); err != nil {
				return
			}
			switch b := msg.GetBody().(type) {
			case *workerv1.WorkerMessage_Heartbeat:
				out <- &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_HeartbeatAck{
					HeartbeatAck: &workerv1.WorkerHeartbeatAck{Sequence: b.Heartbeat.GetSequence()}}}
				continue
			case *workerv1.WorkerMessage_SessionAnnounce:
				out <- &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionAssigned{
					SessionAssigned: &workerv1.SessionAssigned{SessionId: sessionID}}}
			}
			cp.got <- &msg
		}
	}))
	t.Cleanup(cp.Close)
	return cp
}

// next returns the next recorded message that match accepts.
func (cp *fakeControlPlane) next(t *testing.T, match func(*workerv1.WorkerMessage) bool) *workerv1.WorkerMessage {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m := <-cp.got:
			if match(m) {
				return m
			}
		case <-deadline:
			t.Fatal("expected message never arrived")
			return nil
		}
	}
}

// The whole worker on a fake terminal: it reports its adapters, announces,
// streams output under the assigned id, applies input, and survives a
// reconnect without starting a second client.
func TestWorkerStreamsAndSurvivesAReconnect(t *testing.T) {
	cp := newFakeControlPlane(t)
	fb := sessiontest.NewBackend([]byte("scrollback"))

	cfg := daemon.Config{
		ControlPlaneURL: cp.URL, WorkerID: ids.New(ids.Worker), StateDir: t.TempDir(),
		MinBackoff: 10 * time.Millisecond, MaxBackoff: 50 * time.Millisecond,
	}
	cfg.Session.Agent = "claude-code"
	cfg.Session.TmuxSession = "ro-main"
	cfg.Session.WorkspaceDir = "/srv/repo"

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- daemon.RunWithBackend(ctx, cfg, quietLog(), fb) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("worker did not stop")
		}
	})

	hello := <-cp.hellos
	if got := hello.GetCapabilities().GetAgents(); !slices.Equal(got, agents.Names()) {
		t.Fatalf("capabilities.agents = %v, want %v", got, agents.Names())
	}
	if got := hello.GetCapabilities().GetFeatures(); !slices.Contains(got, "pty") || !slices.Contains(got, "tmux") {
		t.Fatalf("capabilities.features = %v, want pty and tmux", got)
	}
	a := cp.next(t, func(m *workerv1.WorkerMessage) bool { return m.GetSessionAnnounce() != nil }).GetSessionAnnounce()
	if a.GetTmuxName() != "ro-main" || a.GetAgentType() != "claude-code" || a.GetWorkspaceDir() != "/srv/repo" {
		t.Fatalf("announce = %v", a)
	}

	// Assignment makes the worker report its state at once; output before
	// that is dropped by design, so wait for it.
	assigned := func() {
		t.Helper()
		st := cp.next(t, func(m *workerv1.WorkerMessage) bool { return m.GetSessionStatus() != nil }).GetSessionStatus()
		if st.GetSessionId() != sessionID || st.GetState() != workerv1.SessionStatus_STATE_RUNNING {
			t.Fatalf("status = %v, want RUNNING for %s", st, sessionID)
		}
	}
	assigned()

	printed := func(text string) {
		t.Helper()
		if err := fb.Print([]byte(text)); err != nil {
			t.Fatalf("print: %v", err)
		}
		cp.next(t, func(m *workerv1.WorkerMessage) bool {
			o := m.GetSessionOutput()
			return o != nil && o.GetSessionId() == sessionID && string(o.GetData()) == text
		})
	}
	printed("hello\r\n")

	cp.toWorker(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionInput{
		SessionInput: &workerv1.SessionInput{SessionId: sessionID, Data: []byte("ls\r")}}})
	if in, ok := fb.ReadInput(5 * time.Second); !ok || string(in) != "ls\r" {
		t.Fatalf("pty input = %q, want ls\\r unchanged", in)
	}

	// Drop the connection from the control plane's side, as a network
	// failure would. The worker reconnects and announces again.
	_ = (<-cp.conns).CloseNow()
	<-cp.hellos
	cp.next(t, func(m *workerv1.WorkerMessage) bool { return m.GetSessionAnnounce() != nil })
	assigned()

	cp.toWorker(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionAttach{
		SessionAttach: &workerv1.SessionAttach{SessionId: sessionID, ViewerId: "v1", Cols: 100, Rows: 30}}})
	s := cp.next(t, func(m *workerv1.WorkerMessage) bool { return m.GetSessionSnapshot() != nil }).GetSessionSnapshot()
	if string(s.GetData()) != "scrollback" || !s.GetFinal() || s.GetViewerId() != "v1" {
		t.Fatalf("snapshot = %v, want the fake scrollback in one final frame for v1", s)
	}
	printed("after reconnect\r\n")

	if n := fb.Starts(); n != 1 {
		t.Fatalf("the terminal was started %d times, want once across a reconnect", n)
	}
}
