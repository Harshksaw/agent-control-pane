package terminals_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store/memory"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/terminals"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// fixture is one worker with an assigned session, a registry whose worker
// has a test outbound queue, and a hub served over real WebSockets.
type fixture struct {
	st        store.Store
	svc       *terminals.Service
	reg       *gateway.Registry
	toWorker  <-chan *workerv1.ControlPlaneMessage
	hub       *terminals.Hub
	hubSrv    *hubServer
	bridge    *terminals.Bridge
	workerID  string
	sessionID string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	f := &fixture{st: memory.New(), reg: gateway.NewRegistry(), hub: terminals.NewHub(), workerID: "worker_x"}
	seedWorker(t, f.st, f.workerID)
	f.svc = newService(f.st)
	var out *gateway.Outbound
	out, f.toWorker = gateway.NewTestOutbound(64)
	f.reg.Register(f.workerID, out)
	f.hubSrv = startHub(t, f.hub)
	f.bridge = terminals.NewBridge(f.svc, f.hub, f.reg, quiet)

	reply := f.bridge.Announce(ctx, f.workerID, &workerv1.SessionAnnounce{
		TmuxName: "ro-main", AgentType: "claude-code", WorkspaceDir: "/srv/project",
	})
	if reply.GetSessionId() == "" {
		t.Fatalf("announce refused: %v", reply)
	}
	f.sessionID = reply.GetSessionId()
	f.bridge.Assigned(ctx, f.workerID, f.sessionID)
	return f
}

// nextToWorker returns the next message queued for the worker.
func (f *fixture) nextToWorker(t *testing.T) *workerv1.ControlPlaneMessage {
	t.Helper()
	select {
	case m := <-f.toWorker:
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("nothing was queued for the worker")
		return nil
	}
}

func (f *fixture) noMoreToWorker(t *testing.T) {
	t.Helper()
	select {
	case m := <-f.toWorker:
		t.Fatalf("unexpected message for the worker: %v", m)
	default:
	}
}

// expectOnly asserts that tb's next frame is a fresh marker sent to it alone,
// which proves nothing else was queued for it before the marker.
func expectOnly(t *testing.T, hub *terminals.Hub, tb *tab) {
	t.Helper()
	marker := terminals.EncodeSnapshot([]byte("marker"), false)
	hub.SendTo(tb.id, marker)
	if got := tb.read(); string(got) != string(marker) {
		t.Fatalf("viewer %s got %q, want nothing before the marker", tb.id, got)
	}
}

func output(sessionID string, seq uint64, data string) *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionOutput{
		SessionOutput: &workerv1.SessionOutput{SessionId: sessionID, Seq: seq, Data: []byte(data)},
	}}
}

func TestOutputIsBroadcastAndSnapshotGoesToOneViewer(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	a := f.hubSrv.open(t, f.sessionID, 80, 24)
	b := f.hubSrv.open(t, f.sessionID, 80, 24)

	f.bridge.FromWorker(ctx, f.workerID, output(f.sessionID, 7, "hello"))
	want := terminals.EncodeOutput(7, []byte("hello"))
	for _, tb := range []*tab{a, b} {
		if got := tb.read(); string(got) != string(want) {
			t.Fatalf("viewer %s got %q, want the output", tb.id, got)
		}
	}

	f.bridge.FromWorker(ctx, f.workerID, &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionSnapshot{
		SessionSnapshot: &workerv1.SessionSnapshot{SessionId: f.sessionID, ViewerId: a.id, Data: []byte("scrollback"), Final: true},
	}})
	if got := a.read(); string(got) != string(terminals.EncodeSnapshot([]byte("scrollback"), true)) {
		t.Fatalf("viewer A got %q, want its snapshot", got)
	}
	expectOnly(t, f.hub, b)
}

