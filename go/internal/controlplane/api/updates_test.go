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

func (e *env) postUpdate(t *testing.T, token, workerID, action string, into any) int {
	t.Helper()
	return send(t, http.DefaultClient, "POST", e.srv.URL+"/api/v1/workers/"+workerID+"/update/"+action, e.srv.URL, nil, into,
		"Cookie", "ro_session="+token).StatusCode
}

// updateField reads GET /api/v1/workers/{id}'s update: present says whether
// the key is there at all.
func updateField(t *testing.T, e *env, token, id string) (value any, present bool) {
	t.Helper()
	var w map[string]any
	if code := e.get(t, token, "/api/v1/workers/"+id, &w); code != http.StatusOK {
		t.Fatalf("GET worker = %d", code)
	}
	value, present = w["update"]
	return value, present
}

func TestWorkerShowsItsUpdateState(t *testing.T) {
	e := newEnv(t, envOptions{updates: true})
	token := e.signIn(t)
	managed, plain := e.openWorker(t, e.ownerID), e.openWorker(t, e.ownerID)

	if v, ok := updateField(t, e, token, managed); !ok || v != nil {
		t.Fatalf("offline: update = %v (present %v), want null", v, ok)
	}
	o, _ := gateway.NewTestUpdatesOutbound(8)
	unregister := e.reg.Register(managed, o)
	t.Cleanup(func() { unregister(nil) })
	if v, _ := updateField(t, e, token, managed); v == nil {
		t.Fatal("online: update is null")
	} else if u := v.(map[string]any); u["supported"] != true || u["state"] != "unknown" || u["reported_at"] != nil {
		t.Fatalf("online, not yet reported: %v", u)
	}

	e.updates.FromWorker(context.Background(), o.ID(), managed, &workerv1.UpdateStatus{
		State: workerv1.UpdateStatus_STATE_AUTO_UPDATE_OFF, CurrentVersion: "v0.3.0", OfferedVersion: "v0.4.0",
	})
	v, _ := updateField(t, e, token, managed)
	if u := v.(map[string]any); u["state"] != "auto_update_off" || u["current_version"] != "v0.3.0" ||
		u["offered_version"] != "v0.4.0" || u["auto_update"] != false || u["reported_at"] == nil {
		t.Fatalf("reported: %v", u)
	}

	po, _ := gateway.NewTestOutbound(8)
	unregisterPlain := e.reg.Register(plain, po)
	t.Cleanup(func() { unregisterPlain(nil) })
	if v, _ := updateField(t, e, token, plain); v == nil {
		t.Fatal("online without the feature: update is null")
	} else if u := v.(map[string]any); u["supported"] != false || u["state"] != "unknown" {
		t.Fatalf("online without the feature: %v", u)
	}

	var list struct {
		Workers []map[string]any `json:"workers"`
	}
	e.get(t, token, "/api/v1/workers", &list)
	for _, w := range list.Workers {
		if _, ok := w["update"]; ok {
			t.Fatalf("the workers list carries update: %v", w)
		}
	}

	without := newEnv(t, envOptions{})
	tok := without.signIn(t)
	if _, ok := updateField(t, without, tok, without.openWorker(t, without.ownerID)); ok {
		t.Fatal("update present without the update control routes")
	}
}

func TestUpdateRoutesNeedTheOwnersSession(t *testing.T) {
	e := newEnv(t, envOptions{updates: true})
	token := e.signIn(t)
	id := e.openWorker(t, e.ownerID)
	other, _ := e.addAccount(t, "other@example.com")
	for _, action := range []string{"check", "install"} {
		if code := e.postUpdate(t, "", id, action, nil); code != http.StatusUnauthorized {
			t.Errorf("%s without a session = %d, want 401", action, code)
		}
		if code := e.postUpdate(t, other, id, action, nil); code != http.StatusNotFound {
			t.Errorf("%s as another account = %d, want 404", action, code)
		}
		var p map[string]any
		if code := e.postUpdate(t, token, id, action, &p); code != http.StatusConflict || p["code"] != "worker_offline" {
			t.Errorf("%s while offline = %d %v, want 409 worker_offline", action, code, p)
		}
	}
	plain := newEnv(t, envOptions{})
	tok := plain.signIn(t)
	if code := plain.postUpdate(t, tok, plain.openWorker(t, plain.ownerID), "check", nil); code != http.StatusNotFound {
		t.Errorf("without the update control routes = %d, want 404", code)
	}
}

