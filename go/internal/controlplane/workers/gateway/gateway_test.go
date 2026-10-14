package gateway_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store/memory"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/clock"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

const testSessionID = "tsess_00000000000000000000000000"

// fakeSessions records every SessionHandler call.
type fakeSessions struct {
	reply *workerv1.SessionAssigned

	mu    sync.Mutex
	calls []string

	fromWorker chan *workerv1.WorkerMessage
	gone       chan string
	// goneGate, if set, holds WorkerGone until it is closed.
	goneGate chan struct{}
}

func newFakeSessions(reply *workerv1.SessionAssigned) *fakeSessions {
	return &fakeSessions{
		reply:      reply,
		fromWorker: make(chan *workerv1.WorkerMessage, 64),
		gone:       make(chan string, 8),
	}
}

func (f *fakeSessions) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *fakeSessions) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeSessions) Announce(_ context.Context, workerID string, a *workerv1.SessionAnnounce) *workerv1.SessionAssigned {
	f.record("announce:" + workerID + ":" + a.GetTmuxName())
	return f.reply
}

func (f *fakeSessions) Assigned(_ context.Context, workerID, sessionID string) {
	f.record("assigned:" + workerID + ":" + sessionID)
}

func (f *fakeSessions) FromWorker(_ context.Context, workerID string, msg *workerv1.WorkerMessage) {
	f.record("from:" + workerID)
	f.fromWorker <- msg
}

func (f *fakeSessions) WorkerGone(_ context.Context, workerID string) {
	f.gone <- workerID
	if f.goneGate != nil {
		<-f.goneGate
	}
	// Recorded when the call finishes, which is when viewers have been told.
	f.record("gone:" + workerID)
}

// startGateway serves the real handler over the memory store. sessions may
// be nil, which means no terminal support.
func startGateway(t *testing.T, sessions gateway.SessionHandler) (string, *gateway.Registry) {
	t.Helper()
	svc, err := workers.NewService(memory.New(), clock.Real{},
		workers.Config{HeartbeatInterval: time.Second, SessionTimeout: 3 * time.Second}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	reg := gateway.NewRegistry()
	gw := gateway.New(svc, reg, sessions, 3*time.Second, quiet)
	mux := http.NewServeMux()
	mux.Handle("GET "+gateway.Path, gw)
	srv := httptest.NewServer(mux)
	t.Cleanup(func() {
		srv.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = gw.Drain(ctx)
	})
	return "ws" + strings.TrimPrefix(srv.URL, "http") + gateway.Path, reg
}

// testWorker is one connection speaking the real protocol binding.
type testWorker struct {
	t         *testing.T
	conn      *websocket.Conn
	id        string
	sessionID string
	welcome   *workerv1.WorkerWelcome
}

func dialWorker(t *testing.T, url, workerID string) *testWorker {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.CloseNow() })
	conn.SetReadLimit(workerws.MaxFrameBytes)
	w := &testWorker{t: t, conn: conn, id: workerID}
	w.write(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_Hello{Hello: &workerv1.WorkerHello{
		WorkerId: workerID, WorkerVersion: "0.0.0-test", SupportedProtocolVersions: []string{worker.ProtocolV1},
		Os: runtime.GOOS, Architecture: runtime.GOARCH,
	}}})
	reply := w.read()
	w.welcome = reply.GetWelcome()
	if w.welcome == nil {
		t.Fatalf("handshake reply = %v, want a welcome", reply)
	}
	w.sessionID = w.welcome.GetWorkerSessionId()
	return w
}

func (w *testWorker) write(msg *workerv1.WorkerMessage) {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := workerws.Write(ctx, w.conn, msg); err != nil {
		w.t.Fatalf("write: %v", err)
	}
}

func (w *testWorker) read() *workerv1.ControlPlaneMessage {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var msg workerv1.ControlPlaneMessage
	if err := workerws.Read(ctx, w.conn, &msg); err != nil {
		w.t.Fatalf("read: %v", err)
	}
	return &msg
}

