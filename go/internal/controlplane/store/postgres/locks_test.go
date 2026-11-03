package postgres_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store/postgres"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// The store takes row locks in one order: worker session, execution, run,
// approval request (store.Tx). These tests hold the first lock of a pair in
// one transaction, let a second transaction block on it, then take the
// other lock. In the wrong order the second transaction already holds that
// lock, PostgreSQL finds a deadlock and aborts one of them.

var lockT0 = time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)

// lockFixture is a running execution on an owned worker with an open
// session, and one pending approval request.
type lockFixture struct {
	account  string
	rep      store.Reporter
	exec     string
	run      string
	approval string
}

func newLockFixture(t *testing.T, s store.Store) lockFixture {
	t.Helper()
	ctx := context.Background()
	acct := store.Account{ID: ids.New(ids.Account), Email: ids.New(ids.Account) + "@example.com",
		PasswordHash: "$argon2id$v=19$m=19456,t=2,p=1$c2FsdA$aGFzaA", CreatedAt: lockT0}
	w := worker.Worker{ID: ids.New(ids.Worker), DisplayName: "lock-host", OS: "linux", Architecture: "amd64",
		WorkerVersion: "0.1.0", FirstSeenAt: lockT0, LastConnectedAt: lockT0,
		Capabilities: worker.Capabilities{Agents: []string{"claude-code"}, Features: []string{}, CPUCount: 4}}
	sess := worker.Session{ID: ids.New(ids.WorkerSession), WorkerID: w.ID, ProtocolVersion: worker.ProtocolV1,
		WorkerVersion: "0.1.0", StartedAt: lockT0, LastHeartbeatAt: lockT0}
	run, err := execution.NewAgentRun(execution.RunSpec{
		AccountID: acct.ID, WorkerID: w.ID, AgentType: "claude-code",
		Workspace: execution.Workspace{RepoPath: "/srv/repo", BaseRef: "main"}, Task: "fix the flaky test",
		Limits: execution.Limits{WallClock: 30 * time.Minute, Policy: approval.PolicyAsk},
	}, lockT0)
	if err != nil {
		t.Fatal(err)
	}
	e, err := execution.NewExecution(run, 1, lockT0)
	if err != nil {
		t.Fatal(err)
	}
	e.Isolation = execution.IsolationRunUser
	req, err := approval.NewRequest(ids.New(ids.ApprovalRequest), e.ID,
		approval.ToolCall{Title: "go test ./...", Kind: approval.KindExecute}, lockT0, lockT0.Add(30*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	rep := store.Reporter{WorkerID: w.ID, SessionID: sess.ID, InstanceID: "inst_accepting"}
	err = s.InTx(ctx, func(tx store.Tx) error {
		if err := tx.CreateAccount(ctx, acct); err != nil {
			return err
		}
		if _, err := tx.UpsertWorker(ctx, w); err != nil {
			return err
		}
		if err := tx.ClaimWorker(ctx, w.ID, acct.ID); err != nil {
			return err
		}
		if err := tx.InsertSession(ctx, sess); err != nil {
			return err
		}
		if err := tx.InsertAgentRun(ctx, run); err != nil {
			return err
		}
		if err := tx.InsertExecution(ctx, e); err != nil {
			return err
		}
		for _, r := range []execution.Report{execution.Accepted{InstanceID: rep.InstanceID, WorktreePath: "/srv/wt"}, execution.Running{}} {
			if _, err := tx.ReportExecution(ctx, e.ID, rep, r, lockT0); err != nil {
				return err
			}
		}
		return tx.InsertApprovalRequest(ctx, rep, req)
	})
	if err != nil {
		t.Fatal(err)
	}
	return lockFixture{account: acct.ID, rep: rep, exec: e.ID, run: run.ID, approval: req.ID}
}

func toolEvent(execID string, seq uint64) store.ExecutionEvent {
	return store.ExecutionEvent{Seq: seq, Event: events.New(events.ExecutionToolCallStarted, events.SubjectExecution, execID,
		lockT0.Add(time.Duration(seq)*time.Second), map[string]any{"title": "step"})}
}

// lockRace runs first in one transaction, which calls hold, then second in
// another, started once hold has run. It returns once first's transaction
// has seen second block on it and called then, and both have ended.
func lockRace(t *testing.T, url string, s *postgres.Store,
	hold, then func(context.Context, store.Tx) error, second func(context.Context, store.Tx) error,
) (firstErr, secondErr error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	watch, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = watch.Close(context.Background()) }()

	secondDone := make(chan error, 1)
	firstErr = s.InTx(ctx, func(tx store.Tx) error {
		if err := hold(ctx, tx); err != nil {
			return err
		}
		pid, err := postgres.BackendPID(ctx, tx)
		if err != nil {
			return err
		}
		go func() { secondDone <- s.InTx(ctx, func(tx store.Tx) error { return second(ctx, tx) }) }()
		// Wait until the second transaction waits on a lock this one holds.
		for {
			var blocked bool
			err := watch.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
				WHERE $1::int = ANY (pg_blocking_pids(pid)))`, pid).Scan(&blocked)
			if err != nil {
				return err
			}
			if blocked {
				break
			}
			select {
			case err := <-secondDone:
				t.Fatalf("second transaction ended without waiting on the first: %v", err)
			case <-time.After(10 * time.Millisecond):
			}
		}
		return then(ctx, tx)
	})
	return firstErr, <-secondDone
}

// Every write a worker causes locks its session before its execution, as a
// hello or a heartbeat expiry does: they lock the session first and may
// then touch its executions. The first transaction holds the session, the
// entry point blocks on it, then the first locks the execution. An entry
// point that locked the execution first would deadlock here.
func TestLockOrderSessionThenExecution(t *testing.T) {
	url := os.Getenv("RO_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("RO_TEST_DATABASE_URL not set")
	}
	at := lockT0.Add(time.Minute)
	entries := map[string]func(context.Context, store.Tx, lockFixture) error{
		"AppendExecutionEvents": func(ctx context.Context, tx store.Tx, f lockFixture) error {
			_, err := tx.AppendExecutionEvents(ctx, f.exec, f.rep, toolEvent(f.exec, 1))
			return err
		},
		"ReportExecution": func(ctx context.Context, tx store.Tx, f lockFixture) error {
			_, err := tx.ReportExecution(ctx, f.exec, f.rep, execution.Stopping{}, at)
			return err
		},
		"InsertApprovalRequest": func(ctx context.Context, tx store.Tx, f lockFixture) error {
			r, err := approval.NewRequest(ids.New(ids.ApprovalRequest), f.exec,
				approval.ToolCall{Title: "rm -rf build", Kind: approval.KindDelete}, at, at.Add(30*time.Minute))
			if err != nil {
				return err
			}
			return tx.InsertApprovalRequest(ctx, f.rep, r)
		},
		"DecideApprovalRequest": func(ctx context.Context, tx store.Tx, f lockFixture) error {
			_, err := tx.DecideApprovalRequest(ctx, f.rep, f.approval, approval.OutcomeAllowed, approval.ByPolicy(), at)
			return err
		},
	}
	for name, entry := range entries {
		t.Run(name, func(t *testing.T) {
			s := openIsolated(t, url)
			f := newLockFixture(t, s)
			first, second := lockRace(t, url, s,
				func(ctx context.Context, tx store.Tx) error {
					_, err := tx.GetSessionForUpdate(ctx, f.rep.SessionID)
					return err
				},
				func(ctx context.Context, tx store.Tx) error {
					_, err := tx.AppendExecutionEvents(ctx, f.exec, f.rep, toolEvent(f.exec, 1))
					return err
				},
				func(ctx context.Context, tx store.Tx) error { return entry(ctx, tx, f) })
			if first != nil || second != nil {
				t.Errorf("session holder: %v; %s: %v; want both to succeed", first, name, second)
			}
		})
	}
}

// Answering an approval request locks its execution before the request, as
// a report that ends the execution and closes its pending requests does.
func TestLockOrderExecutionThenApproval(t *testing.T) {
	url := os.Getenv("RO_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("RO_TEST_DATABASE_URL not set")
	}
	s := openIsolated(t, url)
	f := newLockFixture(t, s)
	at := lockT0.Add(time.Minute)

	first, second := lockRace(t, url, s,
		func(ctx context.Context, tx store.Tx) error {
			_, err := tx.AppendExecutionEvents(ctx, f.exec, f.rep, toolEvent(f.exec, 1))
			return err
		},
		func(ctx context.Context, tx store.Tx) error {
			_, err := tx.DecideApprovalRequest(ctx, f.rep, f.approval, approval.OutcomeAllowed, approval.ByPolicy(), at)
			return err
		},
		func(ctx context.Context, tx store.Tx) error {
			_, err := tx.DecideApprovalRequest(ctx, f.rep, f.approval, approval.OutcomeDenied, approval.ByPolicy(), at)
			return err
		})
	if first != nil {
		t.Errorf("execution holder: %v; want it to answer the request", first)
	}
	if !errors.Is(second, approval.ErrAlreadyDecided) {
		t.Errorf("second answer: %v; want ErrAlreadyDecided", second)
	}
}

// A person's cancel locks the run's execution before the run, as the
// worker's event that moves the run (runs followRun) does, and writes its
// intent under the execution's lock (#156 M1). The first transaction holds
// the execution, as an event's ingest does; the cancel blocks on it; then
// the first takes the run. A cancel that locked the run first would
// deadlock here.
func TestLockOrderCancelExecutionThenRun(t *testing.T) {
	url := os.Getenv("RO_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("RO_TEST_DATABASE_URL not set")
	}
	holds := map[string]func(context.Context, store.Tx, lockFixture) error{
		"AppendExecutionEvents": func(ctx context.Context, tx store.Tx, f lockFixture) error {
			_, err := tx.AppendExecutionEvents(ctx, f.exec, f.rep, toolEvent(f.exec, 1))
			return err
		},
		"GetExecutionForUpdate": func(ctx context.Context, tx store.Tx, f lockFixture) error {
			_, err := tx.GetExecutionForUpdate(ctx, f.exec)
			return err
		},
	}
	for name, hold := range holds {
		t.Run(name, func(t *testing.T) {
			s := openIsolated(t, url)
			f := newLockFixture(t, s)
			at := lockT0.Add(time.Minute)
			first, second := lockRace(t, url, s,
				func(ctx context.Context, tx store.Tx) error { return hold(ctx, tx, f) },
				func(ctx context.Context, tx store.Tx) error {
					_, err := tx.GetAgentRunForUpdate(ctx, f.run)
					return err
				},
				func(ctx context.Context, tx store.Tx) error {
					if _, err := tx.GetExecutionForUpdate(ctx, f.exec); err != nil {
						return err
					}
					run, err := tx.GetAgentRunForUpdate(ctx, f.run)
					if err != nil {
						return err
					}
					if err := tx.UpdateAgentRun(ctx, run.RequestCancel(at)); err != nil {
						return err
					}
					return tx.AppendEvents(ctx, events.New(events.ExecutionCancelRequested, events.SubjectExecution, f.exec, at,
						map[string]any{"account_id": f.account}))
				})
			if first != nil || second != nil {
				t.Errorf("execution holder: %v; cancel: %v; want both to succeed", first, second)
			}
			evts, err := s.ListEventsUnscoped(context.Background(), events.SubjectExecution, f.exec)
			if err != nil {
				t.Fatal(err)
			}
			if last := evts[len(evts)-1]; last.Type != events.ExecutionCancelRequested {
				t.Errorf("last event %s, want the cancel intent after what the holder stored", last.Type)
			}
		})
	}
}