func TestUpdateCommandsReachTheWorkerAndAreRecorded(t *testing.T) {
	for _, tc := range []struct {
		action string
		mode   workerv1.UpdateCommand_Mode
		event  events.Type
	}{
		{"check", workerv1.UpdateCommand_MODE_CHECK, events.WorkerUpdateChecked},
		{"install", workerv1.UpdateCommand_MODE_INSTALL, events.WorkerUpdateRequested},
	} {
		t.Run(tc.action, func(t *testing.T) {
			e := newEnv(t, envOptions{updates: true})
			token := e.signIn(t)
			id := e.openWorker(t, e.ownerID)
			o, sent := gateway.NewTestUpdatesOutbound(8)
			unregister := e.reg.Register(id, o)
			t.Cleanup(func() { unregister(nil) })

			got := make(chan *workerv1.UpdateCommand, 1)
			go func() {
				select {
				case msg := <-sent:
					cmd := msg.GetUpdateCommand()
					got <- cmd
					e.updates.FromWorker(context.Background(), o.ID(), id, &workerv1.UpdateStatus{
						RequestId: cmd.GetRequestId(), State: workerv1.UpdateStatus_STATE_DOWNLOADING,
						CurrentVersion: "v0.3.0", OfferedVersion: "v0.4.0", AutoUpdate: true,
					})
				case <-time.After(5 * time.Second):
				}
			}()
			var info map[string]any
			if code := e.postUpdate(t, token, id, tc.action, &info); code != http.StatusOK {
				t.Fatalf("%s = %d %v", tc.action, code, info)
			}
			if info["state"] != "downloading" || info["offered_version"] != "v0.4.0" || info["auto_update"] != true || info["supported"] != true {
				t.Fatalf("answer = %v", info)
			}
			cmd := <-got
			if cmd.GetMode() != tc.mode {
				t.Errorf("the worker was sent mode %v, want %v", cmd.GetMode(), tc.mode)
			}
			evts, err := e.st.ListEventsUnscoped(context.Background(), events.SubjectWorker, id)
			if err != nil {
				t.Fatal(err)
			}
			var found *events.Event
			for i := range evts {
				if evts[i].Type == tc.event {
					found = &evts[i]
				}
			}
			if found == nil {
				t.Fatalf("no %s event in %v", tc.event, evts)
			}
			if found.Payload["account_id"] != e.ownerID || found.Payload["request_id"] != cmd.GetRequestId() || len(found.Payload) != 2 {
				t.Errorf("payload = %v, want only the account and the request id", found.Payload)
			}
		})
	}
}

func TestUpdateCommandAnswersWhenTheWorkerDoesNotSupportIt(t *testing.T) {
	e := newEnv(t, envOptions{updates: true})
	token := e.signIn(t)
	id := e.openWorker(t, e.ownerID)
	o, _ := gateway.NewTestOutbound(8)
	unregister := e.reg.Register(id, o)
	t.Cleanup(func() { unregister(nil) })
	var p map[string]any
	if code := e.postUpdate(t, token, id, "install", &p); code != http.StatusConflict || p["code"] != "not_supported" {
		t.Fatalf("install = %d %v, want 409 not_supported", code, p)
	}
	evts, _ := e.st.ListEventsUnscoped(context.Background(), events.SubjectWorker, id)
	for _, ev := range evts {
		if ev.Type == events.WorkerUpdateRequested {
			t.Fatal("a refused command was recorded as given")
		}
	}
}

func TestUpdateCommandTimesOutWhenTheWorkerIsSilent(t *testing.T) {
	e := newEnv(t, envOptions{updates: true})
	token := e.signIn(t)
	id := e.openWorker(t, e.ownerID)
	o, _ := gateway.NewTestUpdatesOutbound(8)
	unregister := e.reg.Register(id, o)
	t.Cleanup(func() { unregister(nil) })
	var p map[string]any
	if code := e.postUpdate(t, token, id, "check", &p); code != http.StatusGatewayTimeout || p["code"] != "worker_timeout" {
		t.Fatalf("check = %d %v, want 504 worker_timeout", code, p)
	}
}
