package files_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/accounts"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/files"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
)

// serve runs one request through the routes as account, while answer plays
// the worker: it gets the request the control plane sent, and replies.
func serve(t *testing.T, account, target string, answer func(svc *files.Service, req *workerv1.FilesRequest)) *httptest.ResponseRecorder {
	t.Helper()
	svc, conns := newService(t, 0)
	e := files.NewEndpoints(svc, quiet)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/workers/{id}/files", e.ListDirectory)
	mux.HandleFunc("GET /api/v1/workers/{id}/files/content", e.ReadFile)

	r := httptest.NewRequest(http.MethodGet, target, nil)
	r = r.WithContext(accounts.WithAccount(r.Context(), accounts.Account{ID: account}))
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		mux.ServeHTTP(w, r)
	}()
	if answer != nil {
		select {
		case req := <-conns.sent:
			answer(svc, req)
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("the route sent the worker nothing")
		}
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the route never answered")
	}
	return w
}

func listPath(p string) string {
	return "/api/v1/workers/" + workerID + "/files?path=" + url.QueryEscape(p)
}

func contentPath(p string, sensitive bool) string {
	s := "/api/v1/workers/" + workerID + "/files/content?path=" + url.QueryEscape(p)
	if sensitive {
		s += "&allow_sensitive=1"
	}
	return s
}

func TestListingJSON(t *testing.T) {
	w := serve(t, owner, listPath(""), func(svc *files.Service, req *workerv1.FilesRequest) {
		svc.FromWorker(context.Background(), testConn, workerID, listing(req.GetRequestId(), true, &workerv1.DirectoryListing{
			Path: "/home/ro-agent", Root: "/home/ro-agent",
			Entries: []*workerv1.DirectoryListing_Entry{
				{Name: "projects", Kind: workerv1.DirectoryListing_KIND_DIRECTORY, Size: 4096},
				{Name: ".env", Kind: workerv1.DirectoryListing_KIND_FILE, Size: 120, Sensitive: true, ModifiedUnixMs: 1761350400000, Git: workerv1.DirectoryListing_GIT_STATE_UNTRACKED},
				{Name: "caf\uFFFD", Kind: workerv1.DirectoryListing_KIND_FILE, Size: 3, InvalidName: true},
			},
		}))
	})
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["parent"] != nil || got["git"] != nil || got["root"] != "/home/ro-agent" || got["truncated"] != false {
		t.Fatalf("listing = %v; want a null parent at the top, null git, the root", got)
	}
	entries := got["entries"].([]any)
	dir, env := entries[0].(map[string]any), entries[1].(map[string]any)
	if dir["path"] != "/home/ro-agent/projects" || dir["kind"] != "directory" || dir["size"] != nil || dir["git"] != nil || dir["modified_at"] != nil {
		t.Fatalf("folder entry = %v", dir)
	}
	if env["size"] != float64(120) || env["git"] != "untracked" || env["sensitive"] != true || env["modified_at"] != "2025-10-25T00:00:00Z" {
		t.Fatalf("file entry = %v", env)
	}
	if env["path"] != "/home/ro-agent/.env" || env["invalid_name"] != false {
		t.Fatalf("file entry = %v", env)
	}
	if bad := entries[2].(map[string]any); bad["path"] != nil || bad["invalid_name"] != true || bad["name"] != "caf\uFFFD" {
		t.Fatalf("entry with a name that is not UTF-8 = %v; want a null path", bad)
	}
}

