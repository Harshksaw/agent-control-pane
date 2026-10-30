package api_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
)

// control calls one of the worker control routes (D-057).
func (e *env) control(t *testing.T, token, method, path string, body, into any) int {
	t.Helper()
	return send(t, http.DefaultClient, method, e.srv.URL+path, e.srv.URL, body, into, "Cookie", "ro_session="+token).StatusCode
}

func TestWorkerControlRoutesNeedTheOwnersSession(t *testing.T) {
	e := newEnv(t, envOptions{updates: true, terminals: true})
	token := e.signIn(t)
	id := e.openWorker(t, e.ownerID)
	other, _ := e.addAccount(t, "other@example.com")
	for _, r := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPut, "/api/v1/workers/" + id + "/update/auto", map[string]bool{"enabled": false}},
		{http.MethodPost, "/api/v1/workers/" + id + "/restart", nil},
		{http.MethodPost, "/api/v1/workers/" + id + "/terminals/end-all", nil},
	} {
		if code := e.control(t, "", r.method, r.path, r.body, nil); code != http.StatusUnauthorized {
			t.Errorf("%s %s without a session = %d, want 401", r.method, r.path, code)
		}
		if code := e.control(t, other, r.method, r.path, r.body, nil); code != http.StatusNotFound {
			t.Errorf("%s %s as another account = %d, want 404", r.method, r.path, code)
		}
		var p map[string]any
		if code := e.control(t, token, r.method, r.path, r.body, &p); code != http.StatusConflict || p["code"] != "worker_offline" {
			t.Errorf("%s %s while offline = %d %v, want 409 worker_offline", r.method, r.path, code, p)
		}
	}
	plain := newEnv(t, envOptions{})
	tok := plain.signIn(t)
	pid := plain.openWorker(t, plain.ownerID)
	for _, path := range []string{"/restart", "/terminals/end-all"} {
		if code := plain.control(t, tok, http.MethodPost, "/api/v1/workers/"+pid+path, nil, nil); code != http.StatusNotFound {
			t.Errorf("%s without its routes = %d, want 404", path, code)
		}
	}
}

func TestWorkerShowsItsControls(t *testing.T) {
	e := newEnv(t, envOptions{updates: true})
	token := e.signIn(t)
	id := e.openWorker(t, e.ownerID)
	o, _ := gateway.NewTestControlsOutbound(8, gateway.Controls{Updates: true, AutoUpdateSetting: true, Restart: true})
	unregister := e.reg.Register(id, o)
	t.Cleanup(func() { unregister(nil) })
	e.updates.FromWorker(context.Background(), o.ID(), id, &workerv1.UpdateStatus{
		State: workerv1.UpdateStatus_STATE_AUTO_UPDATE_OFF, CurrentVersion: "v0.4.0", OfferedVersion: "v0.5.0", AutoUpdateLocked: true,
	})
	v, _ := updateField(t, e, token, id)
	u, _ := v.(map[string]any)
	if u["auto_update"] != false || u["auto_update_locked"] != true || u["can_set_auto_update"] != true || u["can_restart"] != true {
		t.Fatalf("update = %v", u)
	}
}