func TestExitedStatusEndsTheSession(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	v := f.hubSrv.open(t, f.sessionID, 80, 24)

	f.bridge.FromWorker(ctx, f.workerID, &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionStatus{
		SessionStatus: &workerv1.SessionStatus{SessionId: f.sessionID, State: workerv1.SessionStatus_STATE_EXITED, LastOutputUnixMs: 1234},
	}})

	frame := v.read()
	if frame[0] != 0x04 {
		t.Fatalf("tag = %#x, want the status frame", frame[0])
	}
	var status struct {
		State            string `json:"state"`
		LastOutputUnixMs int64  `json:"lastOutputUnixMs"`
	}
	if err := json.Unmarshal(frame[1:], &status); err != nil {
		t.Fatalf("status JSON %q: %v", frame[1:], err)
	}
	if status.State != "STATE_EXITED" || status.LastOutputUnixMs != 1234 {
		t.Fatalf("status = %+v, want STATE_EXITED at 1234", status)
	}

	rec, err := f.st.GetTerminalSession(ctx, f.sessionID)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if rec.Live() {
		t.Fatal("the session is still live after STATE_EXITED")
	}
	evts, err := f.st.ListEventsUnscoped(ctx, events.SubjectTerminalSession, f.sessionID)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	if last := evts[len(evts)-1]; last.Type != events.TerminalSessionExited {
		t.Fatalf("last event = %s, want %s", last.Type, events.TerminalSessionExited)
	}
}

func TestRunningStatusIsBroadcastAndRecordsNothing(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	v := f.hubSrv.open(t, f.sessionID, 80, 24)

	f.bridge.FromWorker(ctx, f.workerID, &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionStatus{
		SessionStatus: &workerv1.SessionStatus{SessionId: f.sessionID, State: workerv1.SessionStatus_STATE_RUNNING, LastOutputUnixMs: 99},
	}})
	if got, want := string(v.read()), `{"state":"STATE_RUNNING","lastOutputUnixMs":99}`; got[1:] != want {
		t.Fatalf("status payload = %s, want %s", got[1:], want)
	}
	rec, err := f.st.GetTerminalSession(ctx, f.sessionID)
	if err != nil || !rec.Live() {
		t.Fatalf("session = %+v, %v; want it still live", rec, err)
	}
}

func TestWorkerGoneTellsViewersAndKeepsThem(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	a := f.hubSrv.open(t, f.sessionID, 80, 24)
	b := f.hubSrv.open(t, f.sessionID, 80, 24)

	f.bridge.WorkerGone(ctx, f.workerID)
	for _, tb := range []*tab{a, b} {
		if got := tb.read(); len(got) != 1 || got[0] != 0x05 {
			t.Fatalf("viewer %s got %v, want the worker-offline frame", tb.id, got)
		}
	}
	if n := len(f.hub.Viewers(f.sessionID)); n != 2 {
		t.Fatalf("hub has %d viewers after the worker went, want both kept", n)
	}
}

func TestAssignedReattachesWaitingViewers(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	v := f.hubSrv.open(t, f.sessionID, 100, 30)
	f.hubSrv.open(t, "tsess_other", 80, 24) // a viewer of some other session

	f.bridge.Assigned(ctx, f.workerID, f.sessionID)
	attach := f.nextToWorker(t).GetSessionAttach()
	if attach == nil {
		t.Fatal("want a SessionAttach")
	}
	if attach.GetSessionId() != f.sessionID || attach.GetViewerId() != v.id || attach.GetCols() != 100 || attach.GetRows() != 30 {
		t.Fatalf("attach = %v, want session %s viewer %s at 100x30", attach, f.sessionID, v.id)
	}
	f.noMoreToWorker(t)
}

// Only the worker the control plane assigned a session to may speak for it:
// another worker's output never reaches its viewers, and another worker's
// exit never ends it.
func TestMessagesFromAnotherWorkerAreDropped(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	v := f.hubSrv.open(t, f.sessionID, 80, 24)

	f.bridge.FromWorker(ctx, "worker_y", output(f.sessionID, 1, "injected"))
	f.bridge.FromWorker(ctx, "worker_y", &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionStatus{
		SessionStatus: &workerv1.SessionStatus{SessionId: f.sessionID, State: workerv1.SessionStatus_STATE_EXITED},
	}})
	expectOnly(t, f.hub, v)
	if rec, err := f.st.GetTerminalSession(ctx, f.sessionID); err != nil || !rec.Live() {
		t.Fatalf("session = %+v, %v; want it still live", rec, err)
	}
}