func TestContentJSON(t *testing.T) {
	t.Run("text, with invalid UTF-8 replaced", func(t *testing.T) {
		data := []byte("caf\xe9\n")
		w := serve(t, owner, contentPath("/home/ro-agent/a.txt", false), func(svc *files.Service, req *workerv1.FilesRequest) {
			svc.FromWorker(context.Background(), testConn, workerID, content(req.GetRequestId(), true, &workerv1.FileContent{
				Path: "/home/ro-agent/a.txt", Size: 5, Data: data, Sha256: sum(data),
			}))
		})
		if w.Code != http.StatusOK {
			t.Fatalf("status %d: %s", w.Code, w.Body)
		}
		var got map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got["text"] != "caf�\n" || got["binary"] != false || got["sha256"] != sum(data) {
			t.Fatalf("content = %v", got)
		}
	})
	t.Run("binary", func(t *testing.T) {
		w := serve(t, owner, contentPath("/home/ro-agent/a.bin", false), func(svc *files.Service, req *workerv1.FilesRequest) {
			svc.FromWorker(context.Background(), testConn, workerID, content(req.GetRequestId(), true, &workerv1.FileContent{
				Path: "/home/ro-agent/a.bin", Size: 3, Binary: true, Sha256: sum(nil),
			}))
		})
		var got map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if w.Code != http.StatusOK || got["text"] != nil || got["binary"] != true {
			t.Fatalf("status %d, content %v; want binary with null text", w.Code, got)
		}
	})
	t.Run("allow_sensitive reaches the worker", func(t *testing.T) {
		var sent bool
		serve(t, owner, contentPath("/home/ro-agent/.env", true), func(svc *files.Service, req *workerv1.FilesRequest) {
			sent = req.GetRead().GetAllowSensitive()
			svc.FromWorker(context.Background(), testConn, workerID, refusal(req.GetRequestId(), workerv1.FilesError_CODE_FAILED, ""))
		})
		if !sent {
			t.Fatal("allow_sensitive=1 was not passed on")
		}
	})
}

