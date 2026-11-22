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

// fakeUpdates records every UpdatesHandler call.
type fakeUpdates struct {
	statuses chan updatesFrom
	gone     chan gateway.ConnID
	restarts chan *workerv1.WorkerRestartReply
	readers  chan *workerv1.UsageReaderStatus
}

type updatesFrom struct {
	conn     gateway.ConnID
	workerID string
	status   *workerv1.UpdateStatus
}

func newFakeUpdates() *fakeUpdates {
	return &fakeUpdates{statuses: make(chan updatesFrom, 8), gone: make(chan gateway.ConnID, 8), restarts: make(chan *workerv1.WorkerRestartReply, 8), readers: make(chan *workerv1.UsageReaderStatus, 8)}
}

func (f *fakeUpdates) FromWorker(_ context.Context, conn gateway.ConnID, workerID string, st *workerv1.UpdateStatus) {
	f.statuses <- updatesFrom{conn, workerID, st}
}

func (f *fakeUpdates) ConnGone(_ context.Context, conn gateway.ConnID) { f.gone <- conn }

func (f *fakeUpdates) UsageReaderStatus(_ context.Context, _ gateway.ConnID, _ string, st *workerv1.UsageReaderStatus) {
	if f.readers != nil {
		f.readers <- st
	}
}

func (f *fakeUpdates) RestartReply(_ context.Context, _ gateway.ConnID, _ string, r *workerv1.WorkerRestartReply) {
	f.restarts <- r
}

// startGatewayUpdates is a gateway with an updates handler (nil: no update
// control) and no session handler.
func startGatewayUpdates(t *testing.T, u gateway.UpdatesHandler) (*target, *gateway.Registry) {
	t.Helper()
	return startGatewayConfigured(t, func(gw *gateway.Handler) {
		if u != nil {
			gw.WithUpdates(u)
		}
	})
}

// startGatewayConfigured is a gateway with no session handler, configured by
// configure before it serves any connection.
func startGatewayConfigured(t *testing.T, configure func(*gateway.Handler)) (*target, *gateway.Registry) {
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
	configure(gw)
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

func updateStatus(id string) *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_UpdateStatus{UpdateStatus: &workerv1.UpdateStatus{
		RequestId: id, State: workerv1.UpdateStatus_STATE_PENDING, CurrentVersion: "v0.3.0", OfferedVersion: "v0.4.0",
	}}}
}

func updateCommand(id string) *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_UpdateCommand{UpdateCommand: &workerv1.UpdateCommand{
		RequestId: id, Mode: workerv1.UpdateCommand_MODE_CHECK,
	}}}
}

func TestWelcomeListsUpdateControlOnlyWithAHandler(t *testing.T) {
	t.Run("no handler", func(t *testing.T) {
		tg, _ := startGatewayUpdates(t, nil)
		w := dialInstance(t, tg, ids.New(ids.Worker), "", workerws.FeatureUpdateControl)
		if f := w.welcome.GetFeatures(); slices.Contains(f, workerws.FeatureUpdateControl) {
			t.Fatalf("features = %v, want no %q", f, workerws.FeatureUpdateControl)
		}
	})
	t.Run("with handler", func(t *testing.T) {
		tg, _ := startGatewayUpdates(t, newFakeUpdates())
		w := dialInstance(t, tg, ids.New(ids.Worker), "", workerws.FeatureUpdateControl)
		if f := w.welcome.GetFeatures(); !slices.Contains(f, workerws.FeatureUpdateControl) {
			t.Fatalf("features = %v, want %q", f, workerws.FeatureUpdateControl)
		}
	})
}

func TestUpdateStatusReachesTheHandlerOnlyOnANegotiatedConnection(t *testing.T) {
	t.Run("worker without the feature", func(t *testing.T) {
		u := newFakeUpdates()
		tg, _ := startGatewayUpdates(t, u)
		w := dialWorker(t, tg, ids.New(ids.Worker))
		w.write(updateStatus("ureq_ignored"))
		w.write(w.heartbeat(1))
		if ack := w.read().GetHeartbeatAck(); ack == nil {
			t.Fatal("no heartbeat ack")
		}
		select {
		case s := <-u.statuses:
			t.Fatalf("handler got %v from a worker that never listed %q", s.status, workerws.FeatureUpdateControl)
		default:
		}
	})
	t.Run("worker with the feature", func(t *testing.T) {
		u := newFakeUpdates()
		tg, reg := startGatewayUpdates(t, u)
		w := dialInstance(t, tg, ids.New(ids.Worker), "", workerws.FeatureUpdateControl)
		registered(t, w)
		w.write(updateStatus("ureq_routed"))
		select {
		case s := <-u.statuses:
			if s.status.GetRequestId() != "ureq_routed" || s.workerID != w.id {
				t.Fatalf("status %v from %s, want ureq_routed from %s", s.status, s.workerID, w.id)
			}
			if connected, supported := reg.Updates(w.id); !connected || !supported {
				t.Fatalf("Updates = %v, %v", connected, supported)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the status never reached the handler")
		}
	})
}

func TestRegistrySendsUpdateCommandsOnlyOnANegotiatedConnection(t *testing.T) {
	tg, reg := startGatewayUpdates(t, newFakeUpdates())

	plain := dialWorker(t, tg, ids.New(ids.Worker))
	registered(t, plain)
	if connected, supported := reg.Updates(plain.id); !connected || supported {
		t.Fatalf("Updates(plain) = %v, %v; want connected, not supported", connected, supported)
	}
	if err := reg.Send(plain.id, updateCommand("ureq_plain")); !errors.Is(err, gateway.ErrFeatureNotNegotiated) {
		t.Fatalf("Send to a worker without the feature = %v, want ErrFeatureNotNegotiated", err)
	}

	managed := dialInstance(t, tg, ids.New(ids.Worker), "", workerws.FeatureUpdateControl)
	registered(t, managed)
	if err := reg.Send(managed.id, updateCommand("ureq_sent")); err != nil {
		t.Fatal(err)
	}
	if got := managed.read().GetUpdateCommand(); got.GetRequestId() != "ureq_sent" {
		t.Fatalf("worker read %v, want the update command", got)
	}
	if connected, supported := reg.Updates(ids.New(ids.Worker)); connected || supported {
		t.Fatalf("Updates(unknown) = %v, %v; want neither", connected, supported)
	}
}

func TestUpdatesHandlerHearsTheConnectionGo(t *testing.T) {
	u := newFakeUpdates()
	tg, reg := startGatewayUpdates(t, u)
	w := dialInstance(t, tg, ids.New(ids.Worker), "", workerws.FeatureUpdateControl)
	registered(t, w)
	var conn gateway.ConnID
	eventually(t, "the command is sent", func() bool {
		c, err := reg.SendConn(w.id, updateCommand("ureq_1"))
		conn = c
		return err == nil
	})
	_ = w.conn.CloseNow()
	select {
	case got := <-u.gone:
		if got != conn {
			t.Fatalf("ConnGone(%d), want %d", got, conn)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ConnGone never ran")
	}
}
