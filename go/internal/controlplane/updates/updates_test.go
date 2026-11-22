package updates_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/accounts"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/updates"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
)

// fakeConns stands for the registry: one worker, with a connection that does
// or does not support update control. With supported, it negotiated the
// auto-update switch and restart too, unless noSetting or noRestart.
type fakeConns struct {
	mu                   sync.Mutex
	connected            bool
	supported            bool
	noSetting, noRestart bool
	sendErr              error
	conn                 gateway.ConnID
	sent                 []*workerv1.UpdateCommand
	onSend               func(*workerv1.UpdateCommand)
	restarts             []*workerv1.WorkerRestart
	onRestart            func(*workerv1.WorkerRestart)
	noReader             bool
	installs             []*workerv1.UsageReaderInstall
	onInstall            func(*workerv1.UsageReaderInstall)
}

func (f *fakeConns) Controls(string) (bool, gateway.Controls) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connected, gateway.Controls{
		Updates: f.supported, AutoUpdateSetting: f.supported && !f.noSetting, Restart: f.supported && !f.noRestart,
		UsageReaderInstall: f.supported && !f.noReader,
	}
}

func (f *fakeConns) SendConn(_ string, msg *workerv1.ControlPlaneMessage) (gateway.ConnID, error) {
	f.mu.Lock()
	if f.sendErr != nil {
		f.mu.Unlock()
		return 0, f.sendErr
	}
	if in := msg.GetUsageReaderInstall(); in != nil {
		f.installs = append(f.installs, in)
		on, conn := f.onInstall, f.conn
		f.mu.Unlock()
		if on != nil {
			on(in)
		}
		return conn, nil
	}
	if rs := msg.GetWorkerRestart(); rs != nil {
		f.restarts = append(f.restarts, rs)
		on, conn := f.onRestart, f.conn
		f.mu.Unlock()
		if on != nil {
			on(rs)
		}
		return conn, nil
	}
	cmd := msg.GetUpdateCommand()
	f.sent = append(f.sent, cmd)
	on, conn := f.onSend, f.conn
	f.mu.Unlock()
	if on != nil {
		on(cmd)
	}
	return conn, nil
}

type recorded struct {
	workerID, accountID, requestID string
	typ                            events.Type
	extra                          map[string]any
}

type rig struct {
	svc      *updates.Service
	conns    *fakeConns
	recorded []recorded
	// failType makes recording that event fail.
	failType events.Type
	mu       sync.Mutex
}

// events returns what was recorded so far.
func (r *rig) events() []recorded {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recorded(nil), r.recorded...)
}

func newRig(t *testing.T, timeout time.Duration) *rig {
	t.Helper()
	r := &rig{conns: &fakeConns{connected: true, supported: true, conn: 7}}
	owner := func(_ context.Context, workerID, accountID string) error {
		if workerID != "worker_1" || accountID != "acct_1" {
			return store.ErrNotFound
		}
		return nil
	}
	record := func(_ context.Context, workerID, accountID, requestID string, typ events.Type, extra map[string]any) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		if typ == r.failType {
			return errors.New("the ledger is down")
		}
		r.recorded = append(r.recorded, recorded{workerID, accountID, requestID, typ, extra})
		return nil
	}
	r.svc = updates.New(owner, record, r.conns, timeout, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return r
}

// answerWith makes the fake worker reply to each command with st.
func (r *rig) answerWith(st *workerv1.UpdateStatus) {
	r.conns.onSend = func(cmd *workerv1.UpdateCommand) {
		go func() {
			reply := proto.Clone(st).(*workerv1.UpdateStatus)
			reply.RequestId = cmd.GetRequestId()
			r.svc.FromWorker(context.Background(), 7, "worker_1", reply)
		}()
	}
}

var pending = &workerv1.UpdateStatus{
	State: workerv1.UpdateStatus_STATE_AUTO_UPDATE_OFF, CurrentVersion: "v0.3.0", OfferedVersion: "v0.4.0",
}