func (w *testWorker) heartbeat(seq uint64) *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_Heartbeat{
		Heartbeat: &workerv1.WorkerHeartbeat{WorkerSessionId: w.sessionID, Sequence: seq},
	}}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestWelcomeListsTerminalSessionsOnlyWithAHandler(t *testing.T) {
	t.Run("no handler", func(t *testing.T) {
		url, _ := startGateway(t, nil)
		w := dialWorker(t, url, ids.New(ids.Worker))
		if f := w.welcome.GetFeatures(); len(f) != 0 {
			t.Fatalf("features = %v, want none", f)
		}
	})
	t.Run("with handler", func(t *testing.T) {
		url, _ := startGateway(t, newFakeSessions(nil))
		w := dialWorker(t, url, ids.New(ids.Worker))
		if f := w.welcome.GetFeatures(); !slices.Contains(f, workerws.FeatureTerminalSessions) {
			t.Fatalf("features = %v, want %q", f, workerws.FeatureTerminalSessions)
		}
	})
}

func TestAnnounceGetsTheHandlersReply(t *testing.T) {
	fake := newFakeSessions(&workerv1.SessionAssigned{SessionId: testSessionID})
	url, _ := startGateway(t, fake)
	w := dialWorker(t, url, ids.New(ids.Worker))

	w.write(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionAnnounce{
		SessionAnnounce: &workerv1.SessionAnnounce{TmuxName: "ro-main", AgentType: "claude-code"},
	}})
	if got := w.read().GetSessionAssigned(); got.GetSessionId() != testSessionID {
		t.Fatalf("assigned = %v, want session %s", got, testSessionID)
	}
	want := []string{"announce:" + w.id + ":ro-main", "assigned:" + w.id + ":" + testSessionID}
	eventually(t, "Assigned to run after Announce", func() bool { return slices.Equal(fake.Calls(), want) })
}

func TestRefusedAnnounceDoesNotRunAssigned(t *testing.T) {
	fake := newFakeSessions(&workerv1.SessionAssigned{Refusal: workerv1.SessionAssigned_REFUSAL_AGENT_MISMATCH})
	url, _ := startGateway(t, fake)
	w := dialWorker(t, url, ids.New(ids.Worker))

	w.write(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionAnnounce{
		SessionAnnounce: &workerv1.SessionAnnounce{TmuxName: "ro-main", AgentType: "codex"},
	}})
	if got := w.read().GetSessionAssigned(); got.GetRefusal() != workerv1.SessionAssigned_REFUSAL_AGENT_MISMATCH {
		t.Fatalf("assigned = %v, want the refusal", got)
	}
	// A heartbeat round trip orders this check after the announce was handled.
	w.write(w.heartbeat(1))
	if w.read().GetHeartbeatAck() == nil {
		t.Fatal("want a heartbeat ack")
	}
	if calls := fake.Calls(); !slices.Equal(calls, []string{"announce:" + w.id + ":ro-main"}) {
		t.Fatalf("calls = %v, want only the announce", calls)
	}
}

func TestSessionMessagesReachTheHandler(t *testing.T) {
	fake := newFakeSessions(nil)
	url, _ := startGateway(t, fake)
	w := dialWorker(t, url, ids.New(ids.Worker))

	w.write(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionOutput{
		SessionOutput: &workerv1.SessionOutput{SessionId: testSessionID, Seq: 7, Data: []byte("hi")},
	}})
	select {
	case m := <-fake.fromWorker:
		if m.GetSessionOutput().GetSeq() != 7 {
			t.Fatalf("FromWorker got %v, want the output", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("output never reached FromWorker")
	}
	if !slices.Contains(fake.Calls(), "from:"+w.id) {
		t.Fatalf("calls = %v, want FromWorker with worker id %s", fake.Calls(), w.id)
	}
}

func TestUnknownBodyIsIgnored(t *testing.T) {
	url, _ := startGateway(t, newFakeSessions(nil))
	w := dialWorker(t, url, ids.New(ids.Worker))

	// An empty body is how a oneof field from a newer worker decodes.
	w.write(&workerv1.WorkerMessage{})
	w.write(w.heartbeat(1))
	if ack := w.read().GetHeartbeatAck(); ack.GetSequence() != 1 {
		t.Fatalf("got %v, want the heartbeat acked", ack)
	}
}

func TestSecondHelloIsAProtocolViolation(t *testing.T) {
	url, _ := startGateway(t, newFakeSessions(nil))
	w := dialWorker(t, url, ids.New(ids.Worker))

	w.write(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_Hello{Hello: &workerv1.WorkerHello{WorkerId: w.id}}})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var msg workerv1.ControlPlaneMessage
	err := workerws.Read(ctx, w.conn, &msg)
	if websocket.CloseStatus(err) != workerws.CloseProtocolViolation {
		t.Fatalf("read err = %v, want close %d", err, workerws.CloseProtocolViolation)
	}
}

