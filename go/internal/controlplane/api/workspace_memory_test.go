package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// Workspace memory (D-078): the owner's view of a worker's page, and the
// owner's names for its tabs.

type workerView struct {
	View struct {
		Tab   *string `json:"tab"`
		Panel *string `json:"panel"`
	} `json:"view"`
}

func (e *env) putView(t *testing.T, token, workerID string, body any, into any) int {
	t.Helper()
	return send(t, http.DefaultClient, "PUT", e.srv.URL+"/api/v1/workers/"+workerID+"/view", e.srv.URL, body, into,
		"Cookie", "ro_session="+token).StatusCode
}

func (e *env) renameSession(t *testing.T, token, sessionID string, body any, into any) int {
	t.Helper()
	return send(t, http.DefaultClient, "PATCH", e.srv.URL+"/api/v1/sessions/"+sessionID, e.srv.URL, body, into,
		"Cookie", "ro_session="+token).StatusCode
}

func TestTheWorkerPageRemembersItsView(t *testing.T) {
	e := newEnv(t, envOptions{})
	a := e.signIn(t)
	b, _ := e.addAccount(t, "second@example.com")
	id := ids.New(ids.Worker)
	if got := e.join(t, e.newCode(t, a).Code, id, nil); got != http.StatusOK {
		t.Fatalf("join = %d", got)
	}

	var w workerView
	if got := e.get(t, a, "/api/v1/workers/"+id, &w); got != http.StatusOK || w.View.Tab != nil || w.View.Panel != nil {
		t.Fatalf("new worker's view = %d %+v, want both null", got, w.View)
	}
	if got := e.putView(t, a, id, map[string]any{"tab": "ro-ab2c", "panel": "activity"}, nil); got != http.StatusNoContent {
		t.Fatalf("PUT view = %d, want 204", got)
	}
	var list struct {
		Workers []workerView `json:"workers"`
	}
	if got := e.get(t, a, "/api/v1/workers", &list); got != http.StatusOK || len(list.Workers) != 1 ||
		list.Workers[0].View.Tab == nil || *list.Workers[0].View.Tab != "ro-ab2c" ||
		list.Workers[0].View.Panel == nil || *list.Workers[0].View.Panel != "activity" {
		t.Fatalf("list after PUT = %d %+v", got, list)
	}

	// A field left out or null clears it.
	if got := e.putView(t, a, id, map[string]any{"panel": "details"}, nil); got != http.StatusNoContent {
		t.Fatalf("PUT panel only = %d", got)
	}
	if got := e.get(t, a, "/api/v1/workers/"+id, &w); got != http.StatusOK || w.View.Tab != nil ||
		w.View.Panel == nil || *w.View.Panel != "details" {
		t.Errorf("after PUT panel only = %+v", w.View)
	}

	for name, body := range map[string]any{
		"unknown panel":  map[string]any{"panel": "files"},
		"tab with space": map[string]any{"tab": "ro main"},
		"long tab":       map[string]any{"tab": strings.Repeat("a", 65)},
		"tab not string": map[string]any{"tab": 5},
	} {
		var p map[string]any
		if got := e.putView(t, a, id, body, &p); got != http.StatusBadRequest || p["title"] != "Bad Request" {
			t.Errorf("%s = %d %v, want a 400 problem", name, got, p)
		}
	}
	if got := e.putView(t, b, id, map[string]any{"panel": "sessions"}, nil); got != http.StatusNotFound {
		t.Errorf("B setting A's view = %d, want 404", got)
	}
	if got := e.putView(t, a, ids.New(ids.Worker), map[string]any{"panel": "sessions"}, nil); got != http.StatusNotFound {
		t.Errorf("unknown worker = %d, want 404", got)
	}
	if got := send(t, http.DefaultClient, "PUT", e.srv.URL+"/api/v1/workers/"+id+"/view", e.srv.URL,
		map[string]any{"panel": "sessions"}, nil).StatusCode; got != http.StatusUnauthorized {
		t.Errorf("signed out = %d, want 401", got)
	}

	// A preference, not history: nothing in the ledger.
	evts, err := e.st.ListEventsUnscoped(context.Background(), events.SubjectWorker, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evts {
		if strings.Contains(string(ev.Type), "view") {
			t.Errorf("the view was recorded: %v", ev.Type)
		}
	}
}

func TestATabCanBeRenamed(t *testing.T) {
	e := newEnv(t, envOptions{terminals: true})
	a := e.signIn(t)
	b, _ := e.addAccount(t, "second@example.com")
	id := ids.New(ids.Worker)
	if got := e.join(t, e.newCode(t, a).Code, id, nil); got != http.StatusOK {
		t.Fatalf("join = %d", got)
	}
	ts, err := e.terms.Ensure(context.Background(), id, "ro-main", "codex", "/home/u/website")
	if err != nil {
		t.Fatal(err)
	}

	var s map[string]any
	if got := e.renameSession(t, a, ts.ID, map[string]any{"title": "  Auth refactor "}, &s); got != http.StatusOK ||
		s["title"] != "Auth refactor" || s["id"] != ts.ID || s["slot"] != "main" {
		t.Fatalf("rename = %d %v", got, s)
	}
	var list struct {
		Sessions []map[string]any `json:"sessions"`
	}
	if got := e.get(t, a, "/api/v1/workers/"+id+"/sessions", &list); got != http.StatusOK ||
		len(list.Sessions) != 1 || list.Sessions[0]["title"] != "Auth refactor" {
		t.Fatalf("sessions = %d %v", got, list)
	}

	// 60 characters fit, even fully escaped; 61 do not.
	long := strings.Repeat(`🚀`, 60)
	if got := send(t, http.DefaultClient, "PATCH", e.srv.URL+"/api/v1/sessions/"+ts.ID, e.srv.URL,
		json.RawMessage(`{"title":"`+long+`"}`), &s, "Cookie", "ro_session="+a).StatusCode; got != http.StatusOK {
		t.Errorf("60 escaped characters = %d, want 200", got)
	}
	for name, body := range map[string]any{
		"61 characters": map[string]any{"title": strings.Repeat("x", 61)},
		"control":       map[string]any{"title": "a\u001bb"},
		"newline":       map[string]any{"title": "a\nb"},
		"not a string":  map[string]any{"title": 5},
		"no title":      map[string]any{"name": "x"},
		"not an object": []string{"x"},
	} {
		var p map[string]any
		if got := e.renameSession(t, a, ts.ID, body, &p); got != http.StatusBadRequest || p["title"] != "Bad Request" {
			t.Errorf("%s = %d %v, want a 400 problem", name, got, p)
		}
	}
	if got := e.renameSession(t, b, ts.ID, map[string]any{"title": "mine"}, nil); got != http.StatusNotFound {
		t.Errorf("B renaming A's tab = %d, want 404", got)
	}
	if got := e.renameSession(t, a, ids.New(ids.TerminalSession), map[string]any{"title": "x"}, nil); got != http.StatusNotFound {
		t.Errorf("unknown session = %d, want 404", got)
	}

	// null clears it: the session's title is null again.
	if got := e.renameSession(t, a, ts.ID, map[string]any{"title": nil}, &s); got != http.StatusOK || s["title"] != nil {
		t.Errorf("clear = %d %v, want title null", got, s)
	}
}
