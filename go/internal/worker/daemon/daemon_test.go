package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strconv"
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
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/connection"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/daemon"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/identity"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session/sessiontest"
)

const sessionID = "tsess_00000000000000000000000000"

// testSecret is the credential the fake control plane accepts.
const testSecret = "rowk_test-secret"

// saveCredential writes a credential for serverURL into dir, as
// ro-worker join would.
func saveCredential(t *testing.T, dir, serverURL string) {
	t.Helper()
	if err := identity.SaveCredential(dir, identity.Credential{ServerURL: serverURL, Secret: testSecret}); err != nil {
		t.Fatal(err)
	}
}

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// Every slot's announce must fit the control queue on connect.
func TestLoadConfigBoundsMaxTerminals(t *testing.T) {
	for v, ok := range map[string]bool{"": true, "1": true, "12": true, "0": false, "13": false, "-1": false} {
		env := map[string]string{"RO_WORKER_STATE_DIR": t.TempDir()}
		if v != "" {
			env["RO_MAX_TERMINALS"] = v
		}
		cfg, err := daemon.LoadConfig(config.FromMap(env))
		if (err == nil) != ok {
			t.Errorf("RO_MAX_TERMINALS=%q: err %v, want ok %v", v, err, ok)
		}
		if v == "" && cfg.MaxTerminals != 4 {
			t.Errorf("default RO_MAX_TERMINALS = %d, want 4", cfg.MaxTerminals)
		}
	}
}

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
	if cfg.RunsDir != "/var/lib/remote-orchestrator/runs" {
		t.Fatalf("default RO_RUNS_DIR = %q, want /var/lib/remote-orchestrator/runs (D-049)", cfg.RunsDir)
	}
	cfg, err = daemon.LoadConfig(config.FromMap(map[string]string{
		"RO_WORKER_STATE_DIR": t.TempDir(), "RO_RUNS_DIR": "/srv/runs",
	}))
	if err != nil || cfg.RunsDir != "/srv/runs" {
		t.Fatalf("RO_RUNS_DIR = %q, %v; want /srv/runs", cfg.RunsDir, err)
	}
	// A relative RO_RUNS_DIR would match no path, turning off the file
	// browser's rule that git never runs under it (D-050).
	for _, dir := range []string{"runs", "./runs", "~/runs"} {
		if _, err := daemon.LoadConfig(config.FromMap(map[string]string{
			"RO_WORKER_STATE_DIR": t.TempDir(), "RO_RUNS_DIR": dir,
		})); err == nil || !strings.Contains(err.Error(), "RO_RUNS_DIR") {
			t.Errorf("RO_RUNS_DIR=%q: err %v, want it refused", dir, err)
		}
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
	cfg.Session.TmuxSession = "ro-test-" + ids.New(ids.Worker) // never a real session on the machine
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
	cfg.Session.TmuxSession = "ro-test-" + ids.New(ids.Worker) // never a real session on the machine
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

// newFakeControlPlane welcomes with terminal_sessions and the extra
// features.
func newFakeControlPlane(t *testing.T, extra ...string) *fakeControlPlane {
	t.Helper()
	cp := &fakeControlPlane{
		hellos: make(chan *workerv1.WorkerHello, 8), got: make(chan *workerv1.WorkerMessage, 1024),
		conns: make(chan *websocket.Conn, 8),
	}
	cp.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testSecret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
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
				HeartbeatIntervalSeconds: 1, Features: append([]string{workerws.FeatureTerminalSessions}, extra...),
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

	// No RO_CONTROL_PLANE_URL: the worker dials the server it joined.
	cfg := daemon.Config{
		WorkerID: ids.New(ids.Worker), StateDir: t.TempDir(),
		MinBackoff: 10 * time.Millisecond, MaxBackoff: 50 * time.Millisecond,
	}
	saveCredential(t, cfg.StateDir, cp.URL)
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
	// The installed adapters, and always the running one.
	got := hello.GetCapabilities().GetAgents()
	if !slices.Contains(got, "claude-code") || !slices.IsSorted(got) {
		t.Fatalf("capabilities.agents = %v, want a sorted list with claude-code", got)
	}
	for _, a := range got {
		if !slices.Contains(agents.Names(), a) {
			t.Fatalf("capabilities.agents = %v: %q is not an adapter", got, a)
		}
	}
	if got := hello.GetCapabilities().GetFeatures(); !slices.Contains(got, "pty") || !slices.Contains(got, "tmux") {
		t.Fatalf("capabilities.features = %v, want pty and tmux", got)
	}
	if got := hello.GetCapabilities().GetFeatures(); slices.Contains(got, workerws.FeatureManagedRuns) {
		t.Fatalf("capabilities.features = %v: managed_runs without an executor", got)
	}
	if got := hello.GetCapabilities().GetFeatures(); slices.Contains(got, workerws.FeatureFileBrowser) {
		t.Fatalf("capabilities.features = %v: file_browser without a usable workspace", got)
	}
	instanceID := hello.GetInstanceId()
	if len(instanceID) != 32 {
		t.Fatalf("instance_id = %q, want 32 hex characters", instanceID)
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
	// The same process reconnecting is the same instance, so the control
	// plane lets it replace its old connection.
	if again := <-cp.hellos; again.GetInstanceId() != instanceID {
		t.Fatalf("reconnect instance_id = %q, want %q", again.GetInstanceId(), instanceID)
	}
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

// joinServer answers POST /api/v1/workers/join with status and, on 200, the
// next of secrets, recording each request body.
func joinServer(t *testing.T, status int, secrets ...string) (*httptest.Server, chan map[string]string) {
	t.Helper()
	bodies := make(chan map[string]string, 8)
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/workers/join" {
			http.NotFound(w, r)
			return
		}
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies <- body
		if status != http.StatusOK {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"title":"refused","status":` + strconv.Itoa(status) + `}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"worker_id": body["worker_id"], "secret": secrets[int(n.Add(1))-1]})
	}))
	t.Cleanup(srv.Close)
	return srv, bodies
}