func TestRegistrySendsReachTheWorker(t *testing.T) {
	url, reg := startGateway(t, newFakeSessions(nil))
	w := dialWorker(t, url, ids.New(ids.Worker))

	// Heartbeats keep the gateway writing acks while the registry sends.
	stop := make(chan struct{})
	beats := make(chan struct{})
	go func() {
		defer close(beats)
		for seq := uint64(1); ; seq++ {
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			err := workerws.Write(ctx, w.conn, w.heartbeat(seq))
			cancel()
			if err != nil {
				return
			}
		}
	}()

	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 10 {
				// Spread the sends out so heartbeat acks land between them.
				time.Sleep(2 * time.Millisecond)
				msg := &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionInput{
					SessionInput: &workerv1.SessionInput{SessionId: testSessionID, Data: []byte{byte(i), byte(j)}},
				}}
				for {
					err := reg.Send(w.id, msg)
					if err == nil {
						break
					}
					if !errors.Is(err, gateway.ErrQueueFull) {
						t.Errorf("send: %v", err)
						return
					}
					time.Sleep(time.Millisecond)
				}
			}
		}()
	}
	// Read while the senders run, so the queue never fills.
	seen := map[[2]byte]bool{}
	acks := 0
	for len(seen) < 200 {
		m := w.read()
		switch {
		case m.GetSessionInput() != nil:
			d := m.GetSessionInput().GetData()
			seen[[2]byte{d[0], d[1]}] = true
		case m.GetHeartbeatAck() != nil:
			acks++
		default:
			t.Fatalf("unexpected frame %v", m)
		}
	}
	wg.Wait()
	close(stop)
	<-beats
	if acks == 0 {
		t.Fatal("no heartbeat acks were interleaved; the test did not exercise concurrent writers")
	}
}

func TestWorkerGoneRunsOnDisconnect(t *testing.T) {
	fake := newFakeSessions(nil)
	url, reg := startGateway(t, fake)
	w := dialWorker(t, url, ids.New(ids.Worker))
	eventually(t, "the worker to register", func() bool {
		return reg.Send(w.id, &workerv1.ControlPlaneMessage{}) == nil
	})

	_ = w.conn.Close(websocket.StatusNormalClosure, "bye")
	select {
	case got := <-fake.gone:
		if got != w.id {
			t.Fatalf("WorkerGone(%q), want %q", got, w.id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("WorkerGone never ran")
	}
	if err := reg.Send(w.id, &workerv1.ControlPlaneMessage{}); !errors.Is(err, gateway.ErrWorkerOffline) {
		t.Fatalf("send after disconnect: err = %v, want ErrWorkerOffline", err)
	}
	select {
	case <-fake.gone:
		t.Fatal("WorkerGone ran twice")
	case <-time.After(100 * time.Millisecond):
	}
}

// A reconnect supersedes the old connection. The old one ending must not
// tell viewers the worker is gone, because it is not.
func TestSupersededConnectionDoesNotReportWorkerGone(t *testing.T) {
	fake := newFakeSessions(nil)
	url, reg := startGateway(t, fake)
	workerID := ids.New(ids.Worker)
	old := dialWorker(t, url, workerID)
	fresh := dialWorker(t, url, workerID)

	_ = old.conn.Close(websocket.StatusNormalClosure, "superseded")
	select {
	case <-fake.gone:
		t.Fatal("WorkerGone ran for a superseded connection")
	case <-time.After(300 * time.Millisecond):
	}

	if err := reg.Send(workerID, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionInput{
		SessionInput: &workerv1.SessionInput{SessionId: testSessionID, Data: []byte("x")},
	}}); err != nil {
		t.Fatalf("send: %v", err)
	}
	if fresh.read().GetSessionInput() == nil {
		t.Fatal("the registry did not reach the newer connection")
	}
}

// Only the worker's current connection speaks for it. A replaced connection
// cannot forward an exit (which would end a live session) or receive input.
func TestReplacedConnectionCannotForwardOrReceive(t *testing.T) {
	fake := newFakeSessions(nil)
	url, reg := startGateway(t, fake)
	workerID := ids.New(ids.Worker)
	old := dialWorker(t, url, workerID)
	fresh := dialWorker(t, url, workerID)

	// The gateway closes the replaced connection.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var msg workerv1.ControlPlaneMessage
	if err := workerws.Read(ctx, old.conn, &msg); websocket.CloseStatus(err) != workerws.CloseSessionEnded {
		t.Fatalf("old connection read: %v, want close %d", err, workerws.CloseSessionEnded)
	}

	// Even if the old connection gets a frame out first, it must not route.
	_ = workerws.Write(ctx, old.conn, &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionStatus{
		SessionStatus: &workerv1.SessionStatus{SessionId: testSessionID, State: workerv1.SessionStatus_STATE_EXITED},
	}})
	fresh.write(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionOutput{
		SessionOutput: &workerv1.SessionOutput{SessionId: testSessionID, Seq: 1, Data: []byte("still here")},
	}})
	select {
	case m := <-fake.fromWorker:
		if m.GetSessionOutput() == nil {
			t.Fatalf("FromWorker got %v from the replaced connection, want only the new connection's output", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the new connection's output never reached FromWorker")
	}

	if err := reg.Send(workerID, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionInput{
		SessionInput: &workerv1.SessionInput{SessionId: testSessionID, Data: []byte("ls\r")},
	}}); err != nil {
		t.Fatalf("send: %v", err)
	}
	if got := fresh.read().GetSessionInput(); string(got.GetData()) != "ls\r" {
		t.Fatalf("new connection got %v, want the input", got)
	}
}

