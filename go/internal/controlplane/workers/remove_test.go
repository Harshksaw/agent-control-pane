package workers_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// offline joins a worker for testAccount, connects it once and disconnects
// it. It returns the hello it used and its secret.
func (f fixture) offline(t *testing.T) (worker.Hello, string) {
	t.Helper()
	return f.offlineFor(t, testAccount)
}

func (f fixture) offlineFor(t *testing.T, accountID string) (worker.Hello, string) {
	t.Helper()
	ctx := context.Background()
	h := hello()
	j, err := f.svc.Join(ctx, joinReq(f.code(t, accountID).Code, h.WorkerID), testIP)
	if err != nil {
		t.Fatal(err)
	}
	w, err := f.svc.Open(ctx, h)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Close(ctx, w.SessionID, worker.EndDisconnected); err != nil {
		t.Fatal(err)
	}
	return h, j.Secret
}

func TestRemoveHidesAnOfflineWorkerAndKeepsItsHistory(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.addAccount(t, "acct_other")
	h, secret := f.offline(t)
	id := h.WorkerID

	if err := f.svc.Remove(ctx, id, "acct_other"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("remove as another account: %v, want ErrNotFound", err)
	}
	if err := f.svc.Remove(ctx, id, ""); err == nil {
		t.Error("remove without an account succeeded")
	}
	if err := f.svc.Remove(ctx, ids.New(ids.Worker), testAccount); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("remove an unknown worker: %v, want ErrNotFound", err)
	}
	if !f.liveCredential(t, secret) {
		t.Fatal("a refused remove killed the credential")
	}

	if err := f.svc.Remove(ctx, id, testAccount); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Get(ctx, id, testAccount); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("get a removed worker: %v, want ErrNotFound", err)
	}
	if list, err := f.svc.List(ctx, testAccount); err != nil || len(list) != 0 {
		t.Errorf("list = %+v, %v; want none", list, err)
	}
	if f.liveCredential(t, secret) {
		t.Error("the credential is still live after remove")
	}
	if got := f.eventTypes(t, id); got[len(got)-1] != events.WorkerRemoved {
		t.Errorf("events = %v, want worker.removed last", got)
	}
	// The row and its sessions are kept.
	if r, err := f.store.GetWorker(ctx, id, ""); err != nil || r.RemovedAt == nil || r.LatestSession == nil {
		t.Errorf("stored worker = %+v, %v", r, err)
	}
	if err := f.svc.Remove(ctx, id, testAccount); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("remove twice: %v, want ErrNotFound", err)
	}
	// A hello that got past the credential check before the removal (§5).
	if _, err := f.svc.Open(ctx, h); !errors.Is(err, worker.ErrRemoved) {
		t.Errorf("hello from a removed worker: %v, want ErrRemoved", err)
	}
}

func TestRemoveRefusesAnOnlineWorker(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	h := hello()
	j, err := f.svc.Join(ctx, joinReq(f.code(t, testAccount).Code, h.WorkerID), testIP)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Open(ctx, h); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Remove(ctx, h.WorkerID, testAccount); !errors.Is(err, workers.ErrWorkerOnline) {
		t.Fatalf("remove an online worker: %v, want ErrWorkerOnline", err)
	}
	if !f.liveCredential(t, j.Secret) {
		t.Error("a refused remove killed the credential")
	}
	if _, err := f.svc.Get(ctx, h.WorkerID, testAccount); err != nil {
		t.Errorf("a refused remove hid the worker: %v", err)
	}
}

// A worker the dashboard shows offline because its heartbeats stopped can
// be removed before expiry has ended its session; Remove ends it.
func TestRemoveEndsAStaleSession(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	h := hello()
	if _, err := f.svc.Join(ctx, joinReq(f.code(t, testAccount).Code, h.WorkerID), testIP); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Open(ctx, h); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(timeout + time.Second)
	if err := f.svc.Remove(ctx, h.WorkerID, testAccount); err != nil {
		t.Fatal(err)
	}
	r, err := f.store.GetWorker(ctx, h.WorkerID, "")
	if err != nil || r.LatestSession == nil || r.LatestSession.Open() || r.LatestSession.EndReason != worker.EndHeartbeatTimeout {
		t.Fatalf("session after remove = %+v, %v", r.LatestSession, err)
	}
	got := f.eventTypes(t, h.WorkerID)
	if n := len(got); n < 2 || got[n-2] != events.WorkerSessionEnded || got[n-1] != events.WorkerRemoved {
		t.Errorf("events = %v, want worker_session.ended then worker.removed", got)
	}
}

func TestRemoveRefusesAWorkerWithAnUnendedExecution(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	// A run needs a well-formed account id.
	acct := ids.New(ids.Account)
	f.addAccount(t, acct)
	h, secret := f.offlineFor(t, acct)
	run, err := execution.NewAgentRun(execution.RunSpec{
		AccountID: acct, WorkerID: h.WorkerID, AgentType: "claude-code",
		Workspace: execution.Workspace{RepoPath: "/srv/repo", BaseRef: "main"}, Task: "fix the flaky test",
		Limits: execution.Limits{WallClock: 30 * time.Minute, TokenLimit: 50_000, Policy: approval.PolicyAsk},
	}, f.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	ex, err := execution.NewExecution(run, 1, f.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	ex.Isolation = execution.IsolationRunUser
	if err := f.store.InTx(ctx, func(tx store.Tx) error {
		if err := tx.InsertAgentRun(ctx, run); err != nil {
			return err
		}
		return tx.InsertExecution(ctx, ex)
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Remove(ctx, h.WorkerID, acct); !errors.Is(err, workers.ErrExecutionsUnended) {
		t.Fatalf("remove with an unended execution: %v, want ErrExecutionsUnended", err)
	}
	if !f.liveCredential(t, secret) {
		t.Error("a refused remove killed the credential")
	}
}

// Joining again brings a removed worker back, with what its owner chose.
func TestJoinRestoresARemovedWorker(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	h, _ := f.offline(t)
	before, err := f.svc.Get(ctx, h.WorkerID, testAccount)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Remove(ctx, h.WorkerID, testAccount); err != nil {
		t.Fatal(err)
	}
	j, err := f.svc.Join(ctx, joinReq(f.code(t, testAccount).Code, h.WorkerID), testIP)
	if err != nil {
		t.Fatal(err)
	}
	after, err := f.svc.Get(ctx, h.WorkerID, testAccount)
	if err != nil {
		t.Fatalf("get after re-join: %v", err)
	}
	if after.Worker.Name != before.Worker.Name || after.Worker.Icon != before.Worker.Icon || !after.Worker.FirstSeenAt.Equal(before.Worker.FirstSeenAt) {
		t.Errorf("restored worker = %+v, want %+v", after.Worker, before.Worker)
	}
	if !f.liveCredential(t, j.Secret) {
		t.Error("the new credential is not live")
	}
	evts, err := f.store.ListEventsUnscoped(ctx, events.SubjectWorker, h.WorkerID)
	if err != nil {
		t.Fatal(err)
	}
	last := evts[len(evts)-1]
	if last.Type != events.WorkerJoined || last.Payload["was_removed"] != true {
		t.Errorf("last event = %+v, want worker.joined with was_removed", last)
	}
	if _, err := f.svc.Open(ctx, h); err != nil {
		t.Errorf("hello after re-join: %v", err)
	}
}
