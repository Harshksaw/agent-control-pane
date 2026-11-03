package runs_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/runs"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// recordingStore records the row locks and ledger writes each transaction
// makes, in order.
type recordingStore struct {
	*outageStore
	mu    sync.Mutex
	calls []string
}

type recordingTx struct {
	store.Tx
	s *recordingStore
}

func (s *recordingStore) note(c string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, c)
}

func (s *recordingStore) take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.calls
	s.calls = nil
	return out
}

func (s *recordingStore) InTx(ctx context.Context, fn func(store.Tx) error) error {
	return s.outageStore.InTx(ctx, func(tx store.Tx) error { return fn(recordingTx{Tx: tx, s: s}) })
}

func (t recordingTx) GetExecutionForUpdate(ctx context.Context, id string) (execution.Execution, error) {
	t.s.note("lock execution")
	return t.Tx.GetExecutionForUpdate(ctx, id)
}

func (t recordingTx) GetAgentRunForUpdate(ctx context.Context, id string) (execution.AgentRun, error) {
	t.s.note("lock run")
	return t.Tx.GetAgentRunForUpdate(ctx, id)
}

func (t recordingTx) AppendEvents(ctx context.Context, evts ...events.Event) error {
	for _, e := range evts {
		t.s.note("append " + string(e.Type))
	}
	return t.Tx.AppendEvents(ctx, evts...)
}

// A person's cancel and decision write their event under the execution's
// row lock, taken before the run's (store.Tx's order), as every event a
// worker reports is: so the ledger's order of an execution's events is
// their commit order, and a reader paging the timeline never has one
// appear behind its cursor (#156 M1). store/postgres's
// TestLockOrderCancelExecutionThenRun shows the order holds off a deadlock.
func TestIntentsAreWrittenUnderTheExecutionLock(t *testing.T) {
	f := newFixture(t)
	rs := &recordingStore{outageStore: f.st}
	f.svc = runs.New(rs, f.conns, f.clock, runs.Config{}, quiet)
	ctx := context.Background()
	v := f.create("claude-code", time.Hour)
	id := v.Execution.ID
	f.send(instA, accepted(id, instA, executionv1.ExecutionAccepted_STATE_ACCEPTED))
	f.send(instA, event(id, 1, started()))
	apprID := ids.New(ids.ApprovalRequest)
	f.send(instA, event(id, 2, &executionv1.ApprovalAsked{ApprovalId: apprID, ExecutionId: id, ToolCall: tool("rm -rf build"),
		AskedUnixMs: t0.UnixMilli(), ExpiresAfterMs: 30 * 60 * 1000}))
	rs.take()

	if _, err := f.svc.Decide(ctx, apprID, f.account, "deny"); err != nil {
		t.Fatal(err)
	}
	if got, want := rs.take(), []string{"lock execution", "append " + string(events.ExecutionApprovalDecisionRequested)}; !slices.Equal(got, want) {
		t.Errorf("decide: %v, want %v", got, want)
	}
	if _, err := f.svc.Cancel(ctx, v.Run.ID, f.account); err != nil {
		t.Fatal(err)
	}
	if got, want := rs.take(), []string{"lock execution", "lock run", "append " + string(events.ExecutionCancelRequested)}; !slices.Equal(got, want) {
		t.Errorf("cancel: %v, want %v", got, want)
	}
}
