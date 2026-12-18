package updates_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/accounts"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/updates"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
)

// answerSetting makes the fake worker answer each auto-update command as a
// worker would: with the setting changed, unless locked or unsaved.
func (r *rig) answerSetting(locked, unsaved bool) {
	r.conns.onSend = func(cmd *workerv1.UpdateCommand) {
		on := cmd.GetMode() == workerv1.UpdateCommand_MODE_AUTO_UPDATE_ON
		auto := on
		if locked {
			auto = false
		} else if unsaved {
			auto = !on
		}
		go r.svc.FromWorker(context.Background(), 7, "worker_1", &workerv1.UpdateStatus{
			RequestId: cmd.GetRequestId(), State: workerv1.UpdateStatus_STATE_UP_TO_DATE, CurrentVersion: "v0.4.0",
			AutoUpdate: auto, AutoUpdateLocked: locked,
		})
	}
}

// answerRestart makes the fake worker answer each restart.
func (r *rig) answerRestart(accepted bool, reason string) {
	r.conns.onRestart = func(rs *workerv1.WorkerRestart) {
		go r.svc.RestartReply(context.Background(), 7, "worker_1", &workerv1.WorkerRestartReply{
			RequestId: rs.GetRequestId(), Accepted: accepted, Reason: reason,
		})
	}
}

func TestAutoUpdateSwitch(t *testing.T) {
	for name, tc := range map[string]struct {
		mode            updates.Mode
		locked, unsaved bool
		want            error
		wantAuto        bool
	}{
		"on":                {mode: updates.AutoUpdateOn, wantAuto: true},
		"off":               {mode: updates.AutoUpdateOff, wantAuto: false},
		"locked":            {mode: updates.AutoUpdateOn, locked: true, want: updates.ErrLocked},
		"locked, off":       {mode: updates.AutoUpdateOff, locked: true, want: updates.ErrLocked},
		"not saved":         {mode: updates.AutoUpdateOff, unsaved: true, want: updates.ErrNotSaved, wantAuto: true},
		"not saved, for on": {mode: updates.AutoUpdateOn, unsaved: true, want: updates.ErrNotSaved},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, time.Second)
			r.answerSetting(tc.locked, tc.unsaved)
			info, err := r.svc.Command(context.Background(), "acct_1", "worker_1", tc.mode)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if info.AutoUpdate != tc.wantAuto || info.AutoUpdateLocked != tc.locked || !info.CanSetAutoUpdate {
				t.Errorf("info = %+v", info)
			}
			want := workerv1.UpdateCommand_MODE_AUTO_UPDATE_OFF
			if tc.mode == updates.AutoUpdateOn {
				want = workerv1.UpdateCommand_MODE_AUTO_UPDATE_ON
			}
			if len(r.conns.sent) != 1 || r.conns.sent[0].GetMode() != want {
				t.Errorf("sent %v, want %v", r.conns.sent, want)
			}
		})
	}
}

// The ledger records the owner's request before it is sent, and the worker's
// answer once it comes: enabled is the worker's setting afterwards, not what
// was asked (#121 LOW-3). No path, URL or version goes into either.
func TestAutoUpdateSwitchRecordsTheWorkersAnswer(t *testing.T) {
	for name, tc := range map[string]struct {
		mode            updates.Mode
		locked, unsaved bool
		enabled         bool
	}{
		"on":                {mode: updates.AutoUpdateOn, enabled: true},
		"off":               {mode: updates.AutoUpdateOff, enabled: false},
		"locked machine":    {mode: updates.AutoUpdateOn, locked: true, enabled: false},
		"failed write, off": {mode: updates.AutoUpdateOff, unsaved: true, enabled: true},
		"failed write, on":  {mode: updates.AutoUpdateOn, unsaved: true, enabled: false},
		"locked, asked off": {mode: updates.AutoUpdateOff, locked: true, enabled: false},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, time.Second)
			r.answerSetting(tc.locked, tc.unsaved)
			_, _ = r.svc.Command(context.Background(), "acct_1", "worker_1", tc.mode)
			requested := tc.mode == updates.AutoUpdateOn
			got := r.events()
			if len(got) != 2 {
				t.Fatalf("recorded %+v, want the request and the answer", got)
			}
			id := r.conns.sent[0].GetRequestId()
			req, ans := got[0], got[1]
			if req.typ != events.WorkerAutoUpdateRequested || req.requestID != id || len(req.extra) != 1 || req.extra["requested"] != requested {
				t.Errorf("request event = %+v", req)
			}
			if ans.typ != events.WorkerAutoUpdateChanged || ans.requestID != id || ans.workerID != "worker_1" || ans.accountID != "acct_1" ||
				len(ans.extra) != 3 || ans.extra["enabled"] != tc.enabled || ans.extra["requested"] != requested || ans.extra["locked"] != tc.locked {
				t.Errorf("answer event = %+v", ans)
			}
		})
	}
}

