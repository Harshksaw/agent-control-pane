package terminals_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store/memory"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/terminals"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/clock"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

// stack is the control plane's terminal path in process: the real gateway,
// registry, bridge, hub and endpoints on one server, over the memory store.
type stack struct {
	st   store.Store
	ws   *workers.Service
	svc  *terminals.Service
	hub  *terminals.Hub
	base string // http://127.0.0.1:port
}

func startStack(t *testing.T, originPatterns ...string) *stack {
	t.Helper()
	return startStackOn(t, nil, originPatterns...)
}

// startStackOn serves the stack on ln, or on a random local port if ln is
// nil.
func startStackOn(t *testing.T, ln net.Listener, originPatterns ...string) *stack {
	t.Helper()
	st := memory.New()
	ws, err := workers.NewService(st, clock.Real{}, workers.Config{HeartbeatInterval: time.Second, SessionTimeout: 3 * time.Second}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	svc := terminals.New(st, clock.Real{}, quiet)
	hub := terminals.NewHub()
	reg := gateway.NewRegistry()
	bridge := terminals.NewBridge(svc, hub, reg, quiet)
	gw := gateway.New(ws, reg, bridge, 3*time.Second, quiet)
	e := terminals.NewEndpoints(svc, hub, bridge, originPatterns, quiet)

	mux := http.NewServeMux()
	mux.Handle("GET "+gateway.Path, gw)
	mux.Handle("GET /api/v1/sessions/{id}/stream", signedIn(owner, e.ServeStream))
	mux.Handle("GET /api/v1/workers/{id}/sessions", signedIn(owner, e.ListForWorker))
	srv := httptest.NewUnstartedServer(mux)
	if ln != nil {
		_ = srv.Listener.Close()
		srv.Listener = ln
	}
	srv.Start()
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = gw.Drain(ctx)
	})
	return &stack{st: st, ws: ws, svc: svc, hub: hub, base: srv.URL}
}

func (s *stack) url(path string) string { return "ws" + strings.TrimPrefix(s.base, "http") + path }

// fakeWorker speaks the worker protocol with no PTY behind it.
type fakeWorker struct {
	t       *testing.T
	conn    *websocket.Conn
	id      string
	session string // terminal session id, once assigned
}

func connectWorker(t *testing.T, s *stack, workerID string) *fakeWorker {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, s.url(gateway.Path), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + s.join(t, workerID)}},
	})
	if err != nil {
		t.Fatalf("dial worker: %v", err)
	}
	t.Cleanup(func() { conn.CloseNow() })
	conn.SetReadLimit(workerws.MaxFrameBytes)
	w := &fakeWorker{t: t, conn: conn, id: workerID}
	w.send(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_Hello{Hello: &workerv1.WorkerHello{
		WorkerId: workerID, WorkerVersion: "0.0.0-test", SupportedProtocolVersions: []string{worker.ProtocolV1},
		Os: runtime.GOOS, Architecture: runtime.GOARCH,
	}}})
	if w.next().GetWelcome() == nil {
		t.Fatal("want a welcome")
	}
	return w
}

