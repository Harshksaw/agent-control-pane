package connection_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/connection"
)

var testFeatures = []string{workerws.FeatureTerminalSessions}

// testControlPlane completes the real handshake on every connection, then
// hands the connection to after. n is the 1-based connection count. Every
// frame the worker sends after the hello is recorded in got.
type testControlPlane struct {
	*httptest.Server
	got   chan *workerv1.WorkerMessage
	conns atomic.Int32
}

func newTestControlPlane(t *testing.T, after func(ctx context.Context, conn *websocket.Conn, n int)) *testControlPlane {
	t.Helper()
	cp := &testControlPlane{got: make(chan *workerv1.WorkerMessage, 1024)}
	cp.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		conn.SetReadLimit(workerws.MaxFrameBytes)
		ctx := r.Context()
		n := int(cp.conns.Add(1))

		var hello workerv1.WorkerMessage
		if err := workerws.Read(ctx, conn, &hello); err != nil || hello.GetHello() == nil {
			return
		}
		welcome := &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_Welcome{Welcome: &workerv1.WorkerWelcome{
			WorkerSessionId:          "wsess_test",
			SelectedProtocolVersion:  "v1",
			HeartbeatIntervalSeconds: 1,
			Features:                 testFeatures,
		}}}
		if err := workerws.Write(ctx, conn, welcome); err != nil {
			return
		}
		if after != nil {
			after(ctx, conn, n)
		}
		for {
			var msg workerv1.WorkerMessage
			if err := workerws.Read(ctx, conn, &msg); err != nil {
				return
			}
			cp.got <- &msg
		}
	}))
	t.Cleanup(cp.Close)
	return cp
}

// recordingHooks records each hook call in order and keeps the latest send.
type recordingHooks struct {
	mu        sync.Mutex
	calls     []string
	features  [][]string
	send      func(*workerv1.WorkerMessage) bool
	connected chan struct{}
	handled   chan *workerv1.ControlPlaneMessage
}

func newRecordingHooks() *recordingHooks {
	return &recordingHooks{connected: make(chan struct{}, 8), handled: make(chan *workerv1.ControlPlaneMessage, 8)}
}

func (h *recordingHooks) Connected(features []string, send func(*workerv1.WorkerMessage) bool) {
	h.mu.Lock()
	h.calls = append(h.calls, "connected")
	h.features = append(h.features, features)
	h.send = send
	h.mu.Unlock()
	h.connected <- struct{}{}
}

func (h *recordingHooks) Disconnected() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, "disconnected")
}

func (h *recordingHooks) Handle(msg *workerv1.ControlPlaneMessage) { h.handled <- msg }

func (h *recordingHooks) snapshot() ([]string, [][]string, func(*workerv1.WorkerMessage) bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.calls), slices.Clone(h.features), h.send
}

// startWorker runs connection.Run against url until the test ends.
func startWorker(t *testing.T, url string, hooks connection.Hooks) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = connection.Run(ctx, connection.Config{
			ControlPlaneURL: url,
			Hello:           &workerv1.WorkerHello{WorkerId: "wrk_test", SupportedProtocolVersions: []string{"v1"}},
			Log:             slog.New(slog.NewTextHandler(io.Discard, nil)),
			MinBackoff:      10 * time.Millisecond,
			MaxBackoff:      50 * time.Millisecond,
			Session:         hooks,
		})
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
}

func waitConnected(t *testing.T, h *recordingHooks) {
	t.Helper()
	select {
	case <-h.connected:
	case <-time.After(5 * time.Second):
		t.Fatal("Connected hook never ran")
	}
}