// With no answer, only the request is recorded: nothing is known to have
// changed.
func TestAutoUpdateSwitchWithoutAnAnswerRecordsOnlyTheRequest(t *testing.T) {
	for name, setup := range map[string]func(*rig){
		"timeout": func(*rig) {},
		"connection gone": func(r *rig) {
			r.conns.onSend = func(*workerv1.UpdateCommand) { go r.svc.ConnGone(context.Background(), 7) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, 50*time.Millisecond)
			setup(r)
			if _, err := r.svc.Command(context.Background(), "acct_1", "worker_1", updates.AutoUpdateOff); err == nil {
				t.Fatal("no answer, yet no error")
			}
			got := r.events()
			if len(got) != 1 || got[0].typ != events.WorkerAutoUpdateRequested {
				t.Fatalf("recorded %+v, want only the request", got)
			}
		})
	}
}

// The worker has changed its setting whether or not the ledger takes the
// answer, so the owner is told what the worker said.
func TestAutoUpdateSwitchAnswerStandsWhenItCannotBeRecorded(t *testing.T) {
	r := newRig(t, time.Second)
	r.failType = events.WorkerAutoUpdateChanged
	r.answerSetting(false, false)
	info, err := r.svc.Command(context.Background(), "acct_1", "worker_1", updates.AutoUpdateOff)
	if err != nil || info.AutoUpdate {
		t.Fatalf("Command = %+v, %v; want the worker's answer", info, err)
	}
}

func TestAutoUpdateSwitchNeedsAWorkerThatHasIt(t *testing.T) {
	r := newRig(t, time.Second)
	r.conns.noSetting = true
	if _, err := r.svc.Command(context.Background(), "acct_1", "worker_1", updates.AutoUpdateOn); !errors.Is(err, updates.ErrSettingNotSupported) {
		t.Fatalf("err = %v, want ErrSettingNotSupported", err)
	}
	if len(r.recorded) != 0 || len(r.conns.sent) != 0 {
		t.Fatalf("recorded %v, sent %v", r.recorded, r.conns.sent)
	}
	// The worker's connection says so, for the panel.
	if i := r.svc.Info("worker_1"); i == nil || i.CanSetAutoUpdate || !i.CanRestart {
		t.Fatalf("info = %+v", i)
	}
}

func TestRestartIsAcceptedAndRecorded(t *testing.T) {
	r := newRig(t, time.Second)
	r.answerRestart(true, "")
	id, err := r.svc.Restart(context.Background(), "acct_1", "worker_1")
	if err != nil {
		t.Fatal(err)
	}
	if id == "" || len(r.conns.restarts) != 1 || r.conns.restarts[0].GetRequestId() != id {
		t.Fatalf("id %q, sent %v", id, r.conns.restarts)
	}
	if len(r.recorded) != 1 || r.recorded[0].typ != events.WorkerRestartRequested || r.recorded[0].extra != nil || r.recorded[0].requestID != id {
		t.Fatalf("recorded %+v", r.recorded)
	}
}

func TestRestartRefusalsAndTheOncePerMinuteRule(t *testing.T) {
	r := newRig(t, 50*time.Millisecond)

	// The worker refuses during a run: the reason comes back, and the
	// refusal does not count against the minute.
	r.answerRestart(false, "a run is active")
	_, err := r.svc.Restart(context.Background(), "acct_1", "worker_1")
	var refused *updates.RefusedError
	if !errors.As(err, &refused) || refused.Reason != "a run is active" {
		t.Fatalf("err = %v, want the worker's refusal", err)
	}

	r.answerRestart(true, "")
	if _, err := r.svc.Restart(context.Background(), "acct_1", "worker_1"); err != nil {
		t.Fatalf("after a refusal: %v", err)
	}
	if _, err := r.svc.Restart(context.Background(), "acct_1", "worker_1"); !errors.Is(err, updates.ErrTooSoon) {
		t.Fatalf("a second restart within a minute = %v, want ErrTooSoon", err)
	}
	if len(r.conns.restarts) != 2 {
		t.Fatalf("sent %d restarts, want 2", len(r.conns.restarts))
	}
}

func TestRestartThatTimesOutStillCounts(t *testing.T) {
	r := newRig(t, 50*time.Millisecond)
	if _, err := r.svc.Restart(context.Background(), "acct_1", "worker_1"); !errors.Is(err, updates.ErrTimeout) {
		t.Fatalf("err = %v, want a timeout", err)
	}
	// The worker may be restarting all the same.
	if _, err := r.svc.Restart(context.Background(), "acct_1", "worker_1"); !errors.Is(err, updates.ErrTooSoon) {
		t.Fatalf("err = %v, want ErrTooSoon", err)
	}
}

