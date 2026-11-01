// Package e2e tests the control plane, a worker and a browser tab together,
// in one process: the real control-plane wiring (app.NewStack) on the
// memory store, a real worker (daemon.RunWithBackend) whose terminal is the
// fake in worker/session/sessiontest, and the browser's HTTP and WebSocket
// calls made by hand.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/app"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store/memory"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/daemon"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session/sessiontest"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

const (
	ownerEmail = "owner@example.com"
	password   = "correct horse battery"
	scrollback = "scrollback"
)

type controlPlane struct {
	URL   string
	stack *app.Stack
	db    *memory.Store
}

// startControlPlane serves the real control plane on the memory store.
func startControlPlane(t *testing.T, opts ...func(*app.Config)) *controlPlane {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cfg := app.Config{
		HeartbeatInterval: time.Second, SessionTimeout: 5 * time.Second, SessionTTL: time.Hour,
		ContextEngineURL: "http://127.0.0.1:1",
	}
	for _, o := range opts {
		o(&cfg)
	}
	db := memory.New()
	st, err := app.NewStack(ctx, db, cfg, quiet)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(st.Handler)
	// As in app.Serve: worker connections and streams end with this context.
	srv.Config.BaseContext = func(net.Listener) context.Context { return ctx }
	srv.Start()
	t.Cleanup(func() {
		// Stop new connections first, so none can start while Drain waits;
		// Close does not wait for hijacked WebSockets, which Drain then does.
		cancel()
		srv.Close()
		dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer dcancel()
		if err := st.Drain(dctx); err != nil {
			t.Errorf("control plane did not drain: %v", err)
		}
	})
	return &controlPlane{URL: srv.URL, stack: st, db: db}
}

// user is a signed-in browser: its session cookie, and on API requests an
// Origin naming the control plane itself, which the origin check accepts.
// The stream is dialled without an Origin (allowed for a WebSocket client
// that is not a browser), so RO_WEB_ORIGINS is not exercised here; the api
// and terminals packages test it.
type user struct {
	t     *testing.T
	cp    *controlPlane
	token string
}

// setUp runs first-run setup with the token the log would print.
func (cp *controlPlane) setUp(t *testing.T, email string) *user {
	t.Helper()
	u := &user{t: t, cp: cp}
	body := map[string]string{"setup_token": cp.stack.Accounts.SetupToken(), "email": email, "password": password}
	u.token = u.signIn("/api/v1/auth/setup", body)
	return u
}

// logIn signs in to an existing account.
func (cp *controlPlane) logIn(t *testing.T, email string) *user {
	t.Helper()
	u := &user{t: t, cp: cp}
	u.token = u.signIn("/api/v1/auth/login", map[string]string{"email": email, "password": password})
	return u
}

func (u *user) signIn(path string, body any) string {
	u.t.Helper()
	resp := u.request(http.MethodPost, path, body)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		u.t.Fatalf("POST %s = %d, want 200", path, resp.StatusCode)
	}
	for _, c := range resp.Cookies() {
		if c.Name == "ro_session" {
			return c.Value
		}
	}
	u.t.Fatalf("POST %s set no session cookie", path)
	return ""
}

func (u *user) request(method, path string, body any) *http.Response {
	u.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, u.cp.URL+path, rd)
	if err != nil {
		u.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", u.cp.URL)
	if u.token != "" {
		req.AddCookie(&http.Cookie{Name: "ro_session", Value: u.token})
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		u.t.Fatal(err)
	}
	return resp
}

// call makes a request and decodes a JSON answer into into, if given. It
// returns the status.
func (u *user) call(method, path string, body, into any) int {
	u.t.Helper()
	resp := u.request(method, path, body)
	defer resp.Body.Close()
	if into != nil && resp.StatusCode < 300 {
		if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
			u.t.Fatalf("%s %s: decode: %v", method, path, err)
		}
	}
	return resp.StatusCode
}

// joinCode is the dashboard's Add worker.
func (u *user) joinCode() string {
	u.t.Helper()
	var c struct{ Code string }
	if got := u.call(http.MethodPost, "/api/v1/join-codes", nil, &c); got != http.StatusCreated || c.Code == "" {
		u.t.Fatalf("POST /join-codes = %d %+v, want 201 with a code", got, c)
	}
	return c.Code
}

type terminalSession struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

