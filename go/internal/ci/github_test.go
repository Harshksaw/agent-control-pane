package ci_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/ci"
)

func TestRESTClientSpeaksGitHubsAPI(t *testing.T) {
	var posted map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" || r.Header.Get("Accept") != "application/vnd.github+json" {
			http.Error(w, "bad headers", http.StatusUnauthorized)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /repos/o/r/git/ref/heads/main":
			_, _ = w.Write([]byte(`{"object":{"sha":"m1"}}`))
		case "GET /repos/o/r/pulls":
			if q := r.URL.Query(); q.Get("state") != "open" || q.Get("base") != "main" || q.Get("sort") != "updated" || q.Get("direction") != "asc" {
				http.Error(w, "bad query "+r.URL.RawQuery, http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`[{"number":5,"state":"open","updated_at":"2026-10-18T10:00:00Z","head":{"sha":"p5"}}]`))
		case "GET /repos/o/r/pulls/5":
			_, _ = w.Write([]byte(`{"number":5,"state":"closed","head":{"sha":"p5b"}}`))
		case "GET /repos/o/r/commits/m1/status":
			_, _ = w.Write([]byte(`{"state":"pending","statuses":[{"context":"Go","state":"success"},{"context":"Python","state":"pending"}]}`))
		case "POST /repos/o/r/statuses/m1":
			if err := json.NewDecoder(r.Body).Decode(&posted); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{}`))
		default:
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := &ci.RESTClient{BaseURL: srv.URL, Repo: "o/r", Token: "tok"}
	ctx := context.Background()

	if sha, err := c.MainHead(ctx); err != nil || sha != "m1" {
		t.Errorf("MainHead = %q %v", sha, err)
	}
	pulls, err := c.OpenPulls(ctx)
	if err != nil || len(pulls) != 1 || pulls[0].Number != 5 || pulls[0].HeadSHA != "p5" || pulls[0].UpdatedAt.IsZero() {
		t.Errorf("OpenPulls = %+v %v", pulls, err)
	}
	if sha, open, err := c.PullHead(ctx, 5); err != nil || sha != "p5b" || open {
		t.Errorf("PullHead = %q %v %v, want p5b, closed", sha, open, err)
	}
	st, err := c.Statuses(ctx, "m1")
	if err != nil || st["Go"] != "success" || st["Python"] != "pending" || len(st) != 2 {
		t.Errorf("Statuses = %v %v", st, err)
	}
	long := strings.Repeat("x", 200)
	if err := c.SetStatus(ctx, "m1", "Go", "failure", long); err != nil {
		t.Fatal(err)
	}
	if posted["context"] != "Go" || posted["state"] != "failure" || len([]rune(posted["description"])) != 140 ||
		!strings.HasSuffix(posted["description"], "…") {
		t.Errorf("posted %v, want the description cut to 140 characters", posted)
	}

	if _, err := c.Statuses(ctx, "unknown"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("a 404 = %v, want an error naming it", err)
	}
	bad := &ci.RESTClient{BaseURL: srv.URL, Repo: "o/r", Token: "wrong"}
	if _, err := bad.MainHead(ctx); err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("a bad token = %v, want a 401 error", err)
	}
}
