package runs_test

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/runs"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store/postgres"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/clock"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// openPostgres opens a store on its own schema of RO_TEST_DATABASE_URL,
// migrated, and drops the schema afterwards; without the variable the test
// is skipped.
func openPostgres(t *testing.T) *postgres.Store {
	t.Helper()
	url := os.Getenv("RO_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("RO_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	schema := "test_" + ids.New(ids.Project)[len("proj_"):]
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), fmt.Sprintf("DROP SCHEMA %s CASCADE", schema))
		_ = admin.Close(context.Background())
	})
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	s, err := postgres.OpenConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if err := s.Migrate(ctx, quiet); err != nil {
		t.Fatal(err)
	}
	return s
}

// A person's cancels and the worker's events about the same run, at once,
// on PostgreSQL: every lock is taken in store.Tx's order (execution, then
// run), so neither side deadlocks or loses a write, the intent is recorded
// once, and every event is stored in seq order (#156 M1).
func TestCancelAndEventsConcurrentlyOnPostgres(t *testing.T) {
	st := openPostgres(t)
	ctx := context.Background()
	account, workerID := ids.New(ids.Account), ids.New(ids.Worker)
	sess := worker.Session{ID: ids.New(ids.WorkerSession), WorkerID: workerID, ProtocolVersion: worker.ProtocolV1,
		WorkerVersion: "0.1.0", StartedAt: t0, LastHeartbeatAt: t0}
	err := st.InTx(ctx, func(tx store.Tx) error {
		if err := tx.CreateAccount(ctx, store.Account{ID: account, Email: account + "@example.com", CreatedAt: t0}); err != nil {
			return err
		}
		if _, err := tx.UpsertWorker(ctx, worker.Worker{ID: workerID, DisplayName: "box", OS: "linux", Architecture: "amd64",
			WorkerVersion: "0.1.0", FirstSeenAt: t0, LastConnectedAt: t0}); err != nil {
			return err
		}
		if err := tx.ClaimWorker(ctx, workerID, account); err != nil {
			return err
		}
		return tx.InsertSession(ctx, sess)
	})
	if err != nil {
		t.Fatal(err)
	}
	conns := &fakeConns{connected: true, managed: true, runUser: true}
	svc := runs.New(st, conns, clock.Real{}, runs.Config{}, quiet)
	v, err := svc.Create(ctx, account, runs.CreateRequest{WorkerID: workerID, AgentType: "claude-code",
		RepoPath: "/srv/repo", BaseRef: "main", Task: "fix it", WallClock: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	id := v.Execution.ID
	from := gateway.Sender{WorkerID: workerID, InstanceID: instA, WorkerSessionID: sess.ID}
	svc.FromWorker(ctx, from, accepted(id, instA, executionv1.ExecutionAccepted_STATE_ACCEPTED))
	svc.FromWorker(ctx, from, event(id, 1, started()))

	const last = 120
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for seq := uint64(2); seq <= last; seq++ {
			var kind any = tool(fmt.Sprintf("step %d", seq))
			if seq == last/2 {
				kind = &executionv1.LimitReached{} // moves the execution, and so the run, under both locks
			}
			svc.FromWorker(ctx, from, event(id, seq, kind))
		}
	}()
	cancelErrs := make(chan error, 40)
	go func() {
		defer wg.Done()
		for range 40 {
			if _, err := svc.Cancel(ctx, v.Run.ID, account); err != nil {
				cancelErrs <- err
			}
		}
	}()
	wg.Wait()
	close(cancelErrs)
	for err := range cancelErrs {
		t.Errorf("cancel: %v", err)
	}

	e, err := st.GetExecutionUnscoped(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if e.LastContiguousSeq != last {
		t.Fatalf("events stored to seq %d, want %d: a write was lost", e.LastContiguousSeq, last)
	}
	evts, err := st.ListEventsUnscoped(ctx, events.SubjectExecution, id)
	if err != nil {
		t.Fatal(err)
	}
	var next uint64 = 1
	intents := 0
	for _, ev := range evts {
		if ev.SubjectSeq != 0 {
			if ev.SubjectSeq != next {
				t.Fatalf("seq %d stored where %d was due", ev.SubjectSeq, next)
			}
			next++
		}
		if ev.Type == events.ExecutionCancelRequested {
			intents++
		}
	}
	if intents != 1 {
		t.Errorf("%d cancel intents recorded, want 1", intents)
	}
	run, err := st.GetAgentRun(ctx, v.Run.ID, account)
	if err != nil || run.CancelRequestedAt == nil {
		t.Errorf("run %+v, %v: want the cancel recorded", run, err)
	}
}