func TestCommandSendsRecordsAndReturnsTheWorkersAnswer(t *testing.T) {
	for _, tc := range []struct {
		mode  updates.Mode
		want  workerv1.UpdateCommand_Mode
		event events.Type
	}{
		{updates.Check, workerv1.UpdateCommand_MODE_CHECK, events.WorkerUpdateChecked},
		{updates.Install, workerv1.UpdateCommand_MODE_INSTALL, events.WorkerUpdateRequested},
	} {
		r := newRig(t, 0)
		r.answerWith(pending)
		info, err := r.svc.Command(context.Background(), "acct_1", "worker_1", tc.mode)
		if err != nil {
			t.Fatal(err)
		}
		if info.State != updates.StateAutoUpdateOff || info.CurrentVersion != "v0.3.0" || info.OfferedVersion != "v0.4.0" || !info.Supported {
			t.Errorf("info = %+v", info)
		}
		if len(r.conns.sent) != 1 || r.conns.sent[0].GetMode() != tc.want || r.conns.sent[0].GetRequestId() == "" {
			t.Errorf("sent %v, want mode %v", r.conns.sent, tc.want)
		}
		if len(r.recorded) != 1 || r.recorded[0].typ != tc.event || r.recorded[0].extra != nil || r.recorded[0].requestID != r.conns.sent[0].GetRequestId() {
			t.Errorf("recorded %+v", r.recorded)
		}
	}
}

func TestCommandRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		account string
		setup   func(*rig)
		want    error
	}{
		"another account's worker": {account: "acct_2", want: store.ErrNotFound},
		"offline":                  {account: "acct_1", setup: func(r *rig) { r.conns.connected = false }, want: updates.ErrWorkerOffline},
		"not supported":            {account: "acct_1", setup: func(r *rig) { r.conns.supported = false }, want: updates.ErrNotSupported},
		"gone at send":             {account: "acct_1", setup: func(r *rig) { r.conns.sendErr = gateway.ErrWorkerOffline }, want: updates.ErrWorkerOffline},
		"feature gone at send":     {account: "acct_1", setup: func(r *rig) { r.conns.sendErr = gateway.ErrFeatureNotNegotiated }, want: updates.ErrNotSupported},
		"queue full":               {account: "acct_1", setup: func(r *rig) { r.conns.sendErr = gateway.ErrQueueFull }, want: updates.ErrQueueFull},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, time.Second)
			if tc.setup != nil {
				tc.setup(r)
			}
			if _, err := r.svc.Command(context.Background(), tc.account, "worker_1", updates.Install); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if name == "another account's worker" || name == "offline" || name == "not supported" {
				if len(r.recorded) != 0 {
					t.Errorf("recorded %+v for a refused command", r.recorded)
				}
			}
		})
	}
}

func TestCommandTimesOutAndAnotherCanFollow(t *testing.T) {
	r := newRig(t, 50*time.Millisecond)
	if _, err := r.svc.Command(context.Background(), "acct_1", "worker_1", updates.Check); !errors.Is(err, updates.ErrTimeout) {
		t.Fatalf("err = %v, want a timeout", err)
	}
	r.answerWith(pending)
	if _, err := r.svc.Command(context.Background(), "acct_1", "worker_1", updates.Check); err != nil {
		t.Fatalf("after a timeout: %v", err)
	}
}

func TestOneCommandWaitsAtATime(t *testing.T) {
	r := newRig(t, 2*time.Second)
	started := make(chan struct{})
	r.conns.onSend = func(*workerv1.UpdateCommand) { close(started) } // never answers
	done := make(chan error, 1)
	go func() {
		_, err := r.svc.Command(context.Background(), "acct_1", "worker_1", updates.Check)
		done <- err
	}()
	<-started
	if _, err := r.svc.Command(context.Background(), "acct_1", "worker_1", updates.Install); !errors.Is(err, updates.ErrBusy) {
		t.Fatalf("err = %v, want busy", err)
	}
	r.svc.ConnGone(context.Background(), 7)
	if err := <-done; !errors.Is(err, updates.ErrWorkerOffline) {
		t.Fatalf("the waiting command ended with %v, want offline when its connection ended", err)
	}
}

func TestAnswerForAnotherWorkerOrRequestIsIgnored(t *testing.T) {
	r := newRig(t, 100*time.Millisecond)
	r.conns.onSend = func(cmd *workerv1.UpdateCommand) {
		go func() {
			wrong := proto.Clone(pending).(*workerv1.UpdateStatus)
			wrong.RequestId = "ureq_other"
			r.svc.FromWorker(context.Background(), 7, "worker_1", wrong)
			mine := proto.Clone(pending).(*workerv1.UpdateStatus)
			mine.RequestId = cmd.GetRequestId()
			r.svc.FromWorker(context.Background(), 7, "worker_2", mine)
		}()
	}
	if _, err := r.svc.Command(context.Background(), "acct_1", "worker_1", updates.Check); !errors.Is(err, updates.ErrTimeout) {
		t.Fatalf("err = %v, want a timeout", err)
	}
}