// A snapshot names its viewer. One addressed to a viewer of a different
// session must not be injected into that viewer's terminal.
func TestSnapshotForAViewerOfAnotherSessionIsDropped(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	other := f.hubSrv.open(t, "tsess_other", 80, 24)

	f.bridge.FromWorker(ctx, f.workerID, &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionSnapshot{
		SessionSnapshot: &workerv1.SessionSnapshot{SessionId: f.sessionID, ViewerId: other.id, Data: []byte("x"), Final: true},
	}})
	expectOnly(t, f.hub, other)
}

// A tab can open between the worker's announce and Assigned: discovery lists
// the session as soon as its row exists. That tab is not told the worker is
// offline (it is not); Assigned attaches it moments later.
func TestTabOpenedBetweenAnnounceAndAssignedIsAttachedWithoutAnOfflineNotice(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	seedWorker(t, st, "worker_x")
	svc := newService(st)
	reg, hub := gateway.NewRegistry(), terminals.NewHub()
	out, toWorker := gateway.NewTestOutbound(8)
	reg.Register("worker_x", out)
	hs := startHub(t, hub)
	bridge := terminals.NewBridge(svc, hub, reg, quiet)

	sessionID := bridge.Announce(ctx, "worker_x", &workerv1.SessionAnnounce{TmuxName: "ro-main", AgentType: "claude-code"}).GetSessionId()

	// The stream's join, with the hub server standing in for the stream: the
	// tab is added through Join rather than the hub.
	joined := make(chan error, 1)
	var viewerID string
	conn := hs.rawConn(t, func(c *websocket.Conn) {
		var err error
		viewerID, _, err = bridge.Join("worker_x", sessionID, c, 80, 24)
		joined <- err
	})
	if err := <-joined; err != nil {
		t.Fatalf("join while the announce is pending = %v, want nil", err)
	}
	select {
	case m := <-toWorker:
		t.Fatalf("attach sent before Assigned: %v", m)
	default:
	}

	bridge.Assigned(ctx, "worker_x", sessionID)
	select {
	case m := <-toWorker:
		if a := m.GetSessionAttach(); a.GetViewerId() != viewerID {
			t.Fatalf("queued %v, want the attach for %s", m, viewerID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Assigned did not attach the waiting tab")
	}
	expectOnly(t, hub, &tab{t: t, conn: conn, id: viewerID})
}

// gatedStore holds the next transaction open after its writes, once armed,
// as a slow store would: the rows are visible while the call still runs.
type gatedStore struct {
	store.Store
	mu      sync.Mutex
	armed   bool
	written chan struct{}
	release chan struct{}
}

func newGatedStore() *gatedStore {
	return &gatedStore{Store: memory.New(), written: make(chan struct{}), release: make(chan struct{})}
}

func (g *gatedStore) InTx(ctx context.Context, fn func(store.Tx) error) error {
	err := g.Store.InTx(ctx, fn)
	g.mu.Lock()
	armed := g.armed
	g.armed = false
	g.mu.Unlock()
	if armed {
		g.written <- struct{}{}
		<-g.release
	}
	return err
}

func (g *gatedStore) arm() { g.mu.Lock(); g.armed = true; g.mu.Unlock() }

// reannounceInGap sets up a worker that held a session, went, and is now
// announcing again with agentType; the announce is stopped after its store
// write. It returns the bridge, the session id, and a function that lets
// the announce finish and returns its reply.
func reannounceInGap(t *testing.T, agentType string) (*fixture, func() *workerv1.SessionAssigned) {
	t.Helper()
	ctx := context.Background()
	g := newGatedStore()
	f := &fixture{st: g, reg: gateway.NewRegistry(), hub: terminals.NewHub(), workerID: "worker_x"}
	seedWorker(t, g, f.workerID)
	f.svc = newService(g)
	var out *gateway.Outbound
	out, f.toWorker = gateway.NewTestOutbound(8)
	f.reg.Register(f.workerID, out)
	f.hubSrv = startHub(t, f.hub)
	f.bridge = terminals.NewBridge(f.svc, f.hub, f.reg, quiet)

	f.sessionID = f.bridge.Announce(ctx, f.workerID, &workerv1.SessionAnnounce{TmuxName: "ro-main", AgentType: "claude-code"}).GetSessionId()
	f.bridge.Assigned(ctx, f.workerID, f.sessionID)
	f.bridge.WorkerGone(ctx, f.workerID)

	g.arm()
	replies := make(chan *workerv1.SessionAssigned, 1)
	go func() {
		replies <- f.bridge.Announce(ctx, f.workerID, &workerv1.SessionAnnounce{TmuxName: "ro-main", AgentType: agentType})
	}()
	<-g.written
	return f, func() *workerv1.SessionAssigned { close(g.release); return <-replies }
}

// joinInGap opens a tab through Join, as the stream does.
func (f *fixture) joinInGap(t *testing.T) (*tab, error) {
	t.Helper()
	joined := make(chan error, 1)
	var viewerID string
	conn := f.hubSrv.rawConn(t, func(c *websocket.Conn) {
		var err error
		viewerID, _, err = f.bridge.Join(f.workerID, f.sessionID, c, 80, 24)
		joined <- err
	})
	err := <-joined
	return &tab{t: t, conn: conn, id: viewerID}, err
}

// A tab can open while its worker's announce is still in the store call:
// the session is listed, but not yet pending. It waits, as in the gap after
// Announce, and is attached without an offline notice.
func TestTabOpenedWhileTheWorkerAnnouncesIsNotToldItIsOffline(t *testing.T) {
	f, finish := reannounceInGap(t, "claude-code")
	tb, err := f.joinInGap(t)
	if err != nil {
		t.Fatalf("join while the worker announces = %v, want nil", err)
	}
	if err := f.bridge.Input(context.Background(), f.workerID, f.sessionID, []byte("x")); errors.Is(err, gateway.ErrWorkerOffline) {
		t.Fatalf("input while the worker announces = %v, want it dropped quietly", err)
	}

	if reply := finish(); reply.GetSessionId() != f.sessionID {
		t.Fatalf("re-announce = %v, want session %s", reply, f.sessionID)
	}
	f.noMoreToWorker(t)
	f.bridge.Assigned(context.Background(), f.workerID, f.sessionID)
	if a := f.nextToWorker(t).GetSessionAttach(); a.GetViewerId() != tb.id {
		t.Fatalf("want the attach for %s, got %v", tb.id, a)
	}
	expectOnly(t, f.hub, tb)
}

// If that announce is refused, the waiting tab is told the worker is
// offline, as it would have been had it opened a moment later.
func TestTabOpenedWhileARefusedAnnounceRunsIsToldItIsOffline(t *testing.T) {
	f, finish := reannounceInGap(t, "codex") // the session runs claude-code
	tb, err := f.joinInGap(t)
	if err != nil {
		t.Fatalf("join while the worker announces = %v, want nil", err)
	}
	if reply := finish(); reply.GetRefusal() != workerv1.SessionAssigned_REFUSAL_AGENT_MISMATCH {
		t.Fatalf("re-announce = %v, want an agent mismatch", reply)
	}
	if got := tb.read(); len(got) != 1 || got[0] != 0x05 {
		t.Fatalf("tab got %v, want the worker-offline frame", got)
	}
	f.noMoreToWorker(t)
}

// Input from a viewer whose request has ended (signed out, shutting down)
// is not sent; input sent on a live request is counted even if the request
// ends straight after.
func TestInputAfterTheRequestEndsIsNotSent(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := f.bridge.Input(ctx, f.workerID, f.sessionID, []byte("ls\r")); !errors.Is(err, context.Canceled) {
		t.Fatalf("input on an ended request: err = %v, want context.Canceled", err)
	}
	f.noMoreToWorker(t)

	if err := f.bridge.Input(context.Background(), f.workerID, f.sessionID, []byte("pwd\r")); err != nil {
		t.Fatal(err)
	}
	if in := f.nextToWorker(t).GetSessionInput(); string(in.GetData()) != "pwd\r" {
		t.Fatalf("worker got %v, want the live input", in)
	}
}