// join joins the worker to owner, as ro-worker join would, and returns its
// secret. Joining again rotates the secret.
func (s *stack) join(t *testing.T, workerID string) string {
	t.Helper()
	ctx := context.Background()
	err := s.st.InTx(ctx, func(tx store.Tx) error {
		err := tx.CreateAccount(ctx, store.Account{ID: owner, Email: owner + "@example.com", CreatedAt: time.Now()})
		if errors.Is(err, store.ErrConflict) {
			return nil
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.ws.CreateJoinCode(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	j, err := s.ws.Join(ctx, workers.JoinRequest{Code: c.Code, WorkerID: workerID, OS: runtime.GOOS, Architecture: runtime.GOARCH}, "192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	return j.Secret
}

// announce announces ro-main and waits for its session id.
func (w *fakeWorker) announce() string {
	w.t.Helper()
	w.send(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionAnnounce{SessionAnnounce: &workerv1.SessionAnnounce{
		TmuxName: "ro-main", AgentType: "claude-code", WorkspaceDir: "/srv/project",
	}}})
	a := w.next().GetSessionAssigned()
	if a.GetSessionId() == "" {
		w.t.Fatalf("assigned = %v, want a session id", a)
	}
	w.session = a.GetSessionId()
	return w.session
}

func (w *fakeWorker) send(m *workerv1.WorkerMessage) {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := workerws.Write(ctx, w.conn, m); err != nil {
		w.t.Fatalf("worker write: %v", err)
	}
}

func (w *fakeWorker) next() *workerv1.ControlPlaneMessage {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var m workerv1.ControlPlaneMessage
	if err := workerws.Read(ctx, w.conn, &m); err != nil {
		w.t.Fatalf("worker read: %v", err)
	}
	return &m
}

func (w *fakeWorker) snapshot(viewerID, data string) {
	w.send(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionSnapshot{SessionSnapshot: &workerv1.SessionSnapshot{
		SessionId: w.session, ViewerId: viewerID, Data: []byte(data), Final: true,
	}}})
}

// browser is one tab on the stream.
type browser struct {
	t    *testing.T
	conn *websocket.Conn
}

func openTab(t *testing.T, s *stack, sessionID string, cols, rows uint16, opts *websocket.DialOptions) *browser {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, s.url("/api/v1/sessions/"+sessionID+"/stream"), opts)
	if err != nil {
		t.Fatalf("dial stream: %v", err)
	}
	t.Cleanup(func() { conn.CloseNow() })
	conn.SetReadLimit(1 << 20)
	b := &browser{t: t, conn: conn}
	b.send(resizeFrame(cols, rows))
	return b
}

func resizeFrame(cols, rows uint16) []byte {
	return []byte{0x02, byte(cols >> 8), byte(cols), byte(rows >> 8), byte(rows)}
}

func (b *browser) send(frame []byte) {
	b.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := b.conn.Write(ctx, websocket.MessageBinary, frame); err != nil {
		b.t.Fatalf("tab write: %v", err)
	}
}

func (b *browser) next() []byte {
	b.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, f, err := b.conn.Read(ctx)
	if err != nil {
		b.t.Fatalf("tab read: %v", err)
	}
	return f
}

func TestStreamCarriesAttachSnapshotInputResizeAndOutput(t *testing.T) {
	ctx := context.Background()
	s := startStack(t)
	w := connectWorker(t, s, ids.New(ids.Worker))
	sessionID := w.announce()

	tab := openTab(t, s, sessionID, 100, 30, nil)
	attach := w.next().GetSessionAttach()
	if attach.GetSessionId() != sessionID || attach.GetViewerId() == "" || attach.GetCols() != 100 || attach.GetRows() != 30 {
		t.Fatalf("attach = %v, want this session at 100x30 with a viewer id", attach)
	}

	w.snapshot(attach.GetViewerId(), "scrollback")
	if got := tab.next(); !bytes.Equal(got, terminals.EncodeSnapshot([]byte("scrollback"), true)) {
		t.Fatalf("tab got %q, want the final snapshot", got)
	}

	tab.send(append([]byte{0x01}, "ls\r\x03"...))
	in := w.next().GetSessionInput()
	if in.GetSessionId() != sessionID || string(in.GetData()) != "ls\r\x03" {
		t.Fatalf("input = %v, want the keystrokes unchanged", in)
	}

	tab.send(resizeFrame(132, 43))
	rs := w.next().GetSessionResize()
	if rs.GetSessionId() != sessionID || rs.GetCols() != 132 || rs.GetRows() != 43 {
		t.Fatalf("resize = %v, want 132x43", rs)
	}

	w.send(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionOutput{SessionOutput: &workerv1.SessionOutput{
		SessionId: sessionID, Seq: 1, Data: []byte("file.txt\r\n"),
	}}})
	if got := tab.next(); !bytes.Equal(got, terminals.EncodeOutput(1, []byte("file.txt\r\n"))) {
		t.Fatalf("tab got %q, want the output", got)
	}

	// Input is recorded as a byte count, never the bytes.
	evts, err := s.st.ListEventsUnscoped(ctx, events.SubjectTerminalSession, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	var inputs []events.Event
	for _, e := range evts {
		if e.Type == events.TerminalSessionInputSent {
			inputs = append(inputs, e)
		}
	}
	if len(inputs) != 1 {
		t.Fatalf("input events = %v, want one", inputs)
	}
	if p := inputs[0].Payload; len(p) != 1 || fmt.Sprint(p["bytes"]) != "4" {
		t.Fatalf("input event payload = %v, want only the count", p)
	}
}

func TestStreamOfAnUnknownSessionIs404(t *testing.T) {
	s := startStack(t)
	resp, err := http.Get(s.base + "/api/v1/sessions/tsess_00000000000000000000000000/stream")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 before any upgrade", resp.StatusCode)
	}
}

func TestStreamWantsAResizeFirst(t *testing.T) {
	s := startStack(t)
	w := connectWorker(t, s, ids.New(ids.Worker))
	sessionID := w.announce()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, s.url("/api/v1/sessions/"+sessionID+"/stream"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	_ = conn.Write(ctx, websocket.MessageBinary, []byte{0x01, 'x'})
	_, _, err = conn.Read(ctx)
	if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("read err = %v, want a policy-violation close", err)
	}
}

// A tab opened while the worker is away is told so and kept. When the worker
// connects and announces, the tab is attached with its size.
func TestTabOpenedWhileWorkerIsOfflineIsAttachedWhenItReturns(t *testing.T) {
	s := startStack(t)
	workerID := ids.New(ids.Worker)
	first := connectWorker(t, s, workerID)
	sessionID := first.announce()
	_ = first.conn.Close(websocket.StatusNormalClosure, "")
	eventually(t, "the worker to go", func() bool { return isOffline(s, workerID) })

	tab := openTab(t, s, sessionID, 90, 25, nil)
	if got := tab.next(); !bytes.Equal(got, terminals.EncodeOffline()) {
		t.Fatalf("tab got %v, want the offline frame", got)
	}

	// Typing meanwhile is dropped, and the tab is told again.
	tab.send([]byte{0x01, 'x'})
	if got := tab.next(); !bytes.Equal(got, terminals.EncodeOffline()) {
		t.Fatalf("tab got %v after typing offline, want the offline frame", got)
	}

	back := connectWorker(t, s, workerID)
	if again := back.announce(); again != sessionID {
		t.Fatalf("session changed across the reconnect: %s then %s", sessionID, again)
	}
	attach := back.next().GetSessionAttach()
	if attach.GetSessionId() != sessionID || attach.GetCols() != 90 || attach.GetRows() != 25 {
		t.Fatalf("attach = %v, want the waiting tab at 90x25", attach)
	}
	back.snapshot(attach.GetViewerId(), "redrawn")
	if got := tab.next(); !bytes.Equal(got, terminals.EncodeSnapshot([]byte("redrawn"), true)) {
		t.Fatalf("tab got %q, want the snapshot", got)
	}
}

// The worker dropping tells open tabs and keeps them; the reconnect
// re-attaches them at their latest size.
func TestWorkerDropAndReturnReattachesOpenTabs(t *testing.T) {
	s := startStack(t)
	workerID := ids.New(ids.Worker)
	w := connectWorker(t, s, workerID)
	sessionID := w.announce()
	tab := openTab(t, s, sessionID, 80, 24, nil)
	viewerID := w.next().GetSessionAttach().GetViewerId()
	tab.send(resizeFrame(120, 40))
	w.next() // the resize

	w.conn.CloseNow()
	if got := tab.next(); !bytes.Equal(got, terminals.EncodeOffline()) {
		t.Fatalf("tab got %v, want the offline frame", got)
	}

	back := connectWorker(t, s, workerID)
	back.announce()
	attach := back.next().GetSessionAttach()
	if attach.GetViewerId() != viewerID || attach.GetCols() != 120 || attach.GetRows() != 40 {
		t.Fatalf("attach = %v, want viewer %s at its latest size 120x40", attach, viewerID)
	}
}

func TestLargePasteIsSplitIntoFrameSizedInputs(t *testing.T) {
	s := startStack(t)
	w := connectWorker(t, s, ids.New(ids.Worker))
	sessionID := w.announce()
	tab := openTab(t, s, sessionID, 80, 24, nil)
	w.next() // attach

	paste := bytes.Repeat([]byte("p"), 100<<10)
	tab.send(append([]byte{0x01}, paste...))
	var got []byte
	for len(got) < len(paste) {
		in := w.next().GetSessionInput()
		if len(in.GetData()) > 32<<10 {
			t.Fatalf("input chunk of %d bytes, want at most 32 KiB", len(in.GetData()))
		}
		got = append(got, in.GetData()...)
	}
	if !bytes.Equal(got, paste) {
		t.Fatal("the paste arrived changed")
	}
}

func TestExitedSessionStreamReportsStopped(t *testing.T) {
	ctx := context.Background()
	s := startStack(t)
	w := connectWorker(t, s, ids.New(ids.Worker))
	sessionID := w.announce()
	if err := s.svc.RecordExit(ctx, sessionID); err != nil {
		t.Fatal(err)
	}
	tab := openTab(t, s, sessionID, 80, 24, nil)
	f := tab.next()
	if f[0] != 0x04 || !strings.Contains(string(f[1:]), `"state":"STATE_EXITED"`) {
		t.Fatalf("tab got %q, want an exited status", f)
	}
}

// Roadmap risk R1: the dashboard's origin differs from the host the control
// plane sees, so the WebSocket origin check refuses it unless RO_WEB_ORIGINS
// allows it. Any other origin is still refused.
func TestStreamOriginCheck(t *testing.T) {
	dial := func(s *stack, sessionID, origin string) (int, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		h := http.Header{}
		h.Set("Origin", origin)
		conn, resp, err := websocket.Dial(ctx, s.url("/api/v1/sessions/"+sessionID+"/stream"), &websocket.DialOptions{HTTPHeader: h})
		if conn != nil {
			conn.CloseNow()
		}
		if resp == nil {
			return 0, err
		}
		return resp.StatusCode, err
	}

	t.Run("refused by default", func(t *testing.T) {
		s := startStack(t)
		sessionID := connectWorker(t, s, ids.New(ids.Worker)).announce()
		if code, err := dial(s, sessionID, "http://100.64.0.1:3000"); err == nil || code != http.StatusForbidden {
			t.Fatalf("status = %d, err = %v; want 403", code, err)
		}
	})
	t.Run("allowed by pattern", func(t *testing.T) {
		s := startStack(t, "100.64.0.1:3000", "localhost:3000")
		sessionID := connectWorker(t, s, ids.New(ids.Worker)).announce()
		if code, err := dial(s, sessionID, "http://100.64.0.1:3000"); err != nil {
			t.Fatalf("status = %d, err = %v; want the upgrade", code, err)
		}
		if code, err := dial(s, sessionID, "http://evil.example:3000"); err == nil || code != http.StatusForbidden {
			t.Fatalf("other origin: status = %d, err = %v; want 403", code, err)
		}
	})
}

// isOffline reports whether the worker's connection has fully ended. The
// gateway records the end of the worker session after WorkerGone has told
// the viewers, so once it is recorded the bridge has seen the worker go.
func isOffline(s *stack, workerID string) bool {
	v, err := s.ws.Get(context.Background(), workerID, owner)
	return err == nil && v.Session != nil && v.Session.EndedAt != nil
}
