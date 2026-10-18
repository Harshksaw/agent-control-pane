package api_test

import (
	"net/http"
	"regexp"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

type workerAppearance struct {
	DisplayName string  `json:"display_name"`
	HostName    string  `json:"host_name"`
	Name        *string `json:"name"`
	Icon        *struct {
		Glyph string `json:"glyph"`
		Color string `json:"color"`
	} `json:"icon"`
}

func (e *env) patchWorker(t *testing.T, token, workerID string, body any, into any) int {
	t.Helper()
	return send(t, http.DefaultClient, "PATCH", e.srv.URL+"/api/v1/workers/"+workerID, e.srv.URL, body, into,
		"Cookie", "ro_session="+token).StatusCode
}

func TestRenameAndIconFromTheDashboard(t *testing.T) {
	e := newEnv(t, envOptions{})
	a := e.signIn(t)
	id := ids.New(ids.Worker)
	if got := e.join(t, e.newCode(t, a).Code, id, nil); got != http.StatusOK {
		t.Fatalf("join = %d", got)
	}

	// A new worker shows a random name; the host name is kept beside it.
	var w workerAppearance
	if got := e.get(t, a, "/api/v1/workers/"+id, &w); got != http.StatusOK {
		t.Fatalf("GET = %d", got)
	}
	if w.Name == nil || !regexp.MustCompile(`^[a-z]+-[a-z]+$`).MatchString(*w.Name) || w.DisplayName != *w.Name ||
		w.HostName != "build box" || w.Icon == nil {
		t.Fatalf("joined worker = %+v, want a random name shown, the host name kept, and an icon", w)
	}
	icon := *w.Icon

	// Rename only: the icon is left as it was.
	if got := e.patchWorker(t, a, id, map[string]any{"name": "  build-box "}, &w); got != http.StatusOK {
		t.Fatalf("rename = %d", got)
	}
	if w.Name == nil || *w.Name != "build-box" || w.DisplayName != "build-box" || w.Icon == nil || *w.Icon != icon {
		t.Errorf("after rename = %+v", w)
	}

	// Icon only, then null clears the name: the host name is shown again.
	if got := e.patchWorker(t, a, id, map[string]any{"icon": map[string]string{"glyph": "rocket", "color": "violet"}}, &w); got != http.StatusOK {
		t.Fatalf("icon = %d", got)
	}
	if w.Icon == nil || w.Icon.Glyph != "rocket" || w.Icon.Color != "violet" || w.DisplayName != "build-box" {
		t.Errorf("after icon = %+v", w)
	}
	if got := e.patchWorker(t, a, id, map[string]any{"name": nil, "icon": nil}, &w); got != http.StatusOK {
		t.Fatalf("clear = %d", got)
	}
	if w.Name != nil || w.Icon != nil || w.DisplayName != "build box" {
		t.Errorf("after clearing = %+v, want no name or icon and the host name shown", w)
	}

	// The list carries the same fields.
	var list struct {
		Workers []workerAppearance `json:"workers"`
	}
	if got := e.get(t, a, "/api/v1/workers", &list); got != http.StatusOK || len(list.Workers) != 1 || list.Workers[0].HostName != "build box" {
		t.Errorf("list = %d %+v", got, list)
	}
}

func TestRenameRefusesBadInputAndOtherAccounts(t *testing.T) {
	e := newEnv(t, envOptions{})
	a := e.signIn(t)
	b, _ := e.addAccount(t, "second@example.com")
	id := ids.New(ids.Worker)
	if got := e.join(t, e.newCode(t, a).Code, id, nil); got != http.StatusOK {
		t.Fatalf("join = %d", got)
	}

	for name, body := range map[string]any{
		"empty name":      map[string]any{"name": ""},
		"blank name":      map[string]any{"name": "   "},
		"name not string": map[string]any{"name": 5},
		"long name":       map[string]any{"name": "a123456789a123456789a123456789a123456789a123456789a123456789abcde"},
		"control in name": map[string]any{"name": "a\u0007b"},
		"unknown glyph":   map[string]any{"icon": map[string]string{"glyph": "unicorn", "color": "red"}},
		"missing colour":  map[string]any{"icon": map[string]string{"glyph": "cat"}},
		"empty icon":      map[string]any{"icon": map[string]string{}},
		"icon not object": map[string]any{"icon": "cat:red"},
		"body not object": "rename",
	} {
		var p map[string]any
		if got := e.patchWorker(t, a, id, body, &p); got != http.StatusBadRequest || p["title"] != "Bad Request" {
			t.Errorf("%s = %d %v, want a 400 problem", name, got, p)
		}
	}

	if got := e.patchWorker(t, b, id, map[string]any{"name": "mine now"}, nil); got != http.StatusNotFound {
		t.Errorf("B renaming A's worker = %d, want 404", got)
	}
	if got := e.patchWorker(t, a, ids.New(ids.Worker), map[string]any{"name": "x"}, nil); got != http.StatusNotFound {
		t.Errorf("renaming an unknown worker = %d, want 404", got)
	}
	if got := send(t, http.DefaultClient, "PATCH", e.srv.URL+"/api/v1/workers/"+id, e.srv.URL, map[string]any{"name": "x"}, nil).StatusCode; got != http.StatusUnauthorized {
		t.Errorf("no session = %d, want 401", got)
	}
	if got := send(t, http.DefaultClient, "PATCH", e.srv.URL+"/api/v1/workers/"+id, "https://evil.example", map[string]any{"name": "x"}, nil,
		"Cookie", "ro_session="+a).StatusCode; got != http.StatusForbidden {
		t.Errorf("cross-origin = %d, want 403", got)
	}

	var w workerAppearance
	if got := e.get(t, a, "/api/v1/workers/"+id, &w); got != http.StatusOK || w.Name == nil || *w.Name == "mine now" || *w.Name == "x" {
		t.Errorf("a refused rename changed the worker: %d %+v", got, w)
	}
}