func TestConcurrentSendsAreSerialised(t *testing.T) {
	cp := newTestControlPlane(t, nil)
	hooks := newRecordingHooks()
	startWorker(t, cp.URL, hooks)
	waitConnected(t, hooks)
	_, _, send := hooks.snapshot()

	// Twenty goroutines each enqueue ten outputs while heartbeats also run.
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 10 {
				ok := send(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionOutput{
					SessionOutput: &workerv1.SessionOutput{
						SessionId: "tsess_00000000000000000000000000",
						Seq:       uint64(i*10 + j),
						Data:      []byte("x"),
					}}})
				if !ok {
					t.Errorf("send %d/%d was dropped; the queue should hold 200", i, j)
				}
			}
		}()
	}
	wg.Wait()

	// Every frame must decode; a concurrent-writer bug corrupts framing.
	seen := map[uint64]bool{}
	deadline := time.After(10 * time.Second)
	for len(seen) < 200 {
		select {
		case m := <-cp.got:
			if o := m.GetSessionOutput(); o != nil {
				seen[o.GetSeq()] = true
			}
		case <-deadline:
			t.Fatalf("got %d distinct outputs, want 200", len(seen))
		}
	}
	if n := cp.conns.Load(); n != 1 {
		t.Fatalf("worker connected %d times, want 1", n)
	}
}

func TestUnknownBodyIsIgnored(t *testing.T) {
	cp := newTestControlPlane(t, func(ctx context.Context, conn *websocket.Conn, _ int) {
		// An empty body is how a oneof field from a newer control plane decodes.
		_ = workerws.Write(ctx, conn, &workerv1.ControlPlaneMessage{})
	})
	hooks := newRecordingHooks()
	startWorker(t, cp.URL, hooks)
	waitConnected(t, hooks)

	// The worker keeps heartbeating on the same connection.
	deadline := time.After(5 * time.Second)
	for beats := 0; beats < 2; {
		select {
		case m := <-cp.got:
			if m.GetHeartbeat() != nil {
				beats++
			}
		case <-deadline:
			t.Fatal("worker stopped heartbeating after an unknown frame")
		}
	}
	if n := cp.conns.Load(); n != 1 {
		t.Fatalf("worker connected %d times, want 1: an unknown frame dropped the connection", n)
	}
	select {
	case m := <-hooks.handled:
		t.Fatalf("unknown frame reached Handle: %v", m)
	default:
	}
}

func TestSessionMessagesReachHandle(t *testing.T) {
	cp := newTestControlPlane(t, func(ctx context.Context, conn *websocket.Conn, _ int) {
		_ = workerws.Write(ctx, conn, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionInput{
			SessionInput: &workerv1.SessionInput{SessionId: "tsess_00000000000000000000000000", Data: []byte("ls\r")},
		}})
	})
	hooks := newRecordingHooks()
	startWorker(t, cp.URL, hooks)

	select {
	case m := <-hooks.handled:
		if string(m.GetSessionInput().GetData()) != "ls\r" {
			t.Fatalf("Handle got %v, want the session input", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("session input never reached Handle")
	}
}

func TestHooksFollowEachConnection(t *testing.T) {
	cp := newTestControlPlane(t, func(_ context.Context, conn *websocket.Conn, n int) {
		if n == 1 {
			_ = conn.Close(workerws.CloseSessionEnded, "superseded")
		}
	})
	hooks := newRecordingHooks()
	startWorker(t, cp.URL, hooks)
	waitConnected(t, hooks)
	waitConnected(t, hooks)

	calls, features, _ := hooks.snapshot()
	if want := []string{"connected", "disconnected", "connected"}; !slices.Equal(calls, want) {
		t.Fatalf("hook calls = %v, want %v", calls, want)
	}
	for i, f := range features {
		if !slices.Equal(f, testFeatures) {
			t.Fatalf("Connected #%d features = %v, want %v", i+1, f, testFeatures)
		}
	}
}

// Terminal output must never starve heartbeats. Against a control plane that
// reads slowly, a flood of output fills the queue; heartbeats must still get
// through and be acked, so the worker never times the connection out.
func TestHeartbeatsSurviveAnOutputFlood(t *testing.T) {
	var beats atomic.Int32
	cp := newTestControlPlane(t, func(ctx context.Context, conn *websocket.Conn, _ int) {
		for {
			var msg workerv1.WorkerMessage
			if err := workerws.Read(ctx, conn, &msg); err != nil {
				return
			}
			if hb := msg.GetHeartbeat(); hb != nil {
				beats.Add(1)
				ack := &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_HeartbeatAck{
					HeartbeatAck: &workerv1.WorkerHeartbeatAck{Sequence: hb.GetSequence()},
				}}
				if err := workerws.Write(ctx, conn, ack); err != nil {
					return
				}
			}
			time.Sleep(20 * time.Millisecond) // a slow link: about 1.6 MB/s of output
		}
	})
	hooks := newRecordingHooks()
	startWorker(t, cp.URL, hooks)
	waitConnected(t, hooks)
	_, _, send := hooks.snapshot()

	// Flood 32 KiB output frames, dropping whatever does not fit, for longer
	// than the worker's no-ack timeout (three 1-second intervals).
	stop := make(chan struct{})
	flooded := make(chan struct{})
	go func() {
		defer close(flooded)
		chunk := make([]byte, 32<<10)
		for seq := uint64(0); ; seq++ {
			select {
			case <-stop:
				return
			default:
			}
			if !send(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionOutput{
				SessionOutput: &workerv1.SessionOutput{SessionId: "tsess_00000000000000000000000000", Seq: seq, Data: chunk},
			}}) {
				time.Sleep(time.Millisecond)
			}
		}
	}()
	time.Sleep(5 * time.Second)
	close(stop)
	<-flooded

	if n := cp.conns.Load(); n != 1 {
		t.Fatalf("worker connected %d times, want 1: heartbeats were starved and the connection timed out", n)
	}
	if n := beats.Load(); n < 3 {
		t.Fatalf("control plane read %d heartbeats in 5s, want at least 3", n)
	}
}

