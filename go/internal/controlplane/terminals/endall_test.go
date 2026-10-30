package terminals_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/terminals"
)

// End all ends every live session, the main one included, each as End
// does; a slot with a request pending is skipped as busy (D-057).
func TestEndAllEndsEveryLiveSessionAndSkipsBusySlots(t *testing.T) {
	ctx := context.Background()
	f := newParallelFixture(t, 4, true)
	web := f.announce(t, &workerv1.SessionAnnounce{TmuxName: "ro-abcd", AgentType: "codex", WorkspaceDir: "/home/u/web"})
	api := f.announce(t, &workerv1.SessionAnnounce{TmuxName: "ro-efgh", AgentType: "codex", WorkspaceDir: "/home/u/api"})
	// One already ended, which End all leaves alone.
	gone := f.announce(t, &workerv1.SessionAnnounce{TmuxName: "ro-ijkm", AgentType: "codex", WorkspaceDir: "/home/u/old"})
	if err := f.svc.RecordExit(ctx, gone); err != nil {
		t.Fatal(err)
	}
	// The web slot is busy: a restart is waiting for the worker.
	if _, err := f.cmd.Restart(ctx, pOwner, web, "codex", ""); err != nil {
		t.Fatal(err)
	}
	f.sent(t)

	ended, skipped, err := f.cmd.EndAll(ctx, pOwner, f.workerID)
	if err != nil {
		t.Fatal(err)
	}
	if len(skipped) != 1 || skipped[0] != (terminals.Skipped{SessionID: web, Reason: terminals.SkipBusy}) {
		t.Fatalf("skipped = %+v, want the busy web slot", skipped)
	}
	var endedSessions []string
	for _, r := range ended {
		endedSessions = append(endedSessions, r.SessionID)
		end := f.sent(t).GetSessionEnd()
		if end == nil || end.GetRequestId() == "" {
			t.Fatalf("sent %v, want a SessionEnd", end)
		}
	}
	slices.Sort(endedSessions)
	want := []string{f.mainID, api}
	slices.Sort(want)
	if !slices.Equal(endedSessions, want) {
		t.Fatalf("ended %v, want the main and api sessions %v", endedSessions, want)
	}
	for _, id := range want {
		if !slices.Contains(f.eventTypes(t, events.SubjectTerminalSession, id), events.TerminalSessionEndRequested) {
			t.Errorf("session %s has no end_requested event", id)
		}
	}
	evts, err := f.st.ListEventsUnscoped(ctx, events.SubjectWorker, f.workerID)
	if err != nil {
		t.Fatal(err)
	}
	last := evts[len(evts)-1]
	if last.Type != events.WorkerEndAllRequested || last.Payload["account_id"] != pOwner ||
		toInt(last.Payload["ended"]) != 2 || toInt(last.Payload["skipped"]) != 1 {
		t.Fatalf("last worker event = %+v", last)
	}
}

func toInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case float64:
		return int(n)
	}
	return -1
}

// Offline, or another account's worker: nothing is sent and nothing recorded.
func TestEndAllSendsNothingWhenItCannot(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		account  string
		parallel bool
		offline  bool
		want     error
	}{
		"offline":           {account: pOwner, parallel: true, offline: true, want: terminals.ErrWorkerOffline},
		"another account's": {account: "acct_other", parallel: true, want: store.ErrNotFound},
		"older worker":      {account: pOwner, want: terminals.ErrNotSupported},
	} {
		t.Run(name, func(t *testing.T) {
			f := newParallelFixture(t, 4, tc.parallel)
			if tc.offline {
				f.unregister(nil)
			}
			before := len(f.eventTypes(t, events.SubjectWorker, f.workerID))
			if _, _, err := f.cmd.EndAll(ctx, tc.account, f.workerID); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			select {
			case m := <-f.toWorker:
				t.Fatalf("sent %v", m)
			default:
			}
			if after := len(f.eventTypes(t, events.SubjectWorker, f.workerID)); after != before {
				t.Fatalf("recorded %d worker events", after-before)
			}
		})
	}
}

func TestEndAllRoute(t *testing.T) {
	f := newParallelFixture(t, 4, true)
	e := terminals.NewEndpoints(f.svc, terminals.NewHub(), f.bridge, nil, quiet)
	mux := http.NewServeMux()
	mux.Handle("POST /api/v1/workers/{id}/terminals/end-all", signedIn(pOwner, e.EndAll))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	code, ctype, body := postJSON(t, srv.URL+"/api/v1/workers/"+f.workerID+"/terminals/end-all", ``)
	ended, _ := body["ended"].([]any)
	skipped, ok := body["skipped"].([]any)
	if code != http.StatusAccepted || ctype != "application/json" || len(ended) != 1 || !ok || len(skipped) != 0 {
		t.Fatalf("end all = %d %s %v", code, ctype, body)
	}
	if end := f.sent(t).GetSessionEnd(); end.GetRequestId() != ended[0] || end.GetSessionId() != f.mainID {
		t.Fatalf("sent %v, want the main session's end with request %v", end, ended[0])
	}
	// The main slot is busy now: a second End all skips it.
	_, _, body = postJSON(t, srv.URL+"/api/v1/workers/"+f.workerID+"/terminals/end-all", ``)
	skipped, _ = body["skipped"].([]any)
	if len(skipped) != 1 {
		t.Fatalf("second end all = %v", body)
	}
	if s, _ := skipped[0].(map[string]any); s["session_id"] != f.mainID || s["reason"] != "busy" {
		t.Fatalf("second end all = %v", body)
	}

	f.unregister(nil)
	code, ctype, body = postJSON(t, srv.URL+"/api/v1/workers/"+f.workerID+"/terminals/end-all", ``)
	if code != http.StatusConflict || ctype != "application/problem+json" || body["code"] != "worker_offline" {
		t.Fatalf("offline = %d %s %v", code, ctype, body)
	}
}