func TestJoinWritesTheCredentialAndASecondJoinReplacesIt(t *testing.T) {
	srv, bodies := joinServer(t, http.StatusOK, "rowk_first", "rowk_second")
	cfg := daemon.Config{StateDir: t.TempDir(), DisplayName: "build box"}
	ctx := context.Background()

	if err := daemon.Join(ctx, cfg, srv.URL+"/", "k7qm-2xra", false, quietLog()); err != nil {
		t.Fatal(err)
	}
	body := <-bodies
	id, err := identity.Load(cfg.StateDir)
	if err != nil {
		t.Fatalf("join did not create the identity: %v", err)
	}
	if body["code"] != "k7qm-2xra" || body["worker_id"] != id.WorkerID || body["display_name"] != "build box" ||
		body["os"] != runtime.GOOS || body["architecture"] != runtime.GOARCH {
		t.Errorf("request = %v", body)
	}
	c, err := identity.LoadCredential(cfg.StateDir)
	if err != nil || c.ServerURL != srv.URL || c.Secret != "rowk_first" {
		t.Fatalf("credential = %+v, %v; want the server URL without the slash and the secret", c, err)
	}

	if err := daemon.Join(ctx, cfg, srv.URL, "AAAA-BBBB", false, quietLog()); err != nil {
		t.Fatal(err)
	}
	if c, _ := identity.LoadCredential(cfg.StateDir); c.Secret != "rowk_second" {
		t.Errorf("after a second join the secret is %q, want rowk_second", c.Secret)
	}
}

func TestJoinExplainsARefusal(t *testing.T) {
	for status, want := range map[int]string{
		http.StatusNotFound:        "unknown, used or expired",
		http.StatusForbidden:       "another account",
		http.StatusTooManyRequests: "too many",
	} {
		srv, _ := joinServer(t, status)
		cfg := daemon.Config{StateDir: t.TempDir()}
		err := daemon.Join(context.Background(), cfg, srv.URL, "AAAA-BBBB", false, quietLog())
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%d: err = %v, want it to say %q", status, err, want)
		}
		if _, err := identity.LoadCredential(cfg.StateDir); err == nil {
			t.Errorf("%d: a refused join wrote a credential", status)
		}
	}
}