// Session traffic is not a heartbeat ack. A control plane that keeps sending
// input but never acks has stopped reading this worker's frames, so the
// worker must still time the connection out and reconnect.
func TestSessionTrafficDoesNotStandInForAcks(t *testing.T) {
	cp := newTestControlPlane(t, func(ctx context.Context, conn *websocket.Conn, n int) {
		if n > 1 {
			return
		}
		// Write from a goroutine so the server's read loop keeps running and
		// answers the worker's close frame, as a real control plane would.
		go func() {
			for {
				err := workerws.Write(ctx, conn, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionInput{
					SessionInput: &workerv1.SessionInput{SessionId: "tsess_00000000000000000000000000", Data: []byte("x")},
				}})
				if err != nil {
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(200 * time.Millisecond):
				}
			}
		}()
	})
	hooks := newRecordingHooks()
	var handled atomic.Int32
	stopDrain := make(chan struct{})
	t.Cleanup(func() { close(stopDrain) })
	go func() {
		for {
			select {
			case <-hooks.handled:
				handled.Add(1)
			case <-stopDrain:
				return
			}
		}
	}()
	startWorker(t, cp.URL, hooks)
	waitConnected(t, hooks)

	// The watchdog allows three 1-second intervals without an ack.
	select {
	case <-hooks.connected:
	case <-time.After(8 * time.Second):
		t.Fatal("worker stayed on a connection that sent input but never acked a heartbeat")
	}
	// Input arrives every 200ms, so a connection that lasted until the
	// watchdog fired handled about fifteen; the count can trail by the eight
	// the handled channel buffers. Fewer than five means it dropped early for
	// some other reason, which would prove nothing about the watchdog.
	if n := handled.Load(); n < 5 {
		t.Fatalf("first connection handled %d inputs before the reconnect, want at least 5", n)
	}
}

