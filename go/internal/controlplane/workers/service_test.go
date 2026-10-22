package workers_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store/memory"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/clock"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

const (
	interval = 10 * time.Second
	timeout  = 30 * time.Second
)

type fixture struct {
	svc   *workers.Service
	store *memory.Store
	clock *clock.Fake
}

// testAccount owns the workers the tests read back: reads are scoped to an
// account (D-009).
const testAccount = "acct_test"

func setup(t *testing.T) fixture {
	t.Helper()
	st := memory.New()
	ctx := context.Background()
	if err := st.InTx(ctx, func(tx store.Tx) error {
		return tx.CreateAccount(ctx, store.Account{ID: testAccount, Email: "test@example.com", CreatedAt: time.Now()})
	}); err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC))
	svc, err := workers.NewService(st, clk, workers.Config{HeartbeatInterval: interval, SessionTimeout: timeout},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return fixture{svc, st, clk}
}

func hello() worker.Hello {
	return worker.Hello{
		WorkerID: ids.New(ids.Worker), WorkerVersion: "0.1.0",
		SupportedProtocolVersions: []string{worker.ProtocolV1}, OS: "linux", Architecture: "arm64",
	}
}

// view claims the worker for testAccount, as a join would, and reads it.
func (f fixture) view(t *testing.T, id string) workers.View {
	t.Helper()
	ctx := context.Background()
	if err := f.store.InTx(ctx, func(tx store.Tx) error { return tx.ClaimWorker(ctx, id, testAccount) }); err != nil {
		t.Fatal(err)
	}
	v, err := f.svc.Get(ctx, id, testAccount)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func (f fixture) status(t *testing.T, id string) worker.Status {
	t.Helper()
	return f.view(t, id).Status
}

func (f fixture) eventTypes(t *testing.T, workerID string) []events.Type {
	t.Helper()
	evts, err := f.store.ListEventsUnscoped(context.Background(), events.SubjectWorker, workerID)
	if err != nil {
		t.Fatal(err)
	}
	var out []events.Type
	for _, e := range evts {
		out = append(out, e.Type)
	}
	return out
}

func TestRegisterHeartbeatDisconnect(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	h := hello()

	w, err := f.svc.Open(ctx, h)
	if err != nil {
		t.Fatal(err)
	}
	if !ids.Valid(ids.WorkerSession, w.SessionID) || w.ProtocolVersion != worker.ProtocolV1 || w.HeartbeatInterval != interval {
		t.Fatalf("unexpected welcome %+v", w)
	}
	if got := f.status(t, h.WorkerID); got != worker.StatusOnline {
		t.Fatalf("after hello: %s", got)
	}

	f.clock.Advance(interval)
	if err := f.svc.Heartbeat(ctx, w.SessionID, 1); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(timeout) // exactly at the boundary: still online
	if got := f.status(t, h.WorkerID); got != worker.StatusOnline {
		t.Fatalf("at timeout boundary: %s", got)
	}

	if err := f.svc.Close(ctx, w.SessionID, worker.EndDisconnected); err != nil {
		t.Fatal(err)
	}
	if got := f.status(t, h.WorkerID); got != worker.StatusOffline {
		t.Fatalf("after close: %s", got)
	}
	if err := f.svc.Close(ctx, w.SessionID, worker.EndDisconnected); err != nil {
		t.Fatalf("second close should be a no-op: %v", err)
	}

	want := []events.Type{events.WorkerRegistered, events.WorkerSessionOpened, events.WorkerSessionEnded}
	if got := f.eventTypes(t, h.WorkerID); !slices.Equal(got, want) {
		t.Errorf("events = %v, want %v", got, want)
	}
}

func TestReconnectSupersedesOldSession(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	h := hello()

	first, err := f.svc.Open(ctx, h)
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.svc.Open(ctx, h)
	if err != nil {
		t.Fatal(err)
	}
	if first.SessionID == second.SessionID {
		t.Fatal("reconnect reused the session id")
	}
	// A stale connection still holding the old session must be told it is dead.
	if err := f.svc.Heartbeat(ctx, first.SessionID, 1); !errors.Is(err, workers.ErrSessionEnded) {
		t.Fatalf("heartbeat on superseded session: %v", err)
	}
	if err := f.svc.Heartbeat(ctx, second.SessionID, 1); err != nil {
		t.Fatal(err)
	}
	// Registration happens once, however many times the worker reconnects.
	want := []events.Type{events.WorkerRegistered, events.WorkerSessionOpened, events.WorkerSessionEnded, events.WorkerSessionOpened}
	if got := f.eventTypes(t, h.WorkerID); !slices.Equal(got, want) {
		t.Errorf("events = %v, want %v", got, want)
	}
}

func TestMissedHeartbeatsExpireSession(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	h := hello()
	w, err := f.svc.Open(ctx, h)
	if err != nil {
		t.Fatal(err)
	}

	f.clock.Advance(timeout + time.Second)
	// Derived status is already offline before any sweep runs.
	if got := f.status(t, h.WorkerID); got != worker.StatusOffline {
		t.Fatalf("before sweep: %s", got)
	}
	n, err := f.svc.ExpireStale(ctx)
	if err != nil || n != 1 {
		t.Fatalf("ExpireStale = %d, %v", n, err)
	}
	v := f.view(t, h.WorkerID)
	if v.Session.EndReason != worker.EndHeartbeatTimeout {
		t.Errorf("end reason = %q", v.Session.EndReason)
	}
	if err := f.svc.Heartbeat(ctx, w.SessionID, 1); !errors.Is(err, workers.ErrSessionEnded) {
		t.Errorf("late heartbeat: %v", err)
	}
}

func TestLateHeartbeatDoesNotReviveSession(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	h := hello()
	w, err := f.svc.Open(ctx, h)
	if err != nil {
		t.Fatal(err)
	}
	// Timed out, but the sweeper has not run yet.
	f.clock.Advance(timeout + time.Second)
	if err := f.svc.Heartbeat(ctx, w.SessionID, 1); !errors.Is(err, workers.ErrSessionEnded) {
		t.Fatalf("late heartbeat: %v", err)
	}
	if got := f.status(t, h.WorkerID); got != worker.StatusOffline {
		t.Errorf("status = %s", got)
	}
}

func TestDuplicateHeartbeatIsHarmless(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	w, err := f.svc.Open(ctx, hello())
	if err != nil {
		t.Fatal(err)
	}
	for _, seq := range []uint64{1, 2, 2, 1} {
		f.clock.Advance(time.Second)
		if err := f.svc.Heartbeat(ctx, w.SessionID, seq); err != nil {
			t.Fatalf("seq %d: %v", seq, err)
		}
	}
}

func TestRecoverAfterRestart(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	a, b := hello(), hello()
	for _, h := range []worker.Hello{a, b} {
		if _, err := f.svc.Open(ctx, h); err != nil {
			t.Fatal(err)
		}
	}
	n, err := f.svc.RecoverAfterRestart(ctx)
	if err != nil || n != 2 {
		t.Fatalf("RecoverAfterRestart = %d, %v", n, err)
	}
	for _, h := range []worker.Hello{a, b} {
		if got := f.status(t, h.WorkerID); got != worker.StatusOffline {
			t.Errorf("%s: %s", h.WorkerID, got)
		}
	}
}

func TestOpenRejectsInvalidHello(t *testing.T) {
	f := setup(t)
	h := hello()
	h.SupportedProtocolVersions = []string{"orchestrator.worker.v2"}
	if _, err := f.svc.Open(context.Background(), h); !errors.Is(err, worker.ErrUnsupportedProtocol) {
		t.Fatalf("err = %v", err)
	}
	views, _ := f.store.ListWorkers(context.Background(), "")
	if len(views) != 0 {
		t.Errorf("rejected hello created a worker: %+v", views)
	}
}

func TestNewServiceValidatesConfig(t *testing.T) {
	_, err := workers.NewService(memory.New(), clock.Real{}, workers.Config{HeartbeatInterval: time.Second, SessionTimeout: time.Second}, slog.Default())
	if err == nil {
		t.Fatal("expected error when timeout does not exceed interval")
	}
}

func TestReadsAreScopedToTheAccount(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	mine, unclaimed := hello(), hello()
	for _, h := range []worker.Hello{mine, unclaimed} {
		if _, err := f.svc.Open(ctx, h); err != nil {
			t.Fatal(err)
		}
	}
	f.view(t, mine.WorkerID) // claims it

	views, err := f.svc.List(ctx, testAccount)
	if err != nil || len(views) != 1 || views[0].Worker.ID != mine.WorkerID {
		t.Errorf("List = %+v, %v; want only %s", views, err, mine.WorkerID)
	}
	if _, err := f.svc.Get(ctx, unclaimed.WorkerID, testAccount); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Get of an unclaimed worker: %v, want ErrNotFound", err)
	}
	// The store reads an empty account as "any account"; the service must not.
	if views, err := f.svc.List(ctx, ""); err == nil {
		t.Errorf("List with no account = %+v, want an error", views)
	}
	if _, err := f.svc.Get(ctx, mine.WorkerID, ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Get with no account: %v, want ErrNotFound", err)
	}
}