// has_upstream tells "in sync" from "no upstream": ahead and behind are 0 in
// both, and only an upstream gives them meaning.
func TestGitInfoJSON(t *testing.T) {
	for _, tc := range []struct {
		name string
		git  *workerv1.GitInfo
		want map[string]any
	}{
		{
			name: "tracking an upstream",
			git:  &workerv1.GitInfo{RepoRoot: "/home/ro-agent/web", Branch: "main", Head: "9bbc7d8", Ahead: 2, Behind: 1, HasUpstream: true},
			want: map[string]any{"repo_root": "/home/ro-agent/web", "branch": "main", "head": "9bbc7d8", "ahead": float64(2), "behind": float64(1), "has_upstream": true, "unavailable": false},
		},
		{
			name: "no upstream",
			git:  &workerv1.GitInfo{RepoRoot: "/home/ro-agent/web", Branch: "wip", Head: "abc1234"},
			want: map[string]any{"repo_root": "/home/ro-agent/web", "branch": "wip", "head": "abc1234", "ahead": float64(0), "behind": float64(0), "has_upstream": false, "unavailable": false},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := serve(t, owner, listPath("/home/ro-agent/web"), func(svc *files.Service, req *workerv1.FilesRequest) {
				svc.FromWorker(context.Background(), testConn, workerID, listing(req.GetRequestId(), true, &workerv1.DirectoryListing{
					Path: "/home/ro-agent/web", Root: "/home/ro-agent", Parent: "/home/ro-agent", Git: tc.git,
				}))
			})
			if w.Code != http.StatusOK {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
			var got struct {
				Git map[string]any `json:"git"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Git, tc.want) {
				t.Fatalf("git = %v, want %v", got.Git, tc.want)
			}
		})
	}
}

func TestRouteErrors(t *testing.T) {
	refuse := func(code workerv1.FilesError_Code) func(*files.Service, *workerv1.FilesRequest) {
		return func(svc *files.Service, req *workerv1.FilesRequest) {
			svc.FromWorker(context.Background(), testConn, workerID, refusal(req.GetRequestId(), code, ""))
		}
	}
	for _, tc := range []struct {
		name    string
		account string
		target  string
		answer  func(*files.Service, *workerv1.FilesRequest)
		status  int
		code    string
	}{
		{"another account", "acct_other", listPath(""), nil, http.StatusNotFound, "not_found"},
		{"missing path", owner, listPath("/home/ro-agent/gone"), refuse(workerv1.FilesError_CODE_NOT_FOUND), http.StatusNotFound, "not_found"},
		{"invalid path", owner, listPath("projects"), nil, http.StatusUnprocessableEntity, "invalid_path"},
		{"path not UTF-8", owner, "/api/v1/workers/" + workerID + "/files?path=%2Fsrv%2F%FF", nil, http.StatusUnprocessableEntity, "invalid_path"},
		{"file path not UTF-8", owner, "/api/v1/workers/" + workerID + "/files/content?path=%2Fsrv%2F%FF", nil, http.StatusUnprocessableEntity, "invalid_path"},
		{"outside the root", owner, listPath("/etc"), refuse(workerv1.FilesError_CODE_OUTSIDE_ROOT), http.StatusUnprocessableEntity, "outside_root"},
		{"not a folder", owner, listPath("/home/ro-agent/a.txt"), refuse(workerv1.FilesError_CODE_NOT_A_DIRECTORY), http.StatusUnprocessableEntity, "not_a_directory"},
		{"not a file", owner, contentPath("/home/ro-agent", false), refuse(workerv1.FilesError_CODE_NOT_A_FILE), http.StatusUnprocessableEntity, "not_a_file"},
		{"name not UTF-8", owner, contentPath("/home/ro-agent/link", false), refuse(workerv1.FilesError_CODE_INVALID_NAME), http.StatusUnprocessableEntity, "invalid_name"},
		{"unreadable", owner, contentPath("/home/ro-agent/secret", false), refuse(workerv1.FilesError_CODE_PERMISSION_DENIED), http.StatusForbidden, "permission_denied"},
		{"sensitive", owner, contentPath("/home/ro-agent/.env", false), refuse(workerv1.FilesError_CODE_SENSITIVE), http.StatusConflict, "confirm_sensitive"},
		{"worker busy", owner, listPath(""), refuse(workerv1.FilesError_CODE_BUSY), http.StatusConflict, "busy"},
		{"worker stuck", owner, listPath(""), refuse(workerv1.FilesError_CODE_STUCK), http.StatusServiceUnavailable, "files_stuck"},
		{"file read stuck", owner, contentPath("/home/ro-agent/a.txt", false), refuse(workerv1.FilesError_CODE_STUCK), http.StatusServiceUnavailable, "files_stuck"},
		{"C1 control character", owner, listPath("/srv/a\u0085b"), nil, http.StatusUnprocessableEntity, "invalid_path"},
		// A query Go cannot parse loses the pair: never the projects root.
		{"semicolon in the query", owner, "/api/v1/workers/" + workerID + "/files?path=/srv/a;b", nil, http.StatusUnprocessableEntity, "invalid_path"},
		{"bad escape in the query", owner, "/api/v1/workers/" + workerID + "/files?path=%ZZ", nil, http.StatusUnprocessableEntity, "invalid_path"},
		{"bad escape in another pair", owner, "/api/v1/workers/" + workerID + "/files?x=%ZZ&path=/srv", nil, http.StatusUnprocessableEntity, "invalid_path"},
		{"file query with a semicolon", owner, "/api/v1/workers/" + workerID + "/files/content?path=/srv/a;b", nil, http.StatusUnprocessableEntity, "invalid_path"},
		{"file query with a bad escape", owner, "/api/v1/workers/" + workerID + "/files/content?path=/srv/a&allow_sensitive=%ZZ", nil, http.StatusUnprocessableEntity, "invalid_path"},
		{"worker failed", owner, listPath(""), refuse(workerv1.FilesError_CODE_FAILED), http.StatusBadGateway, "worker_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := serve(t, tc.account, tc.target, tc.answer)
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", w.Code, tc.status, w.Body)
			}
			var p struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || p.Code != tc.code {
				t.Fatalf("problem = %s, want code %q", w.Body, tc.code)
			}
			if got := w.Header().Get("Content-Type"); got != "application/problem+json" {
				t.Fatalf("Content-Type = %q", got)
			}
		})
	}
}

func TestRouteErrorsForTheConnection(t *testing.T) {
	for _, tc := range []struct {
		name   string
		prep   func(*fakeConns)
		status int
		code   string
	}{
		{"offline", func(c *fakeConns) { c.connected = false }, http.StatusConflict, "worker_offline"},
		{"not supported", func(c *fakeConns) { c.supported = false }, http.StatusConflict, "not_supported"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, conns := newService(t, 0)
			tc.prep(conns)
			e := files.NewEndpoints(svc, quiet)
			r := httptest.NewRequest(http.MethodGet, listPath(""), nil)
			r.SetPathValue("id", workerID)
			r = r.WithContext(accounts.WithAccount(r.Context(), accounts.Account{ID: owner}))
			w := httptest.NewRecorder()
			e.ListDirectory(w, r)
			var p struct {
				Code string `json:"code"`
			}
			_ = json.Unmarshal(w.Body.Bytes(), &p)
			if w.Code != tc.status || p.Code != tc.code {
				t.Fatalf("status %d code %q, want %d %q", w.Code, p.Code, tc.status, tc.code)
			}
		})
	}
	t.Run("timeout", func(t *testing.T) {
		conns := newFakeConns()
		svc := files.New(ownedBy(owner), conns, 20*time.Millisecond, quiet)
		e := files.NewEndpoints(svc, quiet)
		r := httptest.NewRequest(http.MethodGet, listPath(""), nil)
		r.SetPathValue("id", workerID)
		r = r.WithContext(accounts.WithAccount(r.Context(), accounts.Account{ID: owner}))
		w := httptest.NewRecorder()
		e.ListDirectory(w, r)
		if w.Code != http.StatusGatewayTimeout {
			t.Fatalf("status %d, want 504: %s", w.Code, w.Body)
		}
	})
}

// A malformed answer reaches the owner as 502 worker_error, whatever the
// route.
func TestRouteMalformedAnswers(t *testing.T) {
	refuse := func(code workerv1.FilesError_Code) func(*files.Service, *workerv1.FilesRequest) {
		return func(svc *files.Service, req *workerv1.FilesRequest) {
			svc.FromWorker(context.Background(), testConn, workerID, refusal(req.GetRequestId(), code, ""))
		}
	}
	for _, tc := range []struct {
		name   string
		target string
		answer func(*files.Service, *workerv1.FilesRequest)
	}{
		{"a gap in a listing's parts", listPath(""), func(svc *files.Service, req *workerv1.FilesRequest) {
			svc.FromWorker(context.Background(), testConn, workerID, listing(req.GetRequestId(), false, &workerv1.DirectoryListing{Path: "/home/ro-agent"}))
			svc.FromWorker(context.Background(), testConn, workerID, part(listing(req.GetRequestId(), true, &workerv1.DirectoryListing{}), 2))
		}},
		{"a gap in a file's parts", contentPath("/home/ro-agent/a.txt", false), func(svc *files.Service, req *workerv1.FilesRequest) {
			svc.FromWorker(context.Background(), testConn, workerID, content(req.GetRequestId(), false, &workerv1.FileContent{Path: "/home/ro-agent/a.txt", Data: []byte("a")}))
			svc.FromWorker(context.Background(), testConn, workerID, part(content(req.GetRequestId(), true, &workerv1.FileContent{Data: []byte("c"), Sha256: sum([]byte("ac"))}), 2))
		}},
		{"a sha256 mismatch", contentPath("/home/ro-agent/a.txt", false), func(svc *files.Service, req *workerv1.FilesRequest) {
			svc.FromWorker(context.Background(), testConn, workerID, content(req.GetRequestId(), true, &workerv1.FileContent{
				Path: "/home/ro-agent/a.txt", Data: []byte("hello"), Sha256: sum([]byte("hellO")),
			}))
		}},
		{"a binary file's checksum that is no hash", contentPath("/home/ro-agent/a.bin", false), func(svc *files.Service, req *workerv1.FilesRequest) {
			svc.FromWorker(context.Background(), testConn, workerID, content(req.GetRequestId(), true, &workerv1.FileContent{
				Path: "/home/ro-agent/a.bin", Binary: true, Sha256: "not-a-hash",
			}))
		}},
		{"an unknown error code", listPath(""), refuse(workerv1.FilesError_Code(99))},
		{"an unknown error code for a file", contentPath("/home/ro-agent/a.txt", false), refuse(workerv1.FilesError_Code(99))},
		{"CODE_UNSPECIFIED", listPath(""), refuse(workerv1.FilesError_CODE_UNSPECIFIED)},
		{"too many parts", listPath(""), func(svc *files.Service, req *workerv1.FilesRequest) {
			svc.FromWorker(context.Background(), testConn, workerID, listing(req.GetRequestId(), false, &workerv1.DirectoryListing{Path: "/home/ro-agent"}))
			for i := uint32(1); i <= files.MaxListingParts; i++ {
				svc.FromWorker(context.Background(), testConn, workerID, part(listing(req.GetRequestId(), i == files.MaxListingParts, &workerv1.DirectoryListing{}), i))
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := serve(t, owner, tc.target, tc.answer)
			var p struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || w.Code != http.StatusBadGateway || p.Code != "worker_error" {
				t.Fatalf("status %d, %s; want 502 worker_error", w.Code, w.Body)
			}
		})
	}
}

// A reply is matched by the connection its request went on: one with the
// request's id from another connection is dropped, and the call still takes
// the answer from its own.
func TestRouteDropsAReplyFromAnotherConnection(t *testing.T) {
	const otherConn gateway.ConnID = testConn + 1
	t.Run("listing", func(t *testing.T) {
		w := serve(t, owner, listPath(""), func(svc *files.Service, req *workerv1.FilesRequest) {
			svc.FromWorker(context.Background(), otherConn, workerID, listing(req.GetRequestId(), true, &workerv1.DirectoryListing{Path: "/from/another/connection", Root: "/"}))
			svc.FromWorker(context.Background(), testConn, workerID, listing(req.GetRequestId(), true, &workerv1.DirectoryListing{Path: "/home/ro-agent", Root: "/home/ro-agent"}))
		})
		var got map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK || got["path"] != "/home/ro-agent" {
			t.Fatalf("status %d, %s; want 200 with the call's own connection's listing", w.Code, w.Body)
		}
	})
	t.Run("file", func(t *testing.T) {
		w := serve(t, owner, contentPath("/home/ro-agent/a.txt", false), func(svc *files.Service, req *workerv1.FilesRequest) {
			svc.FromWorker(context.Background(), otherConn, workerID, refusal(req.GetRequestId(), workerv1.FilesError_CODE_PERMISSION_DENIED, ""))
			svc.FromWorker(context.Background(), testConn, workerID, content(req.GetRequestId(), true, &workerv1.FileContent{
				Path: "/home/ro-agent/a.txt", Data: []byte("ok"), Sha256: sum([]byte("ok")),
			}))
		})
		var got map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK || got["text"] != "ok" {
			t.Fatalf("status %d, %s; want 200 with the call's own connection's content", w.Code, w.Body)
		}
	})
	t.Run("only from another connection", func(t *testing.T) {
		conns := newFakeConns()
		short := files.New(ownedBy(owner), conns, 200*time.Millisecond, quiet)
		e := files.NewEndpoints(short, quiet)
		r := httptest.NewRequest(http.MethodGet, listPath(""), nil)
		r.SetPathValue("id", workerID)
		r = r.WithContext(accounts.WithAccount(r.Context(), accounts.Account{ID: owner}))
		w := httptest.NewRecorder()
		go func() {
			select {
			case req := <-conns.sent:
				short.FromWorker(context.Background(), otherConn, workerID, listing(req.GetRequestId(), true, &workerv1.DirectoryListing{Path: "/from/another/connection"}))
			case <-time.After(5 * time.Second):
			}
		}()
		e.ListDirectory(w, r)
		if w.Code != http.StatusGatewayTimeout {
			t.Fatalf("status %d, %s; want 504: a reply from another connection never answers", w.Code, w.Body)
		}
	})
}