// The switch reaches the worker and is recorded with what was asked for; a
// locked worker answers 409 locked.
func TestAutoUpdateSwitchReachesTheWorkerAndIsRecorded(t *testing.T) {
	e := newEnv(t, envOptions{updates: true})
	token := e.signIn(t)
	id := e.openWorker(t, e.ownerID)
	o, sent := gateway.NewTestControlsOutbound(8, gateway.Controls{Updates: true, AutoUpdateSetting: true})
	unregister := e.reg.Register(id, o)
	t.Cleanup(func() { unregister(nil) })
	locked := false
	answer := func() {
		go func() {
			select {
			case msg := <-sent:
				cmd := msg.GetUpdateCommand()
				e.updates.FromWorker(context.Background(), o.ID(), id, &workerv1.UpdateStatus{
					RequestId: cmd.GetRequestId(), State: workerv1.UpdateStatus_STATE_UP_TO_DATE, CurrentVersion: "v0.4.0",
					AutoUpdate: !locked && cmd.GetMode() == workerv1.UpdateCommand_MODE_AUTO_UPDATE_ON, AutoUpdateLocked: locked,
				})
			case <-time.After(5 * time.Second):
			}
		}()
	}
	answer()
	var info map[string]any
	if code := e.control(t, token, http.MethodPut, "/api/v1/workers/"+id+"/update/auto", map[string]bool{"enabled": false}, &info); code != http.StatusOK ||
		info["auto_update"] != false || info["auto_update_locked"] != false {
		t.Fatalf("off = %d %v", code, info)
	}
	// The request before it was sent, then the worker's answer (#121 LOW-3).
	lastTwo := func() (events.Event, events.Event) {
		t.Helper()
		evts, err := e.st.ListEventsUnscoped(context.Background(), events.SubjectWorker, id)
		if err != nil || len(evts) < 2 {
			t.Fatalf("events = %v, %v", evts, err)
		}
		return evts[len(evts)-2], evts[len(evts)-1]
	}
	req, ans := lastTwo()
	if req.Type != events.WorkerAutoUpdateRequested || req.Payload["requested"] != false || req.Payload["account_id"] != e.ownerID ||
		req.Payload["request_id"] == "" || len(req.Payload) != 3 {
		t.Fatalf("request event = %+v", req)
	}
	if ans.Type != events.WorkerAutoUpdateChanged || ans.Payload["enabled"] != false || ans.Payload["requested"] != false ||
		ans.Payload["locked"] != false || ans.Payload["account_id"] != e.ownerID || ans.Payload["request_id"] != req.Payload["request_id"] ||
		len(ans.Payload) != 5 {
		t.Fatalf("answer event = %+v", ans)
	}

	locked = true
	answer()
	var p map[string]any
	if code := e.control(t, token, http.MethodPut, "/api/v1/workers/"+id+"/update/auto", map[string]bool{"enabled": true}, &p); code != http.StatusConflict || p["code"] != "locked" {
		t.Fatalf("locked = %d %v, want 409 locked", code, p)
	}
	// Asked on, held off by the machine: the ledger says off.
	req, ans = lastTwo()
	if req.Type != events.WorkerAutoUpdateRequested || req.Payload["requested"] != true ||
		ans.Type != events.WorkerAutoUpdateChanged || ans.Payload["enabled"] != false || ans.Payload["requested"] != true || ans.Payload["locked"] != true {
		t.Fatalf("locked events = %+v, %+v", req, ans)
	}
}

func TestRestartReachesTheWorkerAndIsRecorded(t *testing.T) {
	e := newEnv(t, envOptions{updates: true})
	token := e.signIn(t)
	id := e.openWorker(t, e.ownerID)
	o, sent := gateway.NewTestControlsOutbound(8, gateway.Controls{Updates: true, Restart: true})
	unregister := e.reg.Register(id, o)
	t.Cleanup(func() { unregister(nil) })
	go func() {
		select {
		case msg := <-sent:
			e.updates.RestartReply(context.Background(), o.ID(), id, &workerv1.WorkerRestartReply{
				RequestId: msg.GetWorkerRestart().GetRequestId(), Accepted: true,
			})
		case <-time.After(5 * time.Second):
		}
	}()
	var got map[string]any
	if code := e.control(t, token, http.MethodPost, "/api/v1/workers/"+id+"/restart", nil, &got); code != http.StatusAccepted || got["request_id"] == nil {
		t.Fatalf("restart = %d %v", code, got)
	}
	evts, _ := e.st.ListEventsUnscoped(context.Background(), events.SubjectWorker, id)
	last := evts[len(evts)-1]
	if last.Type != events.WorkerRestartRequested || last.Payload["request_id"] != got["request_id"] || last.Payload["account_id"] != e.ownerID {
		t.Fatalf("event = %+v", last)
	}
	var p map[string]any
	if code := e.control(t, token, http.MethodPost, "/api/v1/workers/"+id+"/restart", nil, &p); code != http.StatusTooManyRequests || p["code"] != "too_soon" {
		t.Fatalf("second restart = %d %v, want 429 too_soon", code, p)
	}
}