func TestJoinNeedsAnHTTPServerURL(t *testing.T) {
	cfg := daemon.Config{StateDir: t.TempDir()}
	for _, server := range []string{"", "ro.example.com", "ftp://ro.example.com", "http://ro.example.com", "http://192.0.2.10:8080"} {
		if err := daemon.Join(context.Background(), cfg, server, "AAAA-BBBB", false, quietLog()); err == nil {
			t.Errorf("server %q accepted", server)
		}
	}
	// Plain http to another machine is refused before anything is sent,
	// unless allowed.
	err := daemon.Join(context.Background(), cfg, "http://ro.example.com", "AAAA-BBBB", false, quietLog())
	if err == nil || !strings.Contains(err.Error(), "--allow-http") {
		t.Errorf("http to another machine: err = %v, want it to mention --allow-http", err)
	}
	// This machine is fine over http (the tests above join 127.0.0.1). For
	// localhost, only check it is not refused as remote: nothing listens.
	err = daemon.Join(context.Background(), cfg, "http://localhost:1", "AAAA-BBBB", false, quietLog())
	if err == nil || strings.Contains(err.Error(), "--allow-http") {
		t.Errorf("http to localhost: err = %v, want a connection error, not the http refusal", err)
	}
}

func runConfig(t *testing.T) daemon.Config {
	t.Helper()
	cfg := daemon.Config{WorkerID: ids.New(ids.Worker), StateDir: t.TempDir()}
	cfg.Session.Agent = "claude-code"
	cfg.Session.TmuxSession = "ro-main"
	cfg.Session.WorkspaceDir = "/srv/repo"
	return cfg
}

func TestRunWithoutACredentialPrintsTheJoinCommand(t *testing.T) {
	cfg := runConfig(t)
	err := daemon.RunWithBackend(context.Background(), cfg, quietLog(), sessiontest.NewBackend(nil))
	if err == nil || !strings.Contains(err.Error(), "ro-worker join --server") {
		t.Fatalf("err = %v, want the join command", err)
	}
}

func TestRunStopsWhenTheCredentialIsRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	cfg := runConfig(t)
	saveCredential(t, cfg.StateDir, srv.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := daemon.RunWithBackend(ctx, cfg, quietLog(), sessiontest.NewBackend(nil))
	if !errors.Is(err, connection.ErrCredentialRefused) {
		t.Fatalf("err = %v, want ErrCredentialRefused", err)
	}
}

// RO_CONTROL_PLANE_URL still overrides the joined server's URL.
func TestControlPlaneURLOverridesTheCredential(t *testing.T) {
	var dialled atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		dialled.Store(true)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	cfg := runConfig(t)
	cfg.ControlPlaneURL = srv.URL
	saveCredential(t, cfg.StateDir, "http://127.0.0.1:1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = daemon.RunWithBackend(ctx, cfg, quietLog(), sessiontest.NewBackend(nil))
	if !dialled.Load() {
		t.Fatal("the worker did not dial RO_CONTROL_PLANE_URL")
	}
}

func TestASecondWorkerOnTheSameStateDirRefusesToStart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the state-directory lock uses flock")
	}
	cfg := runConfig(t)
	saveCredential(t, cfg.StateDir, "http://127.0.0.1:1")
	release, err := identity.LockStateDir(cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	err = daemon.RunWithBackend(context.Background(), cfg, quietLog(), sessiontest.NewBackend(nil))
	if !errors.Is(err, identity.ErrStateDirLocked) {
		t.Fatalf("run: %v, want ErrStateDirLocked", err)
	}
	err = daemon.Join(context.Background(), cfg, "http://127.0.0.1:1", "AAAA-BBBB", false, quietLog())
	if !errors.Is(err, identity.ErrStateDirLocked) {
		t.Fatalf("join: %v, want ErrStateDirLocked", err)
	}
}

