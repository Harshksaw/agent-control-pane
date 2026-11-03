package workerws_test

// End-to-end tests of the worker protocol binding: the real control-plane
// gateway and the real worker client, talking over a real WebSocket, backed
// by the in-memory store.

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store/memory"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/clock"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/connection"
)

const (
	interval = time.Second // the protocol carries whole seconds
	timeout  = 3 * time.Second
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// testAccount owns the workers that view reads back: reads are scoped to an
// account (D-009).
const testAccount = "acct_test"

// plane is the control plane's worker service and the store behind it.
type plane struct {
	*workers.Service
	st *memory.Store
}

func controlPlane(t *testing.T) (*server, plane) {
	t.Helper()
	st := memory.New()
	ctx := context.Background()
	if err := st.InTx(ctx, func(tx store.Tx) error {
		return tx.CreateAccount(ctx, store.Account{ID: testAccount, Email: "test@example.com", CreatedAt: time.Now()})
	}); err != nil {
		t.Fatal(err)
	}
	svc, err := workers.NewService(st, clock.Real{}, workers.Config{HeartbeatInterval: interval, SessionTimeout: timeout}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("GET "+gateway.Path, gateway.New(svc, gateway.NewRegistry(), nil, timeout, quiet))
	srv := httptest.NewUnstartedServer(mux)
	tl := &trackingListener{Listener: srv.Listener}
	srv.Listener = tl
	srv.Start()
	t.Cleanup(srv.Close)
	return &server{srv, tl}, plane{svc, st}
}

type server struct {
	*httptest.Server
	ln *trackingListener
}

// trackingListener remembers raw connections so a test can cut them the way
// a network failure would. (httptest stops tracking hijacked connections,
// which is what a WebSocket is.)
type trackingListener struct {
	net.Listener
	mu    sync.Mutex
	conns []net.Conn
}

func (l *trackingListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.mu.Lock()
		l.conns = append(l.conns, c)
		l.mu.Unlock()
	}
	return c, err
}

// dropAll closes every connection without a WebSocket close handshake.
func (l *trackingListener) dropAll() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, c := range l.conns {
		_ = c.Close()
	}
	l.conns = nil
}

func hello(id string) *workerv1.WorkerHello {
	return &workerv1.WorkerHello{
		WorkerId: id, WorkerVersion: "0.0.0-test", SupportedProtocolVersions: []string{worker.ProtocolV1},
		Os: runtime.GOOS, Architecture: runtime.GOARCH,
		Capabilities: &workerv1.WorkerCapabilities{Resources: &workerv1.WorkerResources{CpuCount: 2}},
	}
}

// welcomes records each session the worker opens.
type welcomes struct {
	mu  sync.Mutex
	ids []string
	ch  chan string
}

func newWelcomes() *welcomes { return &welcomes{ch: make(chan string, 10)} }

func (w *welcomes) record(m *workerv1.WorkerWelcome) {
	w.mu.Lock()
	w.ids = append(w.ids, m.GetWorkerSessionId())
	w.mu.Unlock()
	w.ch <- m.GetWorkerSessionId()
}

func (w *welcomes) next(t *testing.T) string {
	t.Helper()
	select {
	case id := <-w.ch:
		return id
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not register")
		return ""
	}
}

