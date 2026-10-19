package api_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

type workerTagsNotes struct {
	Name  *string  `json:"name"`
	Tags  []string `json:"tags"`
	Notes *string  `json:"notes"`
}

func TestTagsAndNotesFromTheDashboard(t *testing.T) {
	e := newEnv(t, envOptions{})
	a := e.signIn(t)
	id := ids.New(ids.Worker)
	if got := e.join(t, e.newCode(t, a).Code, id, nil); got != http.StatusOK {
		t.Fatalf("join = %d", got)
	}

	// A new worker has an empty tag list, never null, and no notes.
	var w workerTagsNotes
	if got := e.get(t, a, "/api/v1/workers/"+id, &w); got != http.StatusOK {
		t.Fatalf("GET = %d", got)
	}
	if w.Tags == nil || len(w.Tags) != 0 || w.Notes != nil {
		t.Fatalf("joined worker = %+v, want tags [] and notes null", w)
	}
	name := w.Name

	body := map[string]any{"tags": []string{"Acme API", "gpu"}, "notes": "Runs the Acme agent.\nRepo in ~/src/acme."}
	if got := e.patchWorker(t, a, id, body, &w); got != http.StatusOK {
		t.Fatalf("set = %d", got)
	}
	if !slices.Equal(w.Tags, []string{"acme-api", "gpu"}) || w.Notes == nil || *w.Notes != "Runs the Acme agent.\nRepo in ~/src/acme." {
		t.Errorf("after set = %+v", w)
	}
	if w.Name == nil || name == nil || *w.Name != *name {
		t.Errorf("the name changed: %v, was %v", w.Name, name)
	}

	// Notes of the longest size, every character escaped, fit in a body.
	long := strings.Repeat(`🚀`, 4000) // 🚀 as a surrogate pair
	if got := send(t, http.DefaultClient, "PATCH", e.srv.URL+"/api/v1/workers/"+id, e.srv.URL,
		json.RawMessage(`{"notes":"`+long+`"}`), &w, "Cookie", "ro_session="+a).StatusCode; got != http.StatusOK {
		t.Errorf("4000 escaped characters of notes = %d, want 200", got)
	}

	// null clears both, like [] and "".
	if got := e.patchWorker(t, a, id, map[string]any{"tags": nil, "notes": nil}, &w); got != http.StatusOK {
		t.Fatalf("clear = %d", got)
	}
	if w.Tags == nil || len(w.Tags) != 0 || w.Notes != nil {
		t.Errorf("after clearing = %+v, want tags [] and notes null", w)
	}

	var list struct {
		Workers []workerTagsNotes `json:"workers"`
	}
	if got := e.get(t, a, "/api/v1/workers", &list); got != http.StatusOK || len(list.Workers) != 1 || list.Workers[0].Tags == nil {
		t.Errorf("list = %d %+v, want the worker with a tag list", got, list)
	}
}

func TestTagsAndNotesRefuseBadInputAndOtherAccounts(t *testing.T) {
	e := newEnv(t, envOptions{})
	a := e.signIn(t)
	b, _ := e.addAccount(t, "second@example.com")
	id := ids.New(ids.Worker)
	if got := e.join(t, e.newCode(t, a).Code, id, nil); got != http.StatusOK {
		t.Fatalf("join = %d", got)
	}
	if got := e.patchWorker(t, a, id, map[string]any{"tags": []string{"keep"}, "notes": "keep"}, nil); got != http.StatusOK {
		t.Fatalf("set = %d", got)
	}

	thirteen := make([]string, 13)
	for i := range thirteen {
		thirteen[i] = "t" + string(rune('a'+i))
	}
	for name, body := range map[string]any{
		"tags not array":    map[string]any{"tags": "gpu"},
		"tag not string":    map[string]any{"tags": []any{"gpu", 5}},
		"bad tag":           map[string]any{"tags": []string{"has!bang"}},
		"empty tag":         map[string]any{"tags": []string{""}},
		"13 tags":           map[string]any{"tags": thirteen},
		"notes not string":  map[string]any{"notes": []string{"x"}},
		"long notes":        map[string]any{"notes": strings.Repeat("a", 4001)},
		"control in notes":  map[string]any{"notes": "a\u001bb"},
		"bad tag with name": map[string]any{"name": "changed", "tags": []string{"-x"}},
	} {
		var p map[string]any
		if got := e.patchWorker(t, a, id, body, &p); got != http.StatusBadRequest || p["title"] != "Bad Request" {
			t.Errorf("%s = %d %v, want a 400 problem", name, got, p)
		}
	}

	if got := e.patchWorker(t, b, id, map[string]any{"notes": "mine now"}, nil); got != http.StatusNotFound {
		t.Errorf("B editing A's notes = %d, want 404", got)
	}

	var w workerTagsNotes
	if got := e.get(t, a, "/api/v1/workers/"+id, &w); got != http.StatusOK ||
		!slices.Equal(w.Tags, []string{"keep"}) || w.Notes == nil || *w.Notes != "keep" || (w.Name != nil && *w.Name == "changed") {
		t.Errorf("a refused update changed the worker: %d %+v", got, w)
	}
}
