package gateway_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store/memory"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/clock"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

// fakeFiles records every FilesHandler call.
type fakeFiles struct {
	replies chan filesFrom
	gone    chan gateway.ConnID
}

type filesFrom struct {
	conn     gateway.ConnID
	workerID string
	reply    *workerv1.FilesReply
}

func newFakeFiles() *fakeFiles {
	return &fakeFiles{replies: make(chan filesFrom, 8), gone: make(chan gateway.ConnID, 8)}
}

func (f *fakeFiles) FromWorker(_ context.Context, conn gateway.ConnID, workerID string, reply *workerv1.FilesReply) {
	f.replies <- filesFrom{conn, workerID, reply}
}

func (f *fakeFiles) ConnGone(_ context.Context, conn gateway.ConnID) { f.gone <- conn }

// sendFiles queues a file request for the worker and returns the connection
// it went on, retrying until the connection has registered: the welcome is
// sent just before that.
func sendFiles(t *testing.T, reg *gateway.Registry, workerID string) gateway.ConnID {
	t.Helper()
	var conn gateway.ConnID
	eventually(t, "the connection registers", func() bool {
		c, err := reg.SendConn(workerID, filesRequest(ids.New(ids.FilesRequest)))
		conn = c
		return err == nil
	})
	return conn
}

// startGatewayFiles is startGateway with a files handler (nil: no file
// browser) and no session handler.
func startGatewayFiles(t *testing.T, files gateway.FilesHandler) (*target, *gateway.Registry) {
	t.Helper()
	st := memory.New()
	ctx := context.Background()
	if err := st.InTx(ctx, func(tx store.Tx) error {
		return tx.CreateAccount(ctx, store.Account{ID: testAccount, Email: "test@example.com", CreatedAt: time.Now()})
	}); err != nil {
		t.Fatal(err)
	}
	svc, err := workers.NewService(st, clock.Real{},
		workers.Config{HeartbeatInterval: time.Second, SessionTimeout: 3 * time.Second}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	reg := gateway.NewRegistry()
	gw := gateway.New(svc, reg, nil, 3*time.Second, quiet)
	if files != nil {
		gw.WithFiles(files)
	}
	mux := http.NewServeMux()
	mux.Handle("GET "+gateway.Path, gw)
	srv := httptest.NewServer(mux)
	t.Cleanup(func() {
		srv.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = gw.Drain(ctx)
	})
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + gateway.Path
	return &target{url: url, svc: svc, st: st, gw: gw, secrets: map[string]string{}}, reg
}

func filesReply(id string) *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_FilesReply{FilesReply: &workerv1.FilesReply{
		RequestId: id, Last: true,
		Body: &workerv1.FilesReply_Listing{Listing: &workerv1.DirectoryListing{Path: "/home/ro-agent"}},
	}}}
}

func filesRequest(id string) *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_FilesRequest{FilesRequest: &workerv1.FilesRequest{
		RequestId: id, Kind: &workerv1.FilesRequest_List{List: &workerv1.ListDirectory{}},
	}}}
}

func TestWelcomeListsFileBrowserOnlyWithAHandler(t *testing.T) {
	t.Run("no handler", func(t *testing.T) {
		tg, _ := startGatewayFiles(t, nil)
		w := dialInstance(t, tg, ids.New(ids.Worker), "", workerws.FeatureFileBrowser)
		if f := w.welcome.GetFeatures(); slices.Contains(f, workerws.FeatureFileBrowser) {
			t.Fatalf("features = %v, want no %q", f, workerws.FeatureFileBrowser)
		}
	})
	t.Run("with handler", func(t *testing.T) {
		tg, _ := startGatewayFiles(t, newFakeFiles())
		w := dialWorker(t, tg, ids.New(ids.Worker))
		if f := w.welcome.GetFeatures(); !slices.Contains(f, workerws.FeatureFileBrowser) {
			t.Fatalf("features = %v, want %q", f, workerws.FeatureFileBrowser)
		}
	})
}