func TestDialSendsTheSecretAsABearerToken(t *testing.T) {
	got := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case got <- r.Header.Get("Authorization"):
		default:
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = connection.Run(ctx, connection.Config{
			ControlPlaneURL: srv.URL,
			Secret:          "rowk_test-secret",
			Hello:           &workerv1.WorkerHello{WorkerId: "wrk_test", SupportedProtocolVersions: []string{"v1"}},
			Log:             slog.New(slog.NewTextHandler(io.Discard, nil)),
			MinBackoff:      10 * time.Millisecond,
			MaxBackoff:      50 * time.Millisecond,
		})
	}()
	defer func() { cancel(); <-done }()
	select {
	case h := <-got:
		if h != "Bearer rowk_test-secret" {
			t.Fatalf("Authorization = %q, want the secret as a bearer token", h)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the worker never dialled")
	}
}

// A 401 means the secret was revoked or never valid: retrying cannot help,
// so Run stops at once instead of reconnecting forever.
func TestRefusedCredentialStopsRun(t *testing.T) {
	var dials atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dials.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := connection.Run(ctx, connection.Config{
		ControlPlaneURL: srv.URL, Secret: "rowk_revoked",
		Hello:      &workerv1.WorkerHello{WorkerId: "wrk_test", SupportedProtocolVersions: []string{"v1"}},
		Log:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		MinBackoff: 10 * time.Millisecond, MaxBackoff: 50 * time.Millisecond,
	})
	if !errors.Is(err, connection.ErrCredentialRefused) {
		t.Fatalf("Run = %v, want ErrCredentialRefused", err)
	}
	if n := dials.Load(); n != 1 {
		t.Fatalf("dialled %d times, want 1", n)
	}
}

// A hello rejected as unauthorized means the secret belongs to another
// worker: as hopeless as a 401, so it is ErrCredentialRefused (exit 3).
func TestUnauthorizedHelloIsARefusedCredential(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		var hello workerv1.WorkerMessage
		if err := workerws.Read(r.Context(), conn, &hello); err != nil {
			return
		}
		_ = workerws.Write(r.Context(), conn, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_Rejected{
			Rejected: &workerv1.WorkerRejected{Reason: workerv1.WorkerRejected_REASON_UNAUTHORIZED},
		}})
		_ = conn.Close(workerws.CloseRejected, "rejected")
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := connection.Run(ctx, connection.Config{
		ControlPlaneURL: srv.URL, Secret: "rowk_other-worker",
		Hello:      &workerv1.WorkerHello{WorkerId: "wrk_test", SupportedProtocolVersions: []string{"v1"}},
		Log:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		MinBackoff: 10 * time.Millisecond, MaxBackoff: 50 * time.Millisecond,
	})
	if !errors.Is(err, connection.ErrCredentialRefused) || !errors.Is(err, connection.ErrRejected) {
		t.Fatalf("Run = %v, want ErrCredentialRefused wrapping ErrRejected", err)
	}
}

// A frame that cannot be encoded, such as a project path that is not UTF-8,
// is dropped; the connection stays up and the next frame arrives (#99).
func TestUnencodableFrameIsDroppedNotTheConnection(t *testing.T) {
	cp := newTestControlPlane(t, nil)
	hooks := newRecordingHooks()
	startWorker(t, cp.URL, hooks)
	waitConnected(t, hooks)
	_, _, send := hooks.snapshot()

	if !send(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ProjectsReport{ProjectsReport: &workerv1.ProjectsReport{Root: "/home/caf\xe9"}}}) {
		t.Fatal("the bad frame was not queued")
	}
	if !send(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionOutput{SessionOutput: &workerv1.SessionOutput{
		SessionId: "tsess_00000000000000000000000000", Seq: 1, Data: []byte("after"),
	}}}) {
		t.Fatal("the good frame was not queued")
	}
	deadline := time.After(5 * time.Second)
	for arrived := false; !arrived; {
		select {
		case m := <-cp.got:
			arrived = string(m.GetSessionOutput().GetData()) == "after"
		case <-deadline:
			t.Fatal("the frame after the unencodable one never arrived")
		}
	}
	if n := cp.conns.Load(); n != 1 {
		t.Fatalf("worker connected %d times, want 1: the bad frame dropped the connection", n)
	}
}