func TestRestartRefusedBeforeSending(t *testing.T) {
	for name, tc := range map[string]struct {
		account string
		setup   func(*rig)
		want    error
	}{
		"another account's worker": {account: "acct_2", want: store.ErrNotFound},
		"offline":                  {account: "acct_1", setup: func(r *rig) { r.conns.connected = false }, want: updates.ErrWorkerOffline},
		"not supported":            {account: "acct_1", setup: func(r *rig) { r.conns.noRestart = true }, want: updates.ErrRestartNotSupported},
		"gone at send":             {account: "acct_1", setup: func(r *rig) { r.conns.sendErr = gateway.ErrWorkerOffline }, want: updates.ErrWorkerOffline},
		"queue full":               {account: "acct_1", setup: func(r *rig) { r.conns.sendErr = gateway.ErrQueueFull }, want: updates.ErrQueueFull},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, time.Second)
			if tc.setup != nil {
				tc.setup(r)
			}
			if _, err := r.svc.Restart(context.Background(), tc.account, "worker_1"); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			// Nothing reached the worker, so the next one may try at once.
			r.conns.connected, r.conns.noRestart, r.conns.sendErr = true, false, nil
			r.answerRestart(true, "")
			if _, err := r.svc.Restart(context.Background(), "acct_1", "worker_1"); err != nil {
				t.Fatalf("the next restart = %v", err)
			}
		})
	}
}

func TestRestartEndsWhenTheConnectionGoes(t *testing.T) {
	r := newRig(t, 5*time.Second)
	r.conns.onRestart = func(*workerv1.WorkerRestart) { go r.svc.ConnGone(context.Background(), 7) }
	if _, err := r.svc.Restart(context.Background(), "acct_1", "worker_1"); !errors.Is(err, updates.ErrWorkerOffline) {
		t.Fatalf("err = %v, want ErrWorkerOffline", err)
	}
}

func TestRestartAnswerFromAnotherConnectionIsIgnored(t *testing.T) {
	r := newRig(t, 100*time.Millisecond)
	r.conns.onRestart = func(rs *workerv1.WorkerRestart) {
		go r.svc.RestartReply(context.Background(), 8, "worker_1", &workerv1.WorkerRestartReply{RequestId: rs.GetRequestId(), Accepted: true})
	}
	if _, err := r.svc.Restart(context.Background(), "acct_1", "worker_1"); !errors.Is(err, updates.ErrTimeout) {
		t.Fatalf("err = %v, want a timeout", err)
	}
}

func call(t *testing.T, r *rig, method, path, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	ep := updates.NewEndpoints(r.svc, slog.New(slog.NewTextHandler(io.Discard, nil)))
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /api/v1/workers/{id}/update/auto", ep.AutoUpdate)
	mux.HandleFunc("POST /api/v1/workers/{id}/restart", ep.Restart)
	mux.HandleFunc("POST /api/v1/workers/{id}/usage/reader/install", ep.InstallUsageReader)
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req = req.WithContext(accounts.WithAccount(req.Context(), accounts.Account{ID: "acct_1"}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func TestControlRoutes(t *testing.T) {
	r := newRig(t, 100*time.Millisecond)
	r.answerSetting(false, false)
	if rec, body := call(t, r, http.MethodPut, "/api/v1/workers/worker_1/update/auto", `{"enabled": false}`); rec.Code != http.StatusOK ||
		body["auto_update"] != false || body["auto_update_locked"] != false || body["can_set_auto_update"] != true || body["can_restart"] != true {
		t.Fatalf("auto off: %d %v", rec.Code, body)
	}
	for _, bad := range []string{``, `{}`, `{"enabled": "yes"}`, `{"enabled": true, "path": "/bin"}`, `[]`} {
		if rec, body := call(t, r, http.MethodPut, "/api/v1/workers/worker_1/update/auto", bad); rec.Code != http.StatusBadRequest || body["code"] != "bad_request" {
			t.Errorf("body %q: %d %v, want 400", bad, rec.Code, body)
		}
	}
	r.answerSetting(true, false)
	if rec, body := call(t, r, http.MethodPut, "/api/v1/workers/worker_1/update/auto", `{"enabled": true}`); rec.Code != http.StatusConflict || body["code"] != "locked" {
		t.Fatalf("locked: %d %v", rec.Code, body)
	}

	r.answerRestart(false, "a run is active")
	if rec, body := call(t, r, http.MethodPost, "/api/v1/workers/worker_1/restart", ""); rec.Code != http.StatusConflict ||
		body["code"] != "busy" || body["detail"] != "a run is active" {
		t.Fatalf("refused: %d %v", rec.Code, body)
	}
	r.answerRestart(true, "")
	rec, body := call(t, r, http.MethodPost, "/api/v1/workers/worker_1/restart", "")
	if rec.Code != http.StatusAccepted || body["request_id"] == "" || body["request_id"] == nil {
		t.Fatalf("accepted: %d %v", rec.Code, body)
	}
	rec, body = call(t, r, http.MethodPost, "/api/v1/workers/worker_1/restart", "")
	if rec.Code != http.StatusTooManyRequests || body["code"] != "too_soon" || rec.Header().Get("Retry-After") != "60" {
		t.Fatalf("too soon: %d %v %q", rec.Code, body, rec.Header().Get("Retry-After"))
	}

	r2 := newRig(t, 50*time.Millisecond)
	if rec, body := call(t, r2, http.MethodPost, "/api/v1/workers/worker_1/restart", ""); rec.Code != http.StatusGatewayTimeout || body["code"] != "worker_timeout" {
		t.Fatalf("no answer: %d %v", rec.Code, body)
	}
}