func TestInfoFollowsTheConnection(t *testing.T) {
	r := newRig(t, 0)
	r.conns.connected = false
	if r.svc.Info("worker_1") != nil {
		t.Error("an offline worker has an update state")
	}
	r.conns.connected, r.conns.supported = true, false
	if i := r.svc.Info("worker_1"); i == nil || i.Supported || i.State != updates.StateUnknown {
		t.Errorf("unsupported: %+v", i)
	}
	r.conns.supported = true
	if i := r.svc.Info("worker_1"); i == nil || !i.Supported || i.State != updates.StateUnknown {
		t.Errorf("not yet reported: %+v", i)
	}
	r.svc.FromWorker(context.Background(), 7, "worker_1", &workerv1.UpdateStatus{
		State: workerv1.UpdateStatus_STATE_WAITING_FOR_RUN, CurrentVersion: "v0.3.0", OfferedVersion: "v0.4.0",
		Reason: "a supervised run is active", AutoUpdate: true,
	})
	i := r.svc.Info("worker_1")
	if i == nil || i.State != updates.StateWaitingForRun || !i.AutoUpdate || i.Reason == "" || i.ReportedAt.IsZero() {
		t.Errorf("reported: %+v", i)
	}
	r.svc.ConnGone(context.Background(), 7)
	if i := r.svc.Info("worker_1"); i == nil || i.State != updates.StateUnknown {
		t.Errorf("after the connection ended: %+v", i)
	}
}

func TestAWorkersWordsAreBounded(t *testing.T) {
	r := newRig(t, 0)
	long := make([]rune, 5000)
	for i := range long {
		long[i] = 'é'
	}
	r.svc.FromWorker(context.Background(), 7, "worker_1", &workerv1.UpdateStatus{
		State: workerv1.UpdateStatus_State(99), Reason: string(long), CurrentVersion: string(long), OfferedVersion: "\xff\xfe",
	})
	i := r.svc.Info("worker_1")
	if i.State != updates.StateUnknown {
		t.Errorf("a state from a newer worker shows as %q", i.State)
	}
	if n := len([]rune(i.Reason)); n != 300 {
		t.Errorf("reason has %d characters, want 300", n)
	}
	if n := len([]rune(i.CurrentVersion)); n != 64 {
		t.Errorf("current_version has %d characters, want 64", n)
	}
	if i.OfferedVersion != "��" {
		t.Errorf("offered_version = %q, want invalid UTF-8 replaced", i.OfferedVersion)
	}
}

func post(t *testing.T, r *rig, path, account, id string) (int, map[string]any) {
	t.Helper()
	ep := updates.NewEndpoints(r.svc, slog.New(slog.NewTextHandler(io.Discard, nil)))
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/workers/{id}/update/check", ep.Check)
	mux.HandleFunc("POST /api/v1/workers/{id}/update/install", ep.Install)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/workers/"+id+"/update/"+path, nil)
	req = req.WithContext(accounts.WithAccount(req.Context(), accounts.Account{ID: account}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}
	return rec.Code, body
}

func TestRoutes(t *testing.T) {
	r := newRig(t, 100*time.Millisecond)
	r.answerWith(pending)
	code, body := post(t, r, "check", "acct_1", "worker_1")
	if code != http.StatusOK || body["state"] != "auto_update_off" || body["current_version"] != "v0.3.0" ||
		body["offered_version"] != "v0.4.0" || body["supported"] != true || body["reported_at"] == nil {
		t.Fatalf("check: %d %v", code, body)
	}
	if code, body := post(t, r, "install", "acct_1", "worker_1"); code != http.StatusOK || r.recorded[len(r.recorded)-1].typ != events.WorkerUpdateRequested {
		t.Fatalf("install: %d %v", code, body)
	}
	for name, tc := range map[string]struct {
		account, id string
		setup       func()
		status      int
		code        string
	}{
		"unknown worker": {"acct_1", "worker_9", nil, 404, "not_found"},
		"other account":  {"acct_2", "worker_1", nil, 404, "not_found"},
		"offline":        {"acct_1", "worker_1", func() { r.conns.connected = false }, 409, "worker_offline"},
		"unsupported":    {"acct_1", "worker_1", func() { r.conns.connected, r.conns.supported = true, false }, 409, "not_supported"},
		"no answer":      {"acct_1", "worker_1", func() { r.conns.supported = true; r.conns.onSend = nil }, 504, "worker_timeout"},
	} {
		if tc.setup != nil {
			tc.setup()
		}
		code, body := post(t, r, "check", tc.account, tc.id)
		if code != tc.status || body["code"] != tc.code {
			t.Errorf("%s: %d %v, want %d %s", name, code, body, tc.status, tc.code)
		}
	}
}