// A redirect from the join endpoint is not followed: a 307 would resend the
// code in the body to another URL, plain http included.
func TestJoinDoesNotFollowRedirects(t *testing.T) {
	var leaked atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { leaked.Store(true) }))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	cfg := daemon.Config{StateDir: t.TempDir()}
	if err := daemon.Join(context.Background(), cfg, srv.URL, "AAAA-BBBB", false, quietLog()); err == nil {
		t.Error("a redirected join succeeded")
	}
	if leaked.Load() {
		t.Error("the join code followed the redirect")
	}
}

// noHooks is an executor that does nothing.
type noHooks struct{}

func (noHooks) Connected([]string, func(*workerv1.WorkerMessage) bool) {}
func (noHooks) Disconnected()                                          {}
func (noHooks) Handle(*workerv1.ControlPlaneMessage)                   {}

// runUserHooks is an executor whose run user's self-check passed.
type runUserHooks struct{ noHooks }

func (runUserHooks) RunUser() bool { return true }

// The worker lists managed_runs only with an executor, isolation_run_user
// only with one that can run agents as the run user, and every process
// start is a new instance.
func TestHelloListsManagedRunsOnlyWithAnExecutor(t *testing.T) {
	hello := func(executions connection.Hooks) *workerv1.WorkerHello {
		t.Helper()
		cp := newFakeControlPlane(t)
		cfg := runConfig(t)
		cfg.Executions = executions
		saveCredential(t, cfg.StateDir, cp.URL)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- daemon.RunWithBackend(ctx, cfg, quietLog(), sessiontest.NewBackend(nil)) }()
		defer func() { cancel(); <-done }()
		select {
		case h := <-cp.hellos:
			return h
		case <-time.After(5 * time.Second):
			t.Fatal("no hello")
			return nil
		}
	}
	without, with, runUser := hello(nil), hello(noHooks{}), hello(runUserHooks{})
	if slices.Contains(without.GetCapabilities().GetFeatures(), workerws.FeatureManagedRuns) {
		t.Fatalf("features without an executor = %v", without.GetCapabilities().GetFeatures())
	}
	if f := with.GetCapabilities().GetFeatures(); !slices.Contains(f, workerws.FeatureManagedRuns) || slices.Contains(f, workerws.FeatureIsolationRunUser) {
		t.Fatalf("features with an executor = %v, want managed_runs alone", f)
	}
	if f := runUser.GetCapabilities().GetFeatures(); !slices.Contains(f, workerws.FeatureManagedRuns) || !slices.Contains(f, workerws.FeatureIsolationRunUser) {
		t.Fatalf("features with a run user = %v, want managed_runs and isolation_run_user", f)
	}
	if without.GetInstanceId() == "" || without.GetInstanceId() == with.GetInstanceId() {
		t.Fatalf("instance ids %q and %q, want a new one per process start", without.GetInstanceId(), with.GetInstanceId())
	}
}

// Without RO_PROJECTS_DIR or a home directory, only the workspace may be
// chosen: never "/", which would allow every folder.
func TestProjectsRootNeverFallsBackToTheFilesystemRoot(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "") // os.UserHomeDir reads it on Windows
	if got := daemon.ProjectsDirForTest("", "/srv/ws"); got != "/srv/ws" {
		t.Fatalf("projects root without a home = %q, want the workspace", got)
	}
	if got := daemon.ProjectsDirForTest("/srv/projects", "/srv/ws"); got != "/srv/projects" {
		t.Fatalf("projects root = %q, want RO_PROJECTS_DIR", got)
	}
}

// The hello carries the display name as a protobuf string; a name that is
// not UTF-8 would fail every handshake (#99).
func TestLoadConfigMakesTheDisplayNameUTF8(t *testing.T) {
	cfg, err := daemon.LoadConfig(config.FromMap(map[string]string{
		"RO_WORKER_STATE_DIR":    t.TempDir(),
		"RO_WORKER_DISPLAY_NAME": "caf\xe9",
	}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.DisplayName != "caf\uFFFD" {
		t.Fatalf("display name = %q, want %q", cfg.DisplayName, "caf\uFFFD")
	}
}
