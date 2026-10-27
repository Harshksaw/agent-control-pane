package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
)

// fileBrowserField reads GET /api/v1/workers/{id}'s file_browser: present
// says whether the key is there at all.
func fileBrowserField(t *testing.T, e *env, token, id string) (value any, present bool) {
	t.Helper()
	var w map[string]any
	if code := e.get(t, token, "/api/v1/workers/"+id, &w); code != http.StatusOK {
		t.Fatalf("GET worker = %d", code)
	}
	value, present = w["file_browser"]
	return value, present
}

func TestWorkerSaysWhetherItServesTheFileBrowser(t *testing.T) {
	e := newEnv(t, envOptions{files: true})
	token := e.signIn(t)
	browsing, plain := e.openWorker(t, e.ownerID), e.openWorker(t, e.ownerID)

	if v, ok := fileBrowserField(t, e, token, browsing); !ok || v != nil {
		t.Fatalf("offline: file_browser = %v (present %v), want null", v, ok)
	}
	o, _ := gateway.NewTestFilesOutbound(8)
	unregisterBrowsing := e.reg.Register(browsing, o)
	t.Cleanup(func() { unregisterBrowsing(nil) })
	if v, _ := fileBrowserField(t, e, token, browsing); v != true {
		t.Fatalf("online with the feature: file_browser = %v, want true", v)
	}
	po, _ := gateway.NewTestOutbound(8)
	unregisterPlain := e.reg.Register(plain, po)
	t.Cleanup(func() { unregisterPlain(nil) })
	if v, _ := fileBrowserField(t, e, token, plain); v != false {
		t.Fatalf("online without the feature: file_browser = %v, want false", v)
	}

	var list struct {
		Workers []map[string]any `json:"workers"`
	}
	e.get(t, token, "/api/v1/workers", &list)
	for _, w := range list.Workers {
		if _, ok := w["file_browser"]; ok {
			t.Fatalf("the workers list carries file_browser: %v", w)
		}
	}

	without := newEnv(t, envOptions{})
	tok := without.signIn(t)
	if _, ok := fileBrowserField(t, without, tok, without.openWorker(t, without.ownerID)); ok {
		t.Fatal("file_browser present without the file browser routes")
	}
}

func TestFileRoutesNeedTheOwnersSession(t *testing.T) {
	e := newEnv(t, envOptions{files: true})
	token := e.signIn(t)
	id := e.openWorker(t, e.ownerID)
	other, _ := e.addAccount(t, "other@example.com")
	for _, path := range []string{"/api/v1/workers/" + id + "/files", "/api/v1/workers/" + id + "/files/content?path=/srv/a"} {
		if code := e.get(t, "", path, nil); code != http.StatusUnauthorized {
			t.Errorf("%s without a session = %d, want 401", path, code)
		}
		if code := e.get(t, other, path, nil); code != http.StatusNotFound {
			t.Errorf("%s as another account = %d, want 404", path, code)
		}
		var p map[string]any
		if code := e.get(t, token, path, &p); code != http.StatusConflict || p["code"] != "worker_offline" {
			t.Errorf("%s while offline = %d %v, want 409 worker_offline", path, code, p)
		}
	}
	plain := newEnv(t, envOptions{})
	tok := plain.signIn(t)
	if code := plain.get(t, tok, "/api/v1/workers/"+plain.openWorker(t, plain.ownerID)+"/files", nil); code != http.StatusNotFound {
		t.Errorf("without the file browser routes = %d, want 404", code)
	}
}

func TestListFilesThroughTheWorkersConnection(t *testing.T) {
	e := newEnv(t, envOptions{files: true})
	token := e.signIn(t)
	id := e.openWorker(t, e.ownerID)
	o, sent := gateway.NewTestFilesOutbound(8)
	unregisterId := e.reg.Register(id, o)
	t.Cleanup(func() { unregisterId(nil) })

	go func() {
		select {
		case msg := <-sent:
			req := msg.GetFilesRequest()
			e.files.FromWorker(context.Background(), o.ID(), id, &workerv1.FilesReply{
				RequestId: req.GetRequestId(), Last: true,
				Body: &workerv1.FilesReply_Listing{Listing: &workerv1.DirectoryListing{
					Path: "/home/ro-agent/projects", Root: "/home/ro-agent", Parent: "/home/ro-agent",
					Entries: []*workerv1.DirectoryListing_Entry{{Name: "web", Kind: workerv1.DirectoryListing_KIND_DIRECTORY}},
				}},
			})
		case <-time.After(5 * time.Second):
		}
	}()
	var l map[string]any
	if code := e.get(t, token, "/api/v1/workers/"+id+"/files?path=~/projects", &l); code != http.StatusOK {
		t.Fatalf("list = %d %v", code, l)
	}
	raw, _ := json.Marshal(l["entries"])
	if l["path"] != "/home/ro-agent/projects" || l["parent"] != "/home/ro-agent" ||
		string(raw) != `[{"changed_inside":false,"git":null,"ignored":false,"invalid_name":false,"kind":"directory","modified_at":null,"name":"web","outside_root":false,"path":"/home/ro-agent/projects/web","sensitive":false,"size":null}]` {
		t.Fatalf("listing = %v", l)
	}
}

// A request is answered only on the connection it went on. The worker
// reconnecting replaces that connection: a reply on the newer one is
// dropped, and the old one ending answers 409 worker_offline.
func TestAReplyOnTheWorkersNewerConnectionIsDropped(t *testing.T) {
	e := newEnv(t, envOptions{files: true})
	token := e.signIn(t)
	id := e.openWorker(t, e.ownerID)
	first, sent := gateway.NewTestFilesOutbound(8)
	unregisterFirst := e.reg.Register(id, first)

	ended := make(chan struct{})
	go func() {
		defer close(ended)
		var req *workerv1.FilesRequest
		select {
		case msg := <-sent:
			req = msg.GetFilesRequest()
		case <-time.After(5 * time.Second):
			return
		}
		second, _ := gateway.NewTestFilesOutbound(8)
		unregisterSecond := e.reg.Register(id, second)
		defer unregisterSecond(nil)
		e.files.FromWorker(context.Background(), second.ID(), id, &workerv1.FilesReply{
			RequestId: req.GetRequestId(), Last: true,
			Body: &workerv1.FilesReply_Listing{Listing: &workerv1.DirectoryListing{Path: "/home/ro-agent", Root: "/home/ro-agent"}},
		})
		// The first connection ends as the gateway ends a superseded one.
		unregisterFirst(nil)
		e.files.ConnGone(context.Background(), first.ID())
	}()
	var p map[string]any
	code := e.get(t, token, "/api/v1/workers/"+id+"/files", &p)
	<-ended
	if code != http.StatusConflict || p["code"] != "worker_offline" {
		t.Fatalf("list = %d %v, want 409 worker_offline: the reply on the newer connection must not answer", code, p)
	}
}