// waitForSession polls the worker's sessions until a running one appears.
func (u *user) waitForSession(workerID string) terminalSession {
	u.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var list struct{ Sessions []terminalSession }
		if u.call(http.MethodGet, "/api/v1/workers/"+workerID+"/sessions", nil, &list) == http.StatusOK {
			for _, s := range list.Sessions {
				if s.Status == "running" {
					return s
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	u.t.Fatalf("no running session for worker %s", workerID)
	return terminalSession{}
}

// dialStream opens a tab's WebSocket. It returns the HTTP status of a
// refused upgrade, or nil and 101.
func (u *user) dialStream(sessionID string) (*websocket.Conn, int) {
	u.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := http.Header{"Cookie": {"ro_session=" + u.token}}
	conn, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(u.cp.URL, "http")+"/api/v1/sessions/"+sessionID+"/stream",
		&websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		if resp == nil {
			u.t.Fatalf("dial stream: %v", err)
		}
		return nil, resp.StatusCode
	}
	return conn, http.StatusSwitchingProtocols
}

// tab is an open terminal stream, framed as in terminals/wire.go.
type tab struct {
	t    *testing.T
	conn *websocket.Conn
}

// openStream opens a tab and sends its size, which must come first.
func (u *user) openStream(sessionID string, cols, rows uint16) *tab {
	u.t.Helper()
	conn, status := u.dialStream(sessionID)
	if conn == nil {
		u.t.Fatalf("stream upgrade refused: %d", status)
	}
	u.t.Cleanup(func() { conn.CloseNow() })
	tb := &tab{t: u.t, conn: conn}
	tb.send([]byte{0x02, byte(cols >> 8), byte(cols), byte(rows >> 8), byte(rows)})
	return tb
}

func (tb *tab) send(frame []byte) {
	tb.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := tb.conn.Write(ctx, websocket.MessageBinary, frame); err != nil {
		tb.t.Fatalf("tab write: %v", err)
	}
}

// Type sends keystrokes.
func (tb *tab) Type(s string) { tb.t.Helper(); tb.send(append([]byte{0x01}, s...)) }

func (tb *tab) readFrame() []byte {
	tb.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, f, err := tb.conn.Read(ctx)
	if err != nil {
		tb.t.Fatalf("tab read: %v", err)
	}
	if len(f) == 0 {
		tb.t.Fatal("tab read an empty frame")
	}
	return f
}

// ReadSnapshot collects snapshot frames up to the final one, skipping status
// and "worker offline". A tab can attach in the moment after a worker's
// connection is up and before it announces its sessions: it is told the
// worker is offline, stays attached, and gets the snapshot once the
// announce re-attaches it (Bridge.Assigned), which is what a browser sees.
func (tb *tab) ReadSnapshot() string {
	tb.t.Helper()
	var snap []byte
	for {
		switch f := tb.readFrame(); f[0] {
		case 0x02:
			snap = append(snap, f[1:]...)
		case 0x03:
			return string(append(snap, f[1:]...))
		case 0x04, 0x05:
		default:
			tb.t.Fatalf("frame %#x before the snapshot ended", f[0])
		}
	}
}

// ReadOutput returns the data of the next output frame, skipping status.
func (tb *tab) ReadOutput() string {
	tb.t.Helper()
	for {
		f := tb.readFrame()
		if f[0] == 0x01 && len(f) >= 9 {
			return string(f[9:])
		}
		if f[0] != 0x04 {
			tb.t.Fatalf("frame %#x, want output", f[0])
		}
	}
}

// workerProc is a running ro-worker with a fake terminal.
type workerProc struct {
	ID      string
	backend *sessiontest.Backend
	done    chan error
	cancel  context.CancelFunc
}

// joinAndStartWorker runs `ro-worker join` with code, then `ro-worker`.
// With via set, the worker reaches the control plane through it.
func joinAndStartWorker(t *testing.T, cp *controlPlane, code string, via ...*tcpProxy) *workerProc {
	t.Helper()
	cfg := joinWorker(t, cp, code)
	if len(via) > 0 {
		cfg.ControlPlaneURL = via[0].URL // joined directly; runs through the proxy
	}
	return startWorker(t, cfg)
}

// joinWorker runs `ro-worker join` with code in a new state directory and
// returns the configuration to run the worker with.
func joinWorker(t *testing.T, cp *controlPlane, code string) daemon.Config {
	t.Helper()
	dir := t.TempDir()
	cfg := daemon.Config{
		StateDir: dir, DisplayName: "e2e box", MinBackoff: 20 * time.Millisecond, MaxBackoff: 100 * time.Millisecond,
		Session: session.Config{Agent: "claude-code", TmuxSession: "ro-main", WorkspaceDir: dir},
	}
	if err := daemon.Join(context.Background(), cfg, cp.URL, code, false, quiet); err != nil {
		t.Fatalf("ro-worker join: %v", err)
	}
	return cfg
}

// startWorker runs `ro-worker` with cfg until the test ends or stop.
func startWorker(t *testing.T, cfg daemon.Config) *workerProc {
	t.Helper()
	return startWorkerOn(t, cfg, sessiontest.NewBackend([]byte(scrollback)))
}

// startWorkerOn is startWorker with the terminal on backend, which may be
// one an earlier worker process left running, as tmux keeps a session
// across a restart.
func startWorkerOn(t *testing.T, cfg daemon.Config, backend *sessiontest.Backend) *workerProc {
	t.Helper()
	id, err := daemon.ResolveWorkerID(cfg, quiet)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	w := &workerProc{ID: id, backend: backend, done: make(chan error, 1), cancel: cancel}
	go func() { w.done <- daemon.RunWithBackend(ctx, cfg, quiet, w.backend) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-w.done:
		case <-time.After(5 * time.Second):
			t.Error("the worker did not stop")
		}
	})
	return w
}

