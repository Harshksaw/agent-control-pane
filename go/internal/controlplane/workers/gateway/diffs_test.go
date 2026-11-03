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

// fakeDiffs records every DiffsHandler call.
type fakeDiffs struct {
	replies chan *workerv1.DiffReply
	conns   chan gateway.ConnID
	gone    chan gateway.ConnID
}

func newFakeDiffs() *fakeDiffs {
	return &fakeDiffs{replies: make(chan *workerv1.DiffReply, 8), conns: make(chan gateway.ConnID, 8), gone: make(chan gateway.ConnID, 8)}
}

func (f *fakeDiffs) FromWorker(_ context.Context, conn gateway.ConnID, _ string, reply *workerv1.DiffReply) {
	f.conns <- conn
	f.replies <- reply
}

func (f *fakeDiffs) ConnGone(_ context.Context, conn gateway.ConnID) { f.gone <- conn }

// startGatewayDiffs is a gateway with an execution handler and diffs (nil:
// no run diffs).
func startGatewayDiffs(t *testing.T, diffs gateway.DiffsHandler) (*target, *gateway.Registry) {
	t.Helper()
	st := memory.New()
	ctx := context.Background()
	if err := st.InTx(ctx, func(tx store.Tx) error {
		return tx.CreateAccount(ctx, store.Account{ID: testAccount, Email: "test@example.com", CreatedAt: time.Now()})
	}); err != nil {
		t.Fatal(err)
	}
	svc, err := workers.NewService(st, clock.Real{}, workers.Config{HeartbeatInterval: time.Second, SessionTimeout: 3 * time.Second}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	reg := gateway.NewRegistry()
	gw := gateway.New(svc, reg, nil, 3*time.Second, quiet).WithExecutions(newFakeExecutions())
	if diffs != nil {
		gw.WithDiffs(diffs)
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

func diffRequest() *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_DiffRequest{
		DiffRequest: &workerv1.DiffRequest{RequestId: ids.New(ids.DiffRequest), ExecutionId: "exec_x"}}}
}

func diffReply(id string) *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_DiffReply{DiffReply: &workerv1.DiffReply{RequestId: id, Last: true}}}
}

func TestWelcomeListsRunDiffsWithManagedRunsAndAHandler(t *testing.T) {
	tg, _ := startGatewayDiffs(t, nil)
	w := dialInstance(t, tg, ids.New(ids.Worker), "", workerws.FeatureManagedRuns, workerws.FeatureRunDiffs)
	if f := w.welcome.GetFeatures(); slices.Contains(f, workerws.FeatureRunDiffs) {
		t.Fatalf("no handler: features = %v", f)
	}
	tg, _ = startGatewayDiffs(t, newFakeDiffs())
	w = dialInstance(t, tg, ids.New(ids.Worker), "", workerws.FeatureManagedRuns, workerws.FeatureRunDiffs)
	if f := w.welcome.GetFeatures(); !slices.Contains(f, workerws.FeatureRunDiffs) || !slices.Contains(f, workerws.FeatureManagedRuns) {
		t.Fatalf("with a handler: features = %v", f)
	}
}

// Requests go, and parts come back, only on a connection where both sides
// listed managed_runs and run_diffs; the handler hears the connection go.
func TestDiffsFlowOnlyWhereNegotiated(t *testing.T) {
	diffs := newFakeDiffs()
	tg, reg := startGatewayDiffs(t, diffs)

	// run_diffs without managed_runs: nothing.
	old := dialInstance(t, tg, ids.New(ids.Worker), "", workerws.FeatureRunDiffs)
	registered(t, old)
	if _, err := reg.SendConn(old.id, diffRequest()); !errors.Is(err, gateway.ErrFeatureNotNegotiated) {
		t.Fatalf("send to a worker without managed_runs: %v", err)
	}
	if c, s := reg.RunDiffs(old.id); !c || s {
		t.Fatalf("RunDiffs = %v, %v", c, s)
	}
	old.write(diffReply("dreq_x"))
	registered(t, old)
	select {
	case r := <-diffs.replies:
		t.Fatalf("a reply was routed without the feature: %v", r)
	default:
	}

	// managed_runs without run_diffs (a worker older than A10): nothing
	// either.
	older := dialInstance(t, tg, ids.New(ids.Worker), "", workerws.FeatureManagedRuns)
	registered(t, older)
	if _, err := reg.SendConn(older.id, diffRequest()); !errors.Is(err, gateway.ErrFeatureNotNegotiated) {
		t.Fatalf("send to a worker without run_diffs: %v", err)
	}
	if c, s := reg.RunDiffs(older.id); !c || s {
		t.Fatalf("RunDiffs(older) = %v, %v", c, s)
	}
	older.write(diffReply("dreq_older"))
	registered(t, older)
	select {
	case r := <-diffs.replies:
		t.Fatalf("a reply was routed from a worker without run_diffs: %v", r)
	default:
	}

	w := dialInstance(t, tg, ids.New(ids.Worker), "", workerws.FeatureManagedRuns, workerws.FeatureRunDiffs)
	registered(t, w)
	if c, s := reg.RunDiffs(w.id); !c || !s {
		t.Fatalf("RunDiffs = %v, %v", c, s)
	}
	conn, err := reg.SendConn(w.id, diffRequest())
	if err != nil {
		t.Fatal(err)
	}
	if got := w.read().GetDiffRequest(); got.GetExecutionId() != "exec_x" {
		t.Fatalf("worker read %v", got)
	}
	w.write(diffReply("dreq_y"))
	select {
	case r := <-diffs.replies:
		if r.GetRequestId() != "dreq_y" || <-diffs.conns != conn {
			t.Fatalf("routed %v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the part never reached the handler")
	}
	_ = w.conn.CloseNow()
	select {
	case g := <-diffs.gone:
		if g != conn {
			t.Fatalf("gone %d, want %d", g, conn)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the handler never heard the connection go")
	}
}