// When the old connection's "worker gone" is slow, the replacement waits for
// it, so viewers are told the worker is offline before the new connection's
// assignment re-attaches them, never after.
func TestOfflineNoticePrecedesTheReplacementsAssignment(t *testing.T) {
	fake := newFakeSessions(&workerv1.SessionAssigned{SessionId: testSessionID})
	fake.goneGate = make(chan struct{})
	url, _ := startGateway(t, fake)
	workerID := ids.New(ids.Worker)

	old := dialWorker(t, url, workerID)
	_ = old.conn.Close(websocket.StatusNormalClosure, "network blip")
	select {
	case <-fake.gone:
	case <-time.After(5 * time.Second):
		t.Fatal("WorkerGone never ran for the old connection")
	}

	// WorkerGone is still running. The replacement connects and announces.
	fresh := dialWorker(t, url, workerID)
	fresh.write(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionAnnounce{
		SessionAnnounce: &workerv1.SessionAnnounce{TmuxName: "ro-main", AgentType: "claude-code"},
	}})
	time.Sleep(100 * time.Millisecond)
	close(fake.goneGate)

	if got := fresh.read().GetSessionAssigned(); got.GetSessionId() != testSessionID {
		t.Fatalf("assigned = %v, want %s", got, testSessionID)
	}
	want := []string{
		"gone:" + workerID,
		"announce:" + workerID + ":ro-main",
		"assigned:" + workerID + ":" + testSessionID,
	}
	eventually(t, "gone, then announce, then assigned", func() bool { return slices.Equal(fake.Calls(), want) })
}

// Revoking a worker's credential disconnects its live connection; a worker
// that is not connected, or a second call, is a no-op.
func TestDisconnectClosesTheLiveConnection(t *testing.T) {
	url, reg := startGateway(t, nil)
	w := dialWorker(t, url, ids.New(ids.Worker))
	eventually(t, "the worker to register", func() bool {
		return reg.Send(w.id, &workerv1.ControlPlaneMessage{}) == nil
	})
	reg.Disconnect(ids.New(ids.Worker))

	reg.Disconnect(w.id)
	reg.Disconnect(w.id)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		var msg workerv1.ControlPlaneMessage
		err := workerws.Read(ctx, w.conn, &msg)
		if err == nil {
			continue // the probe sent above
		}
		if got := websocket.CloseStatus(err); got != workerws.CloseSessionEnded {
			t.Fatalf("closed with %v (%v), want %d", got, err, workerws.CloseSessionEnded)
		}
		break
	}
	eventually(t, "the worker to be offline", func() bool {
		return errors.Is(reg.Send(w.id, &workerv1.ControlPlaneMessage{}), gateway.ErrWorkerOffline)
	})
}