// stop shuts the worker down as SIGTERM would: it says goodbye.
func (w *workerProc) stop(t *testing.T) {
	t.Helper()
	w.cancel()
	_ = w.exit(t)
}

// exit waits for the worker to stop on its own and returns why.
func (w *workerProc) exit(t *testing.T) error {
	t.Helper()
	select {
	case err := <-w.done:
		w.done <- err // for the cleanup
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the worker kept running")
		return nil
	}
}

// tcpProxy forwards connections to the control plane, and can cut them all
// at once, as a network failure would.
type tcpProxy struct {
	URL string
	ln  net.Listener

	mu     sync.Mutex
	conns  []net.Conn
	paused bool
	frozen bool
}

func startProxy(t *testing.T, cp *controlPlane) *tcpProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	target := strings.TrimPrefix(cp.URL, "http://")
	p := &tcpProxy{URL: "http://" + ln.Addr().String(), ln: ln}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			p.mu.Lock()
			paused := p.paused
			p.mu.Unlock()
			if paused {
				_ = c.Close() // the network is still down
				continue
			}
			up, err := net.Dial("tcp", target)
			if err != nil {
				_ = c.Close()
				continue
			}
			p.mu.Lock()
			p.conns = append(p.conns, c, up)
			p.mu.Unlock()
			go func() { p.pipe(up, c); p.closeUnlessFrozen(up) }()
			go func() { p.pipe(c, up); p.closeUnlessFrozen(c) }()
		}
	}()
	t.Cleanup(func() { _ = ln.Close(); p.Cut() })
	return p
}

// Cut closes every connection through the proxy. New ones still work,
// unless paused.
func (p *tcpProxy) Cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.conns {
		_ = c.Close()
	}
	p.conns = nil
}

// pipe copies src to dst, dropping what it reads while the proxy is frozen.
func (p *tcpProxy) pipe(dst io.Writer, src io.Reader) {
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			p.mu.Lock()
			frozen := p.frozen
			p.mu.Unlock()
			if !frozen {
				if _, werr := dst.Write(buf[:n]); werr != nil {
					return
				}
			}
		}
		if err != nil {
			return
		}
	}
}

// closeUnlessFrozen passes a close on, unless frozen: a partition carries no
// FIN either. Cut still closes it.
func (p *tcpProxy) closeUnlessFrozen(c net.Conn) {
	p.mu.Lock()
	frozen := p.frozen
	p.mu.Unlock()
	if !frozen {
		_ = c.Close()
	}
}

// Freeze keeps the current connections open but drops everything sent on
// them from now on, as a partition or a machine that froze would: neither
// end sees a close. With Pause, the worker cannot reconnect either.
func (p *tcpProxy) Freeze() { p.mu.Lock(); p.frozen = true; p.mu.Unlock() }

// Pause refuses new connections until Resume; Cut ends the current ones.
func (p *tcpProxy) Pause() { p.mu.Lock(); p.paused = true; p.mu.Unlock() }

// Resume accepts connections again and ends a Freeze. Cut first to end the
// frozen connections rather than let them flow again.
func (p *tcpProxy) Resume() { p.mu.Lock(); p.paused, p.frozen = false, false; p.mu.Unlock() }