// join joins the worker to testAccount, as ro-worker join would, and
// returns its secret.
func (p plane) join(t *testing.T, id string) string {
	t.Helper()
	ctx := context.Background()
	c, err := p.CreateJoinCode(ctx, testAccount)
	if err != nil {
		t.Fatal(err)
	}
	j, err := p.Join(ctx, workers.JoinRequest{Code: c.Code, WorkerID: id, OS: runtime.GOOS, Architecture: runtime.GOARCH}, "192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	return j.Secret
}

// bearer is the dial option carrying secret.
func bearer(secret string) *websocket.DialOptions {
	return &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": []string{"Bearer " + secret}}}
}

func startWorker(t *testing.T, url, secret, id string, w *welcomes) (stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- connection.Run(ctx, connection.Config{
			ControlPlaneURL: url, Secret: secret, Hello: hello(id), Log: quiet,
			MinBackoff: 50 * time.Millisecond, MaxBackoff: 200 * time.Millisecond,
			OnWelcome: w.record,
		})
	}()
	stopped := false
	stop = func() error {
		if stopped {
			return nil
		}
		stopped = true
		cancel()
		return <-done
	}
	t.Cleanup(func() { _ = stop() })
	return stop
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// view claims the worker for testAccount, as a join would, and reads it.
func view(t *testing.T, p plane, id string) workers.View {
	t.Helper()
	ctx := context.Background()
	if err := p.st.InTx(ctx, func(tx store.Tx) error { return tx.ClaimWorker(ctx, id, testAccount) }); err != nil {
		t.Fatal(err)
	}
	v, err := p.Get(ctx, id, testAccount)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestRegisterHeartbeatAndGracefulShutdown(t *testing.T) {
	srv, svc := controlPlane(t)
	id := ids.New(ids.Worker)
	w := newWelcomes()
	stop := startWorker(t, srv.URL, svc.join(t, id), id, w)
	sessionID := w.next(t)

	v := view(t, svc, id)
	if v.Status != worker.StatusOnline || v.Worker.Capabilities.CPUCount != 2 || v.Worker.OS != runtime.GOOS {
		t.Fatalf("after register: %+v", v)
	}
	eventually(t, "a heartbeat", func() bool { return view(t, svc, id).Session.LastSequence >= 2 })

	if err := stop(); err != nil {
		t.Fatalf("worker Run returned %v on shutdown", err)
	}
	eventually(t, "session end", func() bool { return !view(t, svc, id).Session.Open() })
	v = view(t, svc, id)
	if v.Status != worker.StatusOffline || v.Session.ID != sessionID || v.Session.EndReason != worker.EndClosedByWorker {
		t.Fatalf("after shutdown: status=%s session=%+v", v.Status, v.Session)
	}
}

// A protocol version the control plane does not speak is refused every
// time, and the worker keeps retrying at its longest backoff instead of
// exiting (review A4-2): Run ends only at shutdown, and opens no session.
func TestUnsupportedProtocolIsRetried(t *testing.T) {
	srv, svc := controlPlane(t)
	h := hello(ids.New(ids.Worker))
	h.SupportedProtocolVersions = []string{"orchestrator.worker.v99"}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	err := connection.Run(ctx, connection.Config{ControlPlaneURL: srv.URL, Secret: svc.join(t, h.WorkerId), Hello: h, Log: quiet,
		MinBackoff: time.Millisecond, MaxBackoff: 50 * time.Millisecond})
	if err != nil {
		t.Fatalf("Run = %v, want nil at shutdown", err)
	}
	if v := view(t, svc, h.WorkerId); v.Session != nil {
		t.Fatalf("a refused hello opened session %+v", v.Session)
	}
}

func TestReconnectAfterConnectionLossOpensNewSession(t *testing.T) {
	srv, svc := controlPlane(t)
	id := ids.New(ids.Worker)
	w := newWelcomes()
	startWorker(t, srv.URL, svc.join(t, id), id, w)
	first := w.next(t)

	srv.ln.dropAll() // network failure

	second := w.next(t)
	if second == first {
		t.Fatal("reconnect reused the old session")
	}
	eventually(t, "online on new session", func() bool {
		v := view(t, svc, id)
		return v.Status == worker.StatusOnline && v.Session.ID == second
	})
}

func TestSilentWorkerTimesOut(t *testing.T) {
	srv, svc := controlPlane(t)
	id := ids.New(ids.Worker)
	ctx := context.Background()

	conn, _, err := websocket.Dial(ctx, "ws"+srv.URL[len("http"):]+workerws.Path, bearer(svc.join(t, id)))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if err := workerws.Write(ctx, conn, &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_Hello{Hello: hello(id)}}); err != nil {
		t.Fatal(err)
	}
	var reply workerv1.ControlPlaneMessage
	if err := workerws.Read(ctx, conn, &reply); err != nil || reply.GetWelcome() == nil {
		t.Fatalf("handshake: %v %v", err, reply.GetBody())
	}

	// Send nothing. The gateway must close with a reason and record why.
	err = workerws.Read(ctx, conn, &reply)
	if websocket.CloseStatus(err) != workerws.CloseSessionEnded {
		t.Fatalf("close = %v, want %d", err, workerws.CloseSessionEnded)
	}
	eventually(t, "session end", func() bool { return !view(t, svc, id).Session.Open() })
	if r := view(t, svc, id).Session.EndReason; r != worker.EndHeartbeatTimeout {
		t.Errorf("end reason = %s", r)
	}
}

func TestFirstFrameMustBeHello(t *testing.T) {
	srv, svc := controlPlane(t)
	ctx := context.Background()
	conn, _, err := websocket.Dial(ctx, "ws"+srv.URL[len("http"):]+workerws.Path, bearer(svc.join(t, ids.New(ids.Worker))))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	_ = workerws.Write(ctx, conn, &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_Heartbeat{Heartbeat: &workerv1.WorkerHeartbeat{Sequence: 1}}})
	var reply workerv1.ControlPlaneMessage
	err = workerws.Read(ctx, conn, &reply)
	if websocket.CloseStatus(err) != workerws.CloseProtocolViolation {
		t.Fatalf("close = %v, want %d", err, workerws.CloseProtocolViolation)
	}
}

func TestWriteSaysWhenAFrameCannotBeEncoded(t *testing.T) {
	bad := &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ProjectsReport{ProjectsReport: &workerv1.ProjectsReport{Root: "/home/caf\xe9"}}}
	// Encoding fails before the connection is touched.
	if err := workerws.Write(context.Background(), nil, bad); !errors.Is(err, workerws.ErrUnencodable) {
		t.Fatalf("Write = %v, want ErrUnencodable", err)
	}
}