func TestFilesRepliesReachTheHandlerOnlyOnANegotiatedConnection(t *testing.T) {
	t.Run("worker without the feature", func(t *testing.T) {
		files := newFakeFiles()
		tg, _ := startGatewayFiles(t, files)
		w := dialWorker(t, tg, ids.New(ids.Worker))
		w.write(filesReply("freq_ignored"))
		// A heartbeat after it proves the reply was read and passed over.
		w.write(w.heartbeat(1))
		if ack := w.read().GetHeartbeatAck(); ack == nil {
			t.Fatal("no heartbeat ack")
		}
		select {
		case r := <-files.replies:
			t.Fatalf("handler got %v from a worker that never listed %q", r.reply, workerws.FeatureFileBrowser)
		default:
		}
	})
	t.Run("worker with the feature", func(t *testing.T) {
		files := newFakeFiles()
		tg, reg := startGatewayFiles(t, files)
		w := dialInstance(t, tg, ids.New(ids.Worker), "", workerws.FeatureFileBrowser)
		conn := sendFiles(t, reg, w.id)
		w.write(filesReply("freq_routed"))
		select {
		case r := <-files.replies:
			if r.reply.GetRequestId() != "freq_routed" || r.workerID != w.id || r.conn != conn {
				t.Fatalf("reply %v from %s on %d, want freq_routed from %s on %d", r.reply, r.workerID, r.conn, w.id, conn)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the reply never reached the handler")
		}
	})
}

func TestRegistrySendsFilesRequestsOnlyOnANegotiatedConnection(t *testing.T) {
	files := newFakeFiles()
	tg, reg := startGatewayFiles(t, files)

	plain := dialWorker(t, tg, ids.New(ids.Worker))
	if connected, supported := reg.Files(plain.id); !connected || supported {
		t.Fatalf("Files(plain) = %v, %v; want connected, not supported", connected, supported)
	}
	if err := reg.Send(plain.id, filesRequest("freq_plain")); !errors.Is(err, gateway.ErrFeatureNotNegotiated) {
		t.Fatalf("Send to a worker without the feature = %v, want ErrFeatureNotNegotiated", err)
	}

	browsing := dialInstance(t, tg, ids.New(ids.Worker), "", workerws.FeatureFileBrowser)
	if connected, supported := reg.Files(browsing.id); !connected || !supported {
		t.Fatalf("Files(browsing) = %v, %v; want connected and supported", connected, supported)
	}
	if err := reg.Send(browsing.id, filesRequest("freq_sent")); err != nil {
		t.Fatal(err)
	}
	if got := browsing.read().GetFilesRequest(); got.GetRequestId() != "freq_sent" {
		t.Fatalf("worker read %v, want the files request", got)
	}

	if connected, supported := reg.Files(ids.New(ids.Worker)); connected || supported {
		t.Fatalf("Files(unknown) = %v, %v; want neither", connected, supported)
	}
}

func TestFilesHandlerHearsTheConnectionGo(t *testing.T) {
	files := newFakeFiles()
	tg, reg := startGatewayFiles(t, files)
	w := dialInstance(t, tg, ids.New(ids.Worker), "", workerws.FeatureFileBrowser)
	conn := sendFiles(t, reg, w.id)
	_ = w.conn.CloseNow()
	select {
	case got := <-files.gone:
		if got != conn {
			t.Fatalf("ConnGone(%d), want %d", got, conn)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ConnGone never ran")
	}
}

// A request sent on a connection that a newer one replaced can never be
// answered: the handler hears that connection go too, and the newer
// connection has another id.
func TestFilesHandlerHearsASupersededConnectionGo(t *testing.T) {
	files := newFakeFiles()
	tg, reg := startGatewayFiles(t, files)
	workerID := ids.New(ids.Worker)
	first := dialInstance(t, tg, workerID, "", workerws.FeatureFileBrowser)
	old := sendFiles(t, reg, workerID)
	dialInstance(t, tg, workerID, "", workerws.FeatureFileBrowser)
	// Reading lets the gateway's close handshake with the old connection end.
	_ = first.expectClose()
	select {
	case got := <-files.gone:
		if got != old {
			t.Fatalf("ConnGone(%d), want the superseded %d", got, old)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ConnGone never ran for the superseded connection")
	}
	if fresh := sendFiles(t, reg, workerID); fresh == old {
		t.Fatalf("the newer connection has the old id %d", old)
	}
}
