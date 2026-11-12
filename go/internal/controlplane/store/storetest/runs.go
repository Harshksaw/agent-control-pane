package storetest

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// Contract cases for supervised runs (proposed; plan task A3). Run
// registers them.
var runTests = map[string]func(*testing.T, store.Store){
	"AgentRunOwnershipAndUpdate":         testAgentRuns,
	"ExecutionOneRowPerAttempt":          testExecutionInsert,
	"ExecutionReportsRoundTrip":          testExecutionReports,
	"EventsOnlyNextSeqAccepted":          testEventsContiguous,
	"EventsGapAdvancesPastItsRange":      testEventsGap,
	"EventsSeqsBoundedByMaxSeq":          testEventsSeqBound,
	"EventsLostAckCompactionReplay":      testEventsLostAckCompaction,
	"EventsIdenticalRepeatIgnored":       testEventsIdenticalRepeat,
	"EventsDifferentRepeatIsIntegrity":   testEventsIntegrityError,
	"EventsConcurrentIngestStoresOnce":   testEventsConcurrent,
	"AppendEventsRefusesNumberedEvents":  testAppendEventsRefusesSeq,
	"ReportsRefusedFromWrongSender":      testReportFencing,
	"RecoveryEndReportOnceFromRestarted": testRecoveryEndReport,
	"AcceptanceRelayedByRestarted":       testAcceptanceRelayed,
	"IdenticalEndRepeatsChangeNothing":   testIdenticalEndRepeats,
	"LateReportsAfterLost":               testLateReports,
	"ApprovalRequestsFencedAndOnce":      testApprovalRequests,
	"ApprovalRequestInsertedPending":     testApprovalInsertedPending,
	"ApprovalDecidedOnlyByRunsAccount":   testApprovalDecider,
	"ApprovalRequestsClosedAsCancelled":  testApprovalsClosed,
	"ApprovalWritesInsideAnEventsTx":     testApprovalWritesInEventTx,
	"ExecutionAndApprovalReadsByAccount": testRunReadsScoped,
	"PendingApprovalsAcrossRuns":         testPendingApprovals,
	"UnendedExecutionsOfAWorker":         testUnendedExecutions,
	"ExecutionLockOrdersItsEvents":       testExecutionLockOrdersItsEvents,
}

const (
	accepting  = "inst_accepting"
	restarted  = "inst_restarted"
	thirdCopy  = "inst_third"
	worktree   = "/srv/worktrees/run"
	branchName = "ro/run"
)

// runFixture is an owned worker with an open session, and a run with one
// dispatched execution on it.
type runFixture struct {
	account store.Account
	worker  string
	session worker.Session
	run     execution.AgentRun
	exec    execution.Execution
}

// rep is a report from instance on the fixture's current session.
func (f runFixture) rep(instance string) store.Reporter {
	return store.Reporter{WorkerID: f.worker, SessionID: f.session.ID, InstanceID: instance}
}

func newRunFixture(t *testing.T, s store.Store) runFixture {
	t.Helper()
	ctx := context.Background()
	f := runFixture{account: createAccount(t, s, ids.New(ids.Account)+"@example.com"), worker: createWorker(t, s)}
	if err := claim(s, f.worker, f.account.ID); err != nil {
		t.Fatal(err)
	}
	f.session = openSession(t, s, f.worker, t0)
	run, err := execution.NewAgentRun(execution.RunSpec{
		AccountID: f.account.ID, WorkerID: f.worker, AgentType: "claude-code",
		Workspace: execution.Workspace{RepoPath: "/srv/repo", BaseRef: "main"}, Task: "fix the flaky test",
		Limits: execution.Limits{WallClock: 30 * time.Minute, TokenLimit: 50_000, Policy: approval.PolicyAsk},
	}, t0)
	if err != nil {
		t.Fatal(err)
	}
	f.run = run
	if f.exec, err = execution.NewExecution(run, 1, t0); err != nil {
		t.Fatal(err)
	}
	f.exec.Isolation = execution.IsolationRunUser
	tx(t, s, func(tx store.Tx) error {
		if err := tx.InsertAgentRun(ctx, f.run); err != nil {
			return err
		}
		return tx.InsertExecution(ctx, f.exec)
	})
	return f
}

// openSession supersedes any open session of the worker with a new one, as
// a hello does.
func openSession(t *testing.T, s store.Store, workerID string, at time.Time) worker.Session {
	t.Helper()
	ss := newSession(workerID, at)
	tx(t, s, func(tx store.Tx) error {
		if _, err := tx.EndOpenSessions(context.Background(), workerID, worker.EndSuperseded, at); err != nil {
			return err
		}
		return tx.InsertSession(context.Background(), ss)
	})
	return ss
}

func report(s store.Store, id string, rep store.Reporter, r execution.Report) (execution.Execution, error) {
	var e execution.Execution
	err := s.InTx(context.Background(), func(tx store.Tx) error {
		var err error
		e, err = tx.ReportExecution(context.Background(), id, rep, r, t0.Add(time.Minute))
		return err
	})
	return e, err
}

func mustReport(t *testing.T, s store.Store, id string, rep store.Reporter, r execution.Report) execution.Execution {
	t.Helper()
	e, err := report(s, id, rep, r)
	if err != nil {
		t.Fatalf("report %T: %v", r, err)
	}
	return e
}

func acceptAndRun(t *testing.T, s store.Store, f runFixture) {
	t.Helper()
	mustReport(t, s, f.exec.ID, f.rep(accepting), execution.Accepted{InstanceID: accepting, WorktreePath: worktree, Branch: branchName})
	mustReport(t, s, f.exec.ID, f.rep(accepting), execution.Running{})
}

func getExec(t *testing.T, s store.Store, id string) execution.Execution {
	t.Helper()
	e, err := s.GetExecutionUnscoped(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// toolEvent is the event a worker numbers seq. variant changes its content.
func toolEvent(execID string, seq uint64, variant string) store.ExecutionEvent {
	return store.ExecutionEvent{Seq: seq, Event: events.New(events.ExecutionToolCallStarted, events.SubjectExecution, execID,
		t0.Add(time.Duration(seq)*time.Second), map[string]any{"title": "step " + variant, "seq": seq, "paths": []string{"a.go"}})}
}

func tool(execID string, seqs ...uint64) []store.ExecutionEvent {
	var out []store.ExecutionEvent
	for _, n := range seqs {
		out = append(out, toolEvent(execID, n, "v1"))
	}
	return out
}

func gapEvent(execID string, from, to uint64) store.ExecutionEvent {
	return store.ExecutionEvent{Seq: from, Gap: &execution.SeqRange{From: from, To: to},
		Event: events.New(events.ExecutionEventsDropped, events.SubjectExecution, execID, t0.Add(time.Hour), map[string]any{"reason": "buffer_full"})}
}

func ingest(s store.Store, id string, rep store.Reporter, evts ...store.ExecutionEvent) (store.EventIngest, error) {
	var res store.EventIngest
	err := s.InTx(context.Background(), func(tx store.Tx) error {
		var err error
		res, err = tx.AppendExecutionEvents(context.Background(), id, rep, evts...)
		return err
	})
	return res, err
}

func mustIngest(t *testing.T, s store.Store, id string, rep store.Reporter, evts ...store.ExecutionEvent) store.EventIngest {
	t.Helper()
	res, err := ingest(s, id, rep, evts...)
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}
	return res
}

func execEvents(t *testing.T, s store.Store, id string) []events.Event {
	t.Helper()
	got, err := s.ListEventsUnscoped(context.Background(), events.SubjectExecution, id)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func seqsOf(evts []events.Event) []uint64 {
	var out []uint64
	for _, e := range evts {
		out = append(out, e.SubjectSeq)
	}
	return out
}

func wantSeqs(t *testing.T, what string, got, want []uint64) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func testAgentRuns(t *testing.T, s store.Store) {
	ctx := context.Background()
	f := newRunFixture(t, s)

	got, err := s.GetAgentRun(ctx, f.run.ID, f.account.ID)
	if err != nil || !reflect.DeepEqual(got, f.run) {
		t.Fatalf("get by owner = %+v, %v; want %+v", got, err, f.run)
	}
	if got, err := s.GetAgentRunUnscoped(ctx, f.run.ID); err != nil || !reflect.DeepEqual(got, f.run) {
		t.Errorf("get by internal caller = %+v, %v", got, err)
	}
	if _, err := s.GetAgentRunUnscoped(ctx, ids.New(ids.AgentRun)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown run, unscoped: err = %v, want ErrNotFound", err)
	}
	if _, err := s.GetAgentRun(ctx, f.run.ID, ids.New(ids.Account)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("get by another account: err = %v, want ErrNotFound", err)
	}
	if _, err := s.GetAgentRun(ctx, f.run.ID, ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("get by no account: err = %v, want ErrNotFound", err)
	}

	// A second run, later, for the same account; and one for another.
	later := f.run
	later.ID, later.CreatedAt = ids.New(ids.AgentRun), t0.Add(time.Hour)
	other := newRunFixture(t, s)
	tx(t, s, func(tx store.Tx) error { return tx.InsertAgentRun(ctx, later) })
	list, err := s.ListAgentRuns(ctx, f.account.ID)
	if err != nil || len(list) != 2 || list[0].ID != later.ID || list[1].ID != f.run.ID {
		t.Errorf("list = %+v, %v; want [later, first]", list, err)
	}
	if none, err := s.ListAgentRuns(ctx, ""); err != nil || len(none) != 0 {
		t.Errorf("list by no account = %+v, %v; want none", none, err)
	}
	if theirs, err := s.ListAgentRuns(ctx, other.account.ID); err != nil || len(theirs) != 1 || theirs[0].ID != other.run.ID {
		t.Errorf("list by the other account = %+v, %v; want only its run", theirs, err)
	}

	// Placing a run on another account's worker, or an unknown one.
	onOther := f.run
	onOther.ID, onOther.WorkerID = ids.New(ids.AgentRun), other.worker
	err = s.InTx(ctx, func(tx store.Tx) error { return tx.InsertAgentRun(ctx, onOther) })
	if !errors.Is(err, store.ErrForbidden) {
		t.Errorf("run on another account's worker: err = %v, want ErrForbidden", err)
	}
	onOther.WorkerID = ids.New(ids.Worker)
	err = s.InTx(ctx, func(tx store.Tx) error { return tx.InsertAgentRun(ctx, onOther) })
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("run on an unknown worker: err = %v, want ErrNotFound", err)
	}

	// Cancel, then end, through the domain transitions.
	var want execution.AgentRun
	tx(t, s, func(tx store.Tx) error {
		r, err := tx.GetAgentRunForUpdate(ctx, f.run.ID)
		if err != nil {
			return err
		}
		r = r.RequestCancel(t0.Add(time.Minute))
		if r, err = r.End(execution.OutcomeCancelled, execution.StopCancelRequested, t0.Add(2*time.Minute)); err != nil {
			return err
		}
		want = r
		return tx.UpdateAgentRun(ctx, r)
	})
	if got, err := s.GetAgentRun(ctx, f.run.ID, f.account.ID); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("after update = %+v, %v; want %+v", got, err, want)
	}
}

func testExecutionInsert(t *testing.T, s store.Store) {
	ctx := context.Background()
	f := newRunFixture(t, s)
	if got := getExec(t, s, f.exec.ID); !reflect.DeepEqual(got, f.exec) {
		t.Errorf("get = %+v, want %+v", got, f.exec)
	}
	if got := getExec(t, s, f.exec.ID); got.Isolation != execution.IsolationRunUser {
		t.Errorf("isolation = %q, want %q", got.Isolation, execution.IsolationRunUser)
	}
	again, _ := execution.NewExecution(f.run, 1, t0)
	again.Isolation = execution.IsolationRunUser
	err := s.InTx(ctx, func(tx store.Tx) error { return tx.InsertExecution(ctx, again) })
	if !errors.Is(err, store.ErrConflict) {
		t.Errorf("second attempt 1: err = %v, want ErrConflict", err)
	}
	second, _ := execution.NewExecution(f.run, 2, t0.Add(time.Hour))
	err = s.InTx(ctx, func(tx store.Tx) error { return tx.InsertExecution(ctx, second) })
	if !errors.Is(err, execution.ErrInvalidExecution) {
		t.Errorf("an execution without an isolation: err = %v, want ErrInvalidExecution", err)
	}
	second.Isolation = execution.IsolationHost
	tx(t, s, func(tx store.Tx) error { return tx.InsertExecution(ctx, second) })
	if got := getExec(t, s, second.ID); got.Isolation != execution.IsolationHost {
		t.Errorf("isolation = %q, want %q", got.Isolation, execution.IsolationHost)
	}
	list, err := s.ListExecutions(ctx, f.run.ID, f.account.ID)
	if err != nil || len(list) != 2 || list[0].ID != f.exec.ID || list[1].ID != second.ID {
		t.Errorf("list = %+v, %v", list, err)
	}

	orphan := f.exec
	orphan.ID, orphan.RunID = ids.New(ids.Execution), ids.New(ids.AgentRun)
	if err := s.InTx(ctx, func(tx store.Tx) error { return tx.InsertExecution(ctx, orphan) }); err == nil {
		t.Error("execution of an unknown run: err = nil")
	}
	if _, err := s.GetExecution(ctx, ids.New(ids.Execution), f.account.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown execution: err = %v", err)
	}
	if _, err := s.GetExecutionUnscoped(ctx, ids.New(ids.Execution)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown execution, unscoped: err = %v", err)
	}
}

func testExecutionReports(t *testing.T, s store.Store) {
	f := newRunFixture(t, s)
	accepted := mustReport(t, s, f.exec.ID, f.rep(accepting), execution.Accepted{InstanceID: accepting, WorktreePath: worktree, Branch: branchName})
	if accepted.InstanceID != accepting || accepted.State != execution.StateAccepted || accepted.WorktreePath != worktree {
		t.Fatalf("accepted = %+v", accepted)
	}
	mustReport(t, s, f.exec.ID, f.rep(accepting), execution.Running{})

	// An illegal transition is refused and stores nothing.
	if _, err := report(s, f.exec.ID, f.rep(accepting), execution.Accepted{InstanceID: accepting}); !errors.Is(err, execution.ErrIllegalTransition) {
		t.Errorf("accept twice: err = %v, want ErrIllegalTransition", err)
	}
	end := execution.EndReport{
		Outcome: execution.OutcomeCancelled, StopReason: execution.StopCancelRequested,
		Termination: execution.TerminationUnverified, LeftoverPIDs: []int{4242, 4243},
		Usage: execution.Usage{InputTokens: 1200, OutputTokens: 340},
		Diff: &execution.DiffSummary{BaseCommit: "abc", HeadCommit: "def", FilesChanged: 2,
			LinesAdded: 10, LinesDeleted: 3, Bytes: 512, SHA256: "0f1e",
			Omitted: []execution.OmittedFile{{Path: "big.bin", Bytes: 67108864, Added: true}}},
	}
	ended := mustReport(t, s, f.exec.ID, f.rep(accepting), end)
	got := getExec(t, s, f.exec.ID)
	if !reflect.DeepEqual(got, ended) {
		t.Errorf("stored = %+v\nreturned = %+v", got, ended)
	}
	if got.State != execution.StateEnded || got.Outcome != execution.OutcomeCancelled || got.Termination != execution.TerminationUnverified ||
		!slices.Equal(got.LeftoverPIDs, []int{4242, 4243}) || got.Usage != end.Usage ||
		got.Diff == nil || len(got.Diff.Omitted) != 1 || got.Diff.Omitted[0].Path != "big.bin" ||
		got.Diff.Omitted[0].Bytes != 67108864 || !got.Diff.Omitted[0].Added ||
		got.AcceptedAt == nil || got.EndedAt == nil || got.ReceivedLate || got.RecoveringInstanceID != "" {
		t.Errorf("ended execution = %+v", got)
	}
}

// Only last_contiguous_seq + 1 is accepted.
func testEventsContiguous(t *testing.T, s store.Store) {
	f := newRunFixture(t, s)
	acceptAndRun(t, s, f)
	rep := f.rep(accepting)

	res := mustIngest(t, s, f.exec.ID, rep, tool(f.exec.ID, 1, 3)...)
	wantSeqs(t, "accepted", res.Accepted, []uint64{1})
	wantSeqs(t, "early", res.Early, []uint64{3})
	if res.LastContiguousSeq != 1 || getExec(t, s, f.exec.ID).LastContiguousSeq != 1 {
		t.Errorf("last = %d, want 1", res.LastContiguousSeq)
	}
	res = mustIngest(t, s, f.exec.ID, rep, tool(f.exec.ID, 2, 3, 4)...)
	wantSeqs(t, "accepted", res.Accepted, []uint64{2, 3, 4})
	if res.LastContiguousSeq != 4 {
		t.Errorf("last = %d, want 4", res.LastContiguousSeq)
	}
	got := execEvents(t, s, f.exec.ID)
	wantSeqs(t, "stored", seqsOf(got), []uint64{1, 2, 3, 4})
	if got[0].Type != events.ExecutionToolCallStarted || got[0].SubjectID != f.exec.ID || got[0].Payload["title"] != "step v1" {
		t.Errorf("stored event = %+v", got[0])
	}
	if _, err := ingest(s, f.exec.ID, rep, toolEvent(f.exec.ID, 0, "v1")); !errors.Is(err, execution.ErrInvalidSeq) {
		t.Errorf("seq 0: err = %v, want ErrInvalidSeq", err)
	}
}

// A gap event advances last_contiguous_seq past its range.
func testEventsGap(t *testing.T, s store.Store) {
	f := newRunFixture(t, s)
	acceptAndRun(t, s, f)
	evts := append(tool(f.exec.ID, 1, 2), gapEvent(f.exec.ID, 3, 7), toolEvent(f.exec.ID, 8, "v1"))
	res := mustIngest(t, s, f.exec.ID, f.rep(accepting), evts...)
	wantSeqs(t, "accepted", res.Accepted, []uint64{1, 2, 3, 8})
	if res.LastContiguousSeq != 8 {
		t.Errorf("last = %d, want 8", res.LastContiguousSeq)
	}
	got := execEvents(t, s, f.exec.ID)
	gap := got[2]
	if gap.Type != events.ExecutionEventsDropped || gap.SubjectSeq != 3 ||
		gap.Payload["covers_from"] != float64(3) || gap.Payload["covers_to"] != float64(7) || gap.Payload["reason"] != "buffer_full" {
		t.Errorf("gap = %+v", gap)
	}
	// A gap must carry the gap type, and only a gap may.
	wrong := gapEvent(f.exec.ID, 9, 9)
	wrong.Event.Type = events.ExecutionToolCallStarted
	if _, err := ingest(s, f.exec.ID, f.rep(accepting), wrong); !errors.Is(err, execution.ErrInvalidSeq) {
		t.Errorf("gap of the wrong type: err = %v", err)
	}
}

// A gap reaching past execution.MaxSeq is refused whole, and changes
// nothing: last_contiguous_seq + 1 never wraps, and every stored seq fits a
// bigint and a JSON number.
func testEventsSeqBound(t *testing.T, s store.Store) {
	f := newRunFixture(t, s)
	acceptAndRun(t, s, f)
	mustIngest(t, s, f.exec.ID, f.rep(accepting), tool(f.exec.ID, 1, 2)...)
	for _, to := range []uint64{execution.MaxSeq + 1, math.MaxInt64, math.MaxUint64} {
		_, err := ingest(s, f.exec.ID, f.rep(accepting), toolEvent(f.exec.ID, 3, "v1"), gapEvent(f.exec.ID, 4, to))
		if !errors.Is(err, execution.ErrInvalidSeq) {
			t.Errorf("gap to %d: err = %v, want ErrInvalidSeq", to, err)
		}
	}
	if _, err := ingest(s, f.exec.ID, f.rep(accepting), toolEvent(f.exec.ID, execution.MaxSeq+1, "v1")); !errors.Is(err, execution.ErrInvalidSeq) {
		t.Errorf("seq past MaxSeq: err = %v, want ErrInvalidSeq", err)
	}
	if e := getExec(t, s, f.exec.ID); e.LastContiguousSeq != 2 {
		t.Fatalf("a refused batch moved last to %d", e.LastContiguousSeq)
	}
	wantSeqs(t, "stored", seqsOf(execEvents(t, s, f.exec.ID)), []uint64{1, 2})

	// A gap up to MaxSeq itself is stored exactly; nothing can follow it.
	res := mustIngest(t, s, f.exec.ID, f.rep(accepting), gapEvent(f.exec.ID, 3, execution.MaxSeq))
	if res.LastContiguousSeq != execution.MaxSeq || getExec(t, s, f.exec.ID).LastContiguousSeq != execution.MaxSeq {
		t.Fatalf("gap to MaxSeq: %+v", res)
	}
	if g := execEvents(t, s, f.exec.ID)[2]; g.Payload["covers_to"] != float64(execution.MaxSeq) {
		t.Errorf("stored gap = %+v", g.Payload)
	}
	if _, err := ingest(s, f.exec.ID, f.rep(accepting), toolEvent(f.exec.ID, execution.MaxSeq+1, "v1")); !errors.Is(err, execution.ErrInvalidSeq) {
		t.Errorf("seq after MaxSeq: err = %v, want ErrInvalidSeq", err)
	}
}

// Commit, lost ack, compaction into a gap overlapping stored events,
// reconnect: stored events are kept and replay doesn't stall.
func testEventsLostAckCompaction(t *testing.T, s store.Store) {
	f := newRunFixture(t, s)
	acceptAndRun(t, s, f)
	mustIngest(t, s, f.exec.ID, f.rep(accepting), tool(f.exec.ID, 1, 2)...) // acked
	mustIngest(t, s, f.exec.ID, f.rep(accepting), tool(f.exec.ID, 3, 4, 5)...)
	before := execEvents(t, s, f.exec.ID) // the ack of 5 is lost

	// The worker compacts 3..7 into a gap and reconnects on a new session.
	f.session = openSession(t, s, f.worker, t0.Add(time.Minute))
	replay := append(tool(f.exec.ID, 2), gapEvent(f.exec.ID, 3, 7), toolEvent(f.exec.ID, 8, "v1"), toolEvent(f.exec.ID, 9, "v1"))
	res := mustIngest(t, s, f.exec.ID, f.rep(accepting), replay...)
	wantSeqs(t, "accepted", res.Accepted, []uint64{6, 8, 9})
	wantSeqs(t, "ignored", res.Ignored, []uint64{2})
	if res.LastContiguousSeq != 9 || len(res.IntegrityErrors) != 0 {
		t.Fatalf("replay stalled or erred: %+v", res)
	}
	after := execEvents(t, s, f.exec.ID)
	wantSeqs(t, "stored", seqsOf(after), []uint64{1, 2, 3, 4, 5, 6, 8, 9})
	if !reflect.DeepEqual(after[:5], before) {
		t.Errorf("stored events changed:\nbefore %+v\nafter  %+v", before, after[:5])
	}
	if g := after[5]; g.Type != events.ExecutionEventsDropped || g.Payload["covers_from"] != float64(6) || g.Payload["covers_to"] != float64(7) {
		t.Errorf("trimmed gap = %+v", g)
	}

	// The same replay again: everything is a repeat, nothing changes.
	res = mustIngest(t, s, f.exec.ID, f.rep(accepting), replay...)
	if len(res.Accepted) != 0 || len(res.IntegrityErrors) != 0 || res.LastContiguousSeq != 9 {
		t.Errorf("second replay = %+v", res)
	}
	// A seq inside the stored gap, sent again, is covered and ignored.
	res = mustIngest(t, s, f.exec.ID, f.rep(accepting), toolEvent(f.exec.ID, 7, "v1"))
	wantSeqs(t, "ignored", res.Ignored, []uint64{7})
	if e := getExec(t, s, f.exec.ID); e.IntegrityErrors != 0 || e.LastContiguousSeq != 9 {
		t.Errorf("execution = %+v", e)
	}
}

func testEventsIdenticalRepeat(t *testing.T, s store.Store) {
	f := newRunFixture(t, s)
	acceptAndRun(t, s, f)
	mustIngest(t, s, f.exec.ID, f.rep(accepting), tool(f.exec.ID, 1, 2)...)
	// Resent events get new ids; the content is what counts.
	res := mustIngest(t, s, f.exec.ID, f.rep(accepting), tool(f.exec.ID, 1, 2)...)
	wantSeqs(t, "ignored", res.Ignored, []uint64{1, 2})
	if len(res.Accepted)+len(res.IntegrityErrors) != 0 {
		t.Errorf("repeat = %+v", res)
	}
	if n := len(execEvents(t, s, f.exec.ID)); n != 2 {
		t.Errorf("%d events stored, want 2", n)
	}
}

func testEventsIntegrityError(t *testing.T, s store.Store) {
	f := newRunFixture(t, s)
	acceptAndRun(t, s, f)
	mustIngest(t, s, f.exec.ID, f.rep(accepting), tool(f.exec.ID, 1, 2)...)
	before := execEvents(t, s, f.exec.ID)

	res := mustIngest(t, s, f.exec.ID, f.rep(accepting), toolEvent(f.exec.ID, 1, "v2"), toolEvent(f.exec.ID, 3, "v1"))
	wantSeqs(t, "integrity errors", res.IntegrityErrors, []uint64{1})
	wantSeqs(t, "accepted", res.Accepted, []uint64{3})
	if e := getExec(t, s, f.exec.ID); e.IntegrityErrors != 1 || e.LastContiguousSeq != 3 {
		t.Errorf("execution = %+v, want 1 integrity error", e)
	}
	if after := execEvents(t, s, f.exec.ID); !reflect.DeepEqual(after[:2], before) {
		t.Errorf("accepted content was replaced: %+v", after[:2])
	}
	// A different time is different content too.
	changed := toolEvent(f.exec.ID, 2, "v1")
	changed.Event.OccurredAt = changed.Event.OccurredAt.Add(time.Millisecond)
	res = mustIngest(t, s, f.exec.ID, f.rep(accepting), changed)
	wantSeqs(t, "integrity errors", res.IntegrityErrors, []uint64{2})
	if e := getExec(t, s, f.exec.ID); e.IntegrityErrors != 2 {
		t.Errorf("integrity errors = %d, want 2", e.IntegrityErrors)
	}
}

// Two deliveries of the same events racing each other store them once.
func testEventsConcurrent(t *testing.T, s store.Store) {
	f := newRunFixture(t, s)
	acceptAndRun(t, s, f)
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		accs int
		errs []error
	)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := ingest(s, f.exec.ID, f.rep(accepting), tool(f.exec.ID, 1, 2, 3)...)
			mu.Lock()
			defer mu.Unlock()
			accs += len(res.Accepted)
			if err != nil {
				errs = append(errs, err)
			}
		}()
	}
	wg.Wait()
	if len(errs) != 0 || accs != 3 {
		t.Errorf("accepted %d events in all, errors %v; want 3, none", accs, errs)
	}
	wantSeqs(t, "stored", seqsOf(execEvents(t, s, f.exec.ID)), []uint64{1, 2, 3})
}

func testAppendEventsRefusesSeq(t *testing.T, s store.Store) {
	ctx := context.Background()
	e := events.New(events.ExecutionToolCallStarted, events.SubjectExecution, ids.New(ids.Execution), t0, nil)
	e.SubjectSeq = 1
	if err := s.InTx(ctx, func(tx store.Tx) error { return tx.AppendEvents(ctx, e) }); err == nil {
		t.Error("a numbered event through AppendEvents: err = nil")
	}
}

// A report from another worker, from a superseded connection of the same
// worker, or from another instance of it, is refused.
func testReportFencing(t *testing.T, s store.Store) {
	f := newRunFixture(t, s)
	other := newRunFixture(t, s) // another worker, with its own open session
	refused := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, execution.ErrReportRefused) {
			t.Errorf("%s: err = %v, want ErrReportRefused", what, err)
		}
	}

	_, err := report(s, f.exec.ID, other.rep(accepting), execution.Accepted{InstanceID: accepting})
	refused("accept from another worker", err)
	_, err = report(s, f.exec.ID, f.rep(accepting), execution.Accepted{WorktreePath: worktree})
	refused("an accept naming no accepting instance", err)
	mustReport(t, s, f.exec.ID, f.rep(accepting), execution.Accepted{InstanceID: accepting, WorktreePath: worktree})

	_, err = report(s, f.exec.ID, other.rep(accepting), execution.Running{})
	refused("report from another worker", err)
	_, err = ingest(s, f.exec.ID, other.rep(accepting), tool(f.exec.ID, 1)...)
	refused("events from another worker", err)

	_, err = report(s, f.exec.ID, f.rep(restarted), execution.Running{})
	refused("report from another instance", err)
	_, err = ingest(s, f.exec.ID, f.rep(restarted), tool(f.exec.ID, 1)...)
	refused("events from another instance", err)

	// The same instance reconnects: the old connection is superseded.
	old := f.rep(accepting)
	f.session = openSession(t, s, f.worker, t0.Add(time.Minute))
	_, err = report(s, f.exec.ID, old, execution.Running{})
	refused("report on a superseded connection", err)
	_, err = ingest(s, f.exec.ID, old, tool(f.exec.ID, 1)...)
	refused("events on a superseded connection", err)
	unknown := f.rep(accepting)
	unknown.SessionID = ids.New(ids.WorkerSession)
	_, err = ingest(s, f.exec.ID, unknown, tool(f.exec.ID, 1)...)
	refused("events on an unknown connection", err)

	// A reconnect keeps its executions: the accepting instance on its new
	// connection is heard.
	mustReport(t, s, f.exec.ID, f.rep(accepting), execution.Running{})
	if res := mustIngest(t, s, f.exec.ID, f.rep(accepting), tool(f.exec.ID, 1)...); len(res.Accepted) != 1 {
		t.Errorf("events after reconnect = %+v", res)
	}
	if e := getExec(t, s, f.exec.ID); e.State != execution.StateRunning || e.LastContiguousSeq != 1 {
		t.Errorf("refused reports changed the execution: %+v", e)
	}
	if _, err := report(s, ids.New(ids.Execution), f.rep(accepting), execution.Running{}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown execution: err = %v, want ErrNotFound", err)
	}
}

// The accepting instance's acceptance never reached the control plane, and
// a restarted instance answers the re-sent dispatch from its record: the
// record's instance is the writer, and the restarted one gets only the
// recovery end report (failure model F12).
func testAcceptanceRelayed(t *testing.T, s store.Store) {
	f := newRunFixture(t, s)
	f.session = openSession(t, s, f.worker, t0.Add(5*time.Minute))
	got := mustReport(t, s, f.exec.ID, f.rep(restarted), execution.Accepted{InstanceID: accepting, WorktreePath: worktree})
	if stored := getExec(t, s, f.exec.ID); !reflect.DeepEqual(got, stored) || stored.InstanceID != accepting ||
		stored.State != execution.StateAccepted || stored.RecoveringInstanceID != "" {
		t.Fatalf("after a relayed accept: %+v", stored)
	}
	refused := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, execution.ErrReportRefused) {
			t.Errorf("%s: err = %v, want ErrReportRefused", what, err)
		}
	}
	_, err := ingest(s, f.exec.ID, f.rep(restarted), tool(f.exec.ID, 1)...)
	refused("events from the relaying instance", err)
	_, err = report(s, f.exec.ID, f.rep(restarted), execution.Running{})
	refused("a state report from the relaying instance", err)

	end := execution.EndReport{Outcome: execution.OutcomeFailed, StopReason: execution.StopWorkerRestarted,
		Termination: execution.TerminationVerified}
	mustReport(t, s, f.exec.ID, f.rep(restarted), end)
	if stored := getExec(t, s, f.exec.ID); stored.RecoveringInstanceID != restarted || stored.InstanceID != accepting ||
		stored.State != execution.StateEnded {
		t.Fatalf("after the recovery end: %+v", stored)
	}
	different := end
	different.Termination = execution.TerminationUnverified
	_, err = report(s, f.exec.ID, f.rep(restarted), different)
	refused("a second, different end from the relaying instance", err)
	stored := getExec(t, s, f.exec.ID)
	if again := mustReport(t, s, f.exec.ID, f.rep(restarted), end); !reflect.DeepEqual(again, stored) {
		t.Errorf("an identical end from the relaying instance changed it: %+v", again)
	}
}

// One recovery end report from a restarted instance is accepted and recorded
// as the recovering instance; a second, different one, or any event from
// it, is refused (failure model F12). Identical repeats of it, from it or a
// later instance, change nothing (D-064).
func testRecoveryEndReport(t *testing.T, s store.Store) {
	f := newRunFixture(t, s)
	acceptAndRun(t, s, f)
	mustIngest(t, s, f.exec.ID, f.rep(accepting), tool(f.exec.ID, 1, 2)...)

	// The worker crashed; its restarted process gets in on a new session.
	f.session = openSession(t, s, f.worker, t0.Add(5*time.Minute))
	refused := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, execution.ErrReportRefused) {
			t.Errorf("%s: err = %v, want ErrReportRefused", what, err)
		}
	}
	_, err := ingest(s, f.exec.ID, f.rep(restarted), tool(f.exec.ID, 3)...)
	refused("events from the restarted instance", err)
	_, err = report(s, f.exec.ID, f.rep(restarted), execution.Stopping{})
	refused("a state report from the restarted instance", err)

	end := execution.EndReport{Outcome: execution.OutcomeLimitReached, StopReason: execution.StopWallClock,
		Termination: execution.TerminationVerified}
	got := mustReport(t, s, f.exec.ID, f.rep(restarted), end)
	stored := getExec(t, s, f.exec.ID)
	if !reflect.DeepEqual(got, stored) || stored.RecoveringInstanceID != restarted || stored.InstanceID != accepting ||
		stored.State != execution.StateEnded || stored.Outcome != execution.OutcomeLimitReached {
		t.Fatalf("after recovery: %+v", stored)
	}

	different := end
	different.Outcome, different.StopReason = execution.OutcomeFailed, execution.StopWorkerRestarted
	_, err = report(s, f.exec.ID, f.rep(restarted), different)
	refused("a second, different recovery end report", err)
	_, err = ingest(s, f.exec.ID, f.rep(restarted), tool(f.exec.ID, 3)...)
	refused("events from the recovering instance", err)
	_, err = report(s, f.exec.ID, f.rep(thirdCopy), different)
	refused("a different end report from a third instance", err)
	if e := getExec(t, s, f.exec.ID); !reflect.DeepEqual(e, stored) {
		t.Errorf("refused reports changed the execution: %+v", e)
	}
	// D-064: the same end again, from the recovering instance (its ack was
	// lost) or a later one relaying it, is taken and changes nothing.
	for _, inst := range []string{restarted, thirdCopy} {
		if got, err := report(s, f.exec.ID, f.rep(inst), end); err != nil || !reflect.DeepEqual(got, stored) {
			t.Errorf("identical end from %s: %+v, %v; want no change", inst, got, err)
		}
	}
	if e := getExec(t, s, f.exec.ID); !reflect.DeepEqual(e, stored) {
		t.Errorf("identical repeats changed the execution: %+v", e)
	}

	// Reports from the accepting instance work as before: its buffered
	// events are still accepted.
	if res := mustIngest(t, s, f.exec.ID, f.rep(accepting), tool(f.exec.ID, 3)...); len(res.Accepted) != 1 {
		t.Errorf("events from the accepting instance after recovery = %+v", res)
	}
}

// D-064: the accepting instance's end, repeated by it on a new connection
// (its end_recorded was lost) or relayed unchanged by a restarted
// instance, is taken and changes nothing; the relay does not make the
// restarted instance the recovering one. A different end from either is
// not applied.
func testIdenticalEndRepeats(t *testing.T, s store.Store) {
	f := newRunFixture(t, s)
	acceptAndRun(t, s, f)
	end := execution.EndReport{Outcome: execution.OutcomeSucceeded, StopReason: execution.StopCompleted,
		Termination: execution.TerminationVerified, Usage: execution.Usage{InputTokens: 5},
		Diff: &execution.DiffSummary{BaseCommit: "abc", SHA256: "ff"}}
	stored := mustReport(t, s, f.exec.ID, f.rep(accepting), end)

	f.session = openSession(t, s, f.worker, t0.Add(2*time.Minute))
	if got, err := report(s, f.exec.ID, f.rep(accepting), end); err != nil || !reflect.DeepEqual(got, stored) {
		t.Errorf("the accepting instance's end again: %+v, %v; want no change", got, err)
	}
	f.session = openSession(t, s, f.worker, t0.Add(5*time.Minute))
	if got, err := report(s, f.exec.ID, f.rep(restarted), end); err != nil || !reflect.DeepEqual(got, stored) {
		t.Errorf("the end relayed by a restarted instance: %+v, %v; want no change", got, err)
	}
	different := end
	different.Diff = nil
	for _, inst := range []string{accepting, restarted} {
		if _, err := report(s, f.exec.ID, f.rep(inst), different); err == nil {
			t.Errorf("a different end from %s was applied", inst)
		}
	}
	if e := getExec(t, s, f.exec.ID); !reflect.DeepEqual(e, stored) || e.RecoveringInstanceID != "" {
		t.Errorf("repeats changed the execution: %+v", e)
	}
	// Still fenced by connection: the same end on a superseded session is
	// refused.
	old := f.rep(restarted)
	f.session = openSession(t, s, f.worker, t0.Add(6*time.Minute))
	if _, err := report(s, f.exec.ID, old, end); !errors.Is(err, execution.ErrReportRefused) {
		t.Errorf("an identical end on a superseded connection: err = %v, want ErrReportRefused", err)
	}
}

// After lost, the worker's late events and end report are accepted and
// marked received_late, and the true outcome replaces lost.
func testLateReports(t *testing.T, s store.Store) {
	ctx := context.Background()
	f := newRunFixture(t, s)
	acceptAndRun(t, s, f)
	var lost execution.Execution
	tx(t, s, func(tx store.Tx) error {
		var err error
		lost, err = tx.MarkExecutionLost(ctx, f.exec.ID, t0.Add(40*time.Minute))
		return err
	})
	if lost.Outcome != execution.OutcomeLost || lost.Termination != execution.TerminationUnverified || lost.ReceivedLate {
		t.Fatalf("lost = %+v", lost)
	}
	err := s.InTx(ctx, func(tx store.Tx) error { _, err := tx.MarkExecutionLost(ctx, f.exec.ID, t0); return err })
	if !errors.Is(err, execution.ErrIllegalTransition) {
		t.Errorf("lost twice: err = %v", err)
	}

	mustIngest(t, s, f.exec.ID, f.rep(accepting), tool(f.exec.ID, 1, 2)...)
	if e := getExec(t, s, f.exec.ID); !e.ReceivedLate || e.Outcome != execution.OutcomeLost || e.LastContiguousSeq != 2 {
		t.Errorf("after late events: %+v", e)
	}
	mustReport(t, s, f.exec.ID, f.rep(accepting), execution.EndReport{
		Outcome: execution.OutcomeSucceeded, StopReason: execution.StopCompleted, Termination: execution.TerminationVerified})
	if e := getExec(t, s, f.exec.ID); e.Outcome != execution.OutcomeSucceeded || !e.ReceivedLate || e.Termination != execution.TerminationVerified {
		t.Errorf("after late end: %+v", e)
	}
}

func testApprovalRequests(t *testing.T, s store.Store) {
	ctx := context.Background()
	f := newRunFixture(t, s)
	call := approval.ToolCall{Title: "go test ./...", Kind: approval.KindExecute, Paths: []string{"go"}}
	req, err := approval.NewRequest(ids.New(ids.ApprovalRequest), f.exec.ID, call, t0, t0.Add(30*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	insert := func(rep store.Reporter, r approval.Request) error {
		return s.InTx(ctx, func(tx store.Tx) error { return tx.InsertApprovalRequest(ctx, rep, r) })
	}
	decide := func(rep store.Reporter, o approval.Outcome, by approval.Decider) (approval.Request, error) {
		var got approval.Request
		err := s.InTx(ctx, func(tx store.Tx) error {
			var err error
			got, err = tx.DecideApprovalRequest(ctx, rep, req.ID, o, by, t0.Add(2*time.Minute))
			return err
		})
		return got, err
	}

	if err := insert(f.rep(accepting), req); !errors.Is(err, execution.ErrReportRefused) {
		t.Errorf("request before acceptance: err = %v, want ErrReportRefused", err)
	}
	acceptAndRun(t, s, f)
	if err := insert(f.rep(restarted), req); !errors.Is(err, execution.ErrReportRefused) {
		t.Errorf("request from another instance: err = %v, want ErrReportRefused", err)
	}
	if err := insert(f.rep(accepting), req); err != nil {
		t.Fatal(err)
	}
	if err := insert(f.rep(accepting), req); !errors.Is(err, store.ErrConflict) {
		t.Errorf("same request twice: err = %v, want ErrConflict", err)
	}
	if got, err := s.GetApprovalRequest(ctx, req.ID, f.account.ID); err != nil || !reflect.DeepEqual(got, req) {
		t.Errorf("get = %+v, %v; want %+v", got, err, req)
	}

	if _, err := decide(f.rep(restarted), approval.OutcomeAllowed, approval.ByAccount(f.account.ID)); !errors.Is(err, execution.ErrReportRefused) {
		t.Errorf("answer from another instance: err = %v, want ErrReportRefused", err)
	}
	decided, err := decide(f.rep(accepting), approval.OutcomeAllowed, approval.ByAccount(f.account.ID))
	if err != nil {
		t.Fatal(err)
	}
	if decided.Outcome != approval.OutcomeAllowed || decided.DecidedBy != approval.ByAccount(f.account.ID) || decided.DecidedAt == nil {
		t.Errorf("decided = %+v", decided)
	}
	if _, err := decide(f.rep(accepting), approval.OutcomeDenied, approval.ByPolicy()); !errors.Is(err, approval.ErrAlreadyDecided) {
		t.Errorf("decide twice: err = %v, want ErrAlreadyDecided", err)
	}

	expiring, _ := approval.NewRequest(ids.New(ids.ApprovalRequest), f.exec.ID,
		approval.ToolCall{Title: "fetch", Kind: "teleport"}, t0.Add(time.Minute), t0.Add(31*time.Minute))
	if err := insert(f.rep(accepting), expiring); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListApprovalRequests(ctx, f.exec.ID, f.account.ID)
	if err != nil || len(list) != 2 || !reflect.DeepEqual(list[0], decided) || list[1].ID != expiring.ID ||
		list[1].Call.Kind != "teleport" || list[1].Call.Paths != nil {
		t.Errorf("list = %+v, %v", list, err)
	}
	if _, err := s.GetApprovalRequest(ctx, ids.New(ids.ApprovalRequest), f.account.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown request: err = %v", err)
	}
}

// newApproval is a pending request on the fixture's execution.
func newApproval(t *testing.T, f runFixture, askedAt time.Time) approval.Request {
	t.Helper()
	call := approval.ToolCall{Title: "rm -rf build", Kind: approval.KindDelete, Paths: []string{"build"}}
	r, err := approval.NewRequest(ids.New(ids.ApprovalRequest), f.exec.ID, call, askedAt, askedAt.Add(30*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func insertApproval(s store.Store, rep store.Reporter, r approval.Request) error {
	return s.InTx(context.Background(), func(tx store.Tx) error { return tx.InsertApprovalRequest(context.Background(), rep, r) })
}

func decideApproval(s store.Store, rep store.Reporter, id string, o approval.Outcome, by approval.Decider) (approval.Request, error) {
	var got approval.Request
	err := s.InTx(context.Background(), func(tx store.Tx) error {
		var err error
		got, err = tx.DecideApprovalRequest(context.Background(), rep, id, o, by, t0.Add(2*time.Minute))
		return err
	})
	return got, err
}

// A worker stores a request as asked, never as already answered: an answer
// goes through DecideApprovalRequest, which checks who gave it.
func testApprovalInsertedPending(t *testing.T, s store.Store) {
	ctx := context.Background()
	f := newRunFixture(t, s)
	other := newRunFixture(t, s)
	acceptAndRun(t, s, f)
	at := t0.Add(time.Minute)
	cases := []struct {
		name string
		mod  func(*approval.Request)
	}{
		{"allowed by another account", func(r *approval.Request) {
			r.Outcome, r.DecidedBy, r.DecidedAt = approval.OutcomeAllowed, approval.ByAccount(other.account.ID), &at
		}},
		{"allowed by its own account", func(r *approval.Request) {
			r.Outcome, r.DecidedBy, r.DecidedAt = approval.OutcomeAllowed, approval.ByAccount(f.account.ID), &at
		}},
		{"denied by policy", func(r *approval.Request) {
			r.Outcome, r.DecidedBy, r.DecidedAt = approval.OutcomeDenied, approval.ByPolicy(), &at
		}},
		{"expired", func(r *approval.Request) { r.Outcome, r.DecidedAt = approval.OutcomeExpired, &at }},
		{"a decider only", func(r *approval.Request) { r.DecidedBy = approval.ByAccount(other.account.ID) }},
		{"a decision time only", func(r *approval.Request) { r.DecidedAt = &at }},
	}
	for _, c := range cases {
		r := newApproval(t, f, t0)
		c.mod(&r)
		if err := insertApproval(s, f.rep(accepting), r); !errors.Is(err, approval.ErrInvalidRequest) {
			t.Errorf("insert %s: err = %v, want ErrInvalidRequest", c.name, err)
		}
		if got, err := s.GetApprovalRequest(ctx, r.ID, f.account.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("insert %s stored %+v (err %v)", c.name, got, err)
		}
	}
	pending := newApproval(t, f, t0)
	if err := insertApproval(s, f.rep(accepting), pending); err != nil {
		t.Fatalf("pending request: %v", err)
	}
}

// An answer can name only the account that created the run: a worker
// cannot record a person of another account, or an unknown one, as having
// decided.
func testApprovalDecider(t *testing.T, s store.Store) {
	ctx := context.Background()
	f := newRunFixture(t, s)
	other := newRunFixture(t, s)
	acceptAndRun(t, s, f)
	acceptAndRun(t, s, other)
	req := newApproval(t, f, t0)
	if err := insertApproval(s, f.rep(accepting), req); err != nil {
		t.Fatal(err)
	}

	for name, by := range map[string]approval.Decider{
		"another account":    approval.ByAccount(other.account.ID),
		"an unknown account": approval.ByAccount(ids.New(ids.Account)),
	} {
		if _, err := decideApproval(s, f.rep(accepting), req.ID, approval.OutcomeAllowed, by); !errors.Is(err, store.ErrForbidden) {
			t.Errorf("allowed by %s: err = %v, want ErrForbidden", name, err)
		}
	}
	// Another account's worker can't answer it at all, even naming itself.
	if _, err := decideApproval(s, other.rep(accepting), req.ID, approval.OutcomeAllowed,
		approval.ByAccount(other.account.ID)); !errors.Is(err, execution.ErrReportRefused) {
		t.Errorf("answer from another account's worker: err = %v, want ErrReportRefused", err)
	}
	if got, err := s.GetApprovalRequest(ctx, req.ID, f.account.ID); err != nil || !reflect.DeepEqual(got, req) {
		t.Fatalf("refused answers changed the request: %+v, %v", got, err)
	}

	got, err := decideApproval(s, f.rep(accepting), req.ID, approval.OutcomeDenied, approval.ByAccount(f.account.ID))
	if err != nil || got.DecidedBy != approval.ByAccount(f.account.ID) || got.Outcome != approval.OutcomeDenied {
		t.Errorf("denied by the run's account = %+v, %v", got, err)
	}
	byPolicy := newApproval(t, f, t0.Add(time.Minute))
	if err := insertApproval(s, f.rep(accepting), byPolicy); err != nil {
		t.Fatal(err)
	}
	if _, err := decideApproval(s, f.rep(accepting), byPolicy.ID, approval.OutcomeAllowed, approval.ByPolicy()); err != nil {
		t.Errorf("allowed by policy: %v", err)
	}
}

// The control plane closes what a worker can no longer answer: every
// pending request of the execution becomes cancelled, with no decider;
// answered ones, and other executions' requests, are left alone; a second
// close finds nothing; and the worker's answer afterwards is refused as
// already decided.
func testApprovalsClosed(t *testing.T, s store.Store) {
	ctx := context.Background()
	f := newRunFixture(t, s)
	other := newRunFixture(t, s)
	acceptAndRun(t, s, f)
	acceptAndRun(t, s, other)
	answered := newApproval(t, f, t0)
	first := newApproval(t, f, t0.Add(time.Minute))
	second := newApproval(t, f, t0.Add(2*time.Minute))
	elsewhere := newApproval(t, other, t0)
	for _, r := range []approval.Request{answered, first, second} {
		if err := insertApproval(s, f.rep(accepting), r); err != nil {
			t.Fatal(err)
		}
	}
	if err := insertApproval(s, other.rep(accepting), elsewhere); err != nil {
		t.Fatal(err)
	}
	allowed, err := decideApproval(s, f.rep(accepting), answered.ID, approval.OutcomeAllowed, approval.ByPolicy())
	if err != nil {
		t.Fatal(err)
	}

	at := t0.Add(10 * time.Minute)
	closeAll := func(id string) ([]approval.Request, error) {
		var got []approval.Request
		err := s.InTx(ctx, func(tx store.Tx) error {
			var err error
			got, err = tx.CloseApprovalRequests(ctx, id, at)
			return err
		})
		return got, err
	}
	closed, err := closeAll(f.exec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(closed) != 2 || closed[0].ID != first.ID || closed[1].ID != second.ID {
		t.Fatalf("closed %+v, want the two pending requests, oldest first", closed)
	}
	for _, c := range closed {
		if c.Outcome != approval.OutcomeCancelled || c.DecidedBy != (approval.Decider{}) || c.DecidedAt == nil || !c.DecidedAt.Equal(at) {
			t.Errorf("closed request %+v, want cancelled at %s by nobody", c, at)
		}
		if got, err := s.GetApprovalRequest(ctx, c.ID, f.account.ID); err != nil || !reflect.DeepEqual(got, c) {
			t.Errorf("stored %+v, %v; returned %+v", got, err, c)
		}
	}
	if got, err := s.GetApprovalRequest(ctx, answered.ID, f.account.ID); err != nil || !reflect.DeepEqual(got, allowed) {
		t.Errorf("an answered request changed: %+v, %v", got, err)
	}
	if got, err := s.GetApprovalRequest(ctx, elsewhere.ID, other.account.ID); err != nil || !got.Pending() {
		t.Errorf("another execution's request changed: %+v, %v", got, err)
	}
	if again, err := closeAll(f.exec.ID); err != nil || len(again) != 0 {
		t.Errorf("second close = %+v, %v; want nothing", again, err)
	}
	if _, err := decideApproval(s, f.rep(accepting), first.ID, approval.OutcomeAllowed, approval.ByAccount(f.account.ID)); !errors.Is(err, approval.ErrAlreadyDecided) {
		t.Errorf("the worker's answer after the close: err = %v, want ErrAlreadyDecided", err)
	}
	if _, err := closeAll(ids.New(ids.Execution)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown execution: err = %v, want ErrNotFound", err)
	}
}

// The control plane records a worker's approval_asked and approval_answered
// in the event's own transaction: a repeated request (ErrConflict) or an
// answer to an answered one (ErrAlreadyDecided) must leave that
// transaction usable, and the transaction sees its own ledger appends.
func testApprovalWritesInEventTx(t *testing.T, s store.Store) {
	ctx := context.Background()
	f := newRunFixture(t, s)
	acceptAndRun(t, s, f)
	req := newApproval(t, f, t0)
	if err := insertApproval(s, f.rep(accepting), req); err != nil {
		t.Fatal(err)
	}
	if _, err := decideApproval(s, f.rep(accepting), req.ID, approval.OutcomeAllowed, approval.ByPolicy()); err != nil {
		t.Fatal(err)
	}
	intent := events.New(events.ExecutionApprovalDecisionRequested, events.SubjectExecution, f.exec.ID, t0.Add(time.Minute),
		map[string]any{"approval_request_id": req.ID, "decision": "deny", "account_id": f.account.ID})
	err := s.InTx(ctx, func(tx store.Tx) error {
		if _, err := tx.AppendExecutionEvents(ctx, f.exec.ID, f.rep(accepting), toolEvent(f.exec.ID, 1, "a")); err != nil {
			return err
		}
		if err := tx.InsertApprovalRequest(ctx, f.rep(accepting), req); !errors.Is(err, store.ErrConflict) {
			t.Errorf("repeat insert: err = %v, want ErrConflict", err)
		}
		if _, err := tx.DecideApprovalRequest(ctx, f.rep(accepting), req.ID, approval.OutcomeDenied, approval.ByPolicy(), t0); !errors.Is(err, approval.ErrAlreadyDecided) {
			t.Errorf("answer an answered request: err = %v, want ErrAlreadyDecided", err)
		}
		if err := tx.AppendEvents(ctx, intent); err != nil {
			return err
		}
		got, err := tx.ListSubjectEvents(ctx, events.SubjectExecution, f.exec.ID)
		if err != nil {
			return err
		}
		if len(got) != 2 || got[0].SubjectSeq != 1 || got[1].ID != intent.ID {
			t.Errorf("the transaction sees %+v, want its own two appends", got)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("the transaction failed after the refused writes: %v", err)
	}
	if got := execEvents(t, s, f.exec.ID); len(got) != 2 {
		t.Fatalf("committed %d events, want 2", len(got))
	}
}

// Execution, approval and execution event reads show an account only its
// own runs' rows:
// another account's are not found, as an unknown id is, and an empty
// account sees nothing. The unscoped read is for the control plane's own
// paths.
func testRunReadsScoped(t *testing.T, s store.Store) {
	ctx := context.Background()
	f := newRunFixture(t, s)
	other := newRunFixture(t, s)
	acceptAndRun(t, s, f)
	req := newApproval(t, f, t0)
	if err := insertApproval(s, f.rep(accepting), req); err != nil {
		t.Fatal(err)
	}
	mustIngest(t, s, f.exec.ID, f.rep(accepting), tool(f.exec.ID, 1, 2)...)
	evts := execEvents(t, s, f.exec.ID)
	exec := getExec(t, s, f.exec.ID)

	if got, err := s.GetExecution(ctx, f.exec.ID, f.account.ID); err != nil || !reflect.DeepEqual(got, exec) {
		t.Errorf("get execution by its account = %+v, %v; want %+v", got, err, exec)
	}
	if got, err := s.ListExecutions(ctx, f.run.ID, f.account.ID); err != nil || len(got) != 1 || !reflect.DeepEqual(got[0], exec) {
		t.Errorf("list executions by its account = %+v, %v", got, err)
	}
	if got, err := s.GetApprovalRequest(ctx, req.ID, f.account.ID); err != nil || !reflect.DeepEqual(got, req) {
		t.Errorf("get approval by its account = %+v, %v; want %+v", got, err, req)
	}
	if got, err := s.ListApprovalRequests(ctx, f.exec.ID, f.account.ID); err != nil || len(got) != 1 || !reflect.DeepEqual(got[0], req) {
		t.Errorf("list approvals by its account = %+v, %v", got, err)
	}
	if got, err := s.ListExecutionEvents(ctx, f.exec.ID, f.account.ID); err != nil || len(evts) != 2 || !reflect.DeepEqual(got, evts) {
		t.Errorf("list events by its account = %+v, %v; want %+v", got, err, evts)
	}

	for name, acct := range map[string]string{"another account": other.account.ID, "no account": ""} {
		if got, err := s.GetExecution(ctx, f.exec.ID, acct); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("get execution by %s = %+v, %v; want ErrNotFound", name, got, err)
		}
		if got, err := s.ListExecutions(ctx, f.run.ID, acct); err != nil || len(got) != 0 {
			t.Errorf("list executions by %s = %+v, %v; want none", name, got, err)
		}
		if got, err := s.GetApprovalRequest(ctx, req.ID, acct); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("get approval by %s = %+v, %v; want ErrNotFound", name, got, err)
		}
		if got, err := s.ListApprovalRequests(ctx, f.exec.ID, acct); err != nil || len(got) != 0 {
			t.Errorf("list approvals by %s = %+v, %v; want none", name, got, err)
		}
		if got, err := s.ListExecutionEvents(ctx, f.exec.ID, acct); err != nil || len(got) != 0 {
			t.Errorf("list events by %s = %+v, %v; want none", name, got, err)
		}
	}
	// The other account still sees its own run.
	if got, err := s.ListExecutions(ctx, other.run.ID, other.account.ID); err != nil || len(got) != 1 || got[0].ID != other.exec.ID {
		t.Errorf("other account's own executions = %+v, %v", got, err)
	}
	if got, err := s.GetExecutionUnscoped(ctx, other.exec.ID); err != nil || got.ID != other.exec.ID {
		t.Errorf("unscoped get = %+v, %v", got, err)
	}
}

// anotherRun is a second run of f's account on f's worker, with task, its
// execution accepted and running.
func anotherRun(t *testing.T, s store.Store, f runFixture, task string) runFixture {
	t.Helper()
	run, err := execution.NewAgentRun(execution.RunSpec{
		AccountID: f.account.ID, WorkerID: f.worker, AgentType: "claude-code",
		Workspace: execution.Workspace{RepoPath: "/srv/repo", BaseRef: "main"}, Task: task,
		Limits: execution.Limits{WallClock: 30 * time.Minute, Policy: approval.PolicyAsk},
	}, t0)
	if err != nil {
		t.Fatal(err)
	}
	g := f
	g.run = run
	if g.exec, err = execution.NewExecution(run, 1, t0); err != nil {
		t.Fatal(err)
	}
	g.exec.Isolation = execution.IsolationRunUser
	tx(t, s, func(tx store.Tx) error {
		if err := tx.InsertAgentRun(context.Background(), g.run); err != nil {
			return err
		}
		return tx.InsertExecution(context.Background(), g.exec)
	})
	acceptAndRun(t, s, g)
	return g
}

// The owner's inbox lists, across all the account's runs, the requests
// that still wait for an answer: not answered, not expired, and of an
// execution that has not ended. Oldest first, ties by id, capped; another
// account's are never listed, and an empty account sees none.
func testPendingApprovals(t *testing.T, s store.Store) {
	ctx := context.Background()
	f := newRunFixture(t, s)
	other := newRunFixture(t, s)
	acceptAndRun(t, s, f)
	acceptAndRun(t, s, other)
	second := anotherRun(t, s, f, "update the changelog")
	ended := anotherRun(t, s, f, "an ended run")

	insert := func(g runFixture, r approval.Request) approval.Request {
		t.Helper()
		if err := insertApproval(s, g.rep(accepting), r); err != nil {
			t.Fatal(err)
		}
		got, err := s.GetApprovalRequest(ctx, r.ID, g.account.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	oldest := insert(f, newApproval(t, f, t0))
	answered := insert(f, newApproval(t, f, t0.Add(time.Minute)))
	if _, err := decideApproval(s, f.rep(accepting), answered.ID, approval.OutcomeDenied, approval.ByPolicy()); err != nil {
		t.Fatal(err)
	}
	expiring, err := approval.NewRequest(ids.New(ids.ApprovalRequest), f.exec.ID,
		approval.ToolCall{Title: "curl example.com", Kind: approval.KindFetch}, t0.Add(2*time.Minute), t0.Add(5*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	expiring = insert(f, expiring)
	onSecond := insert(second, newApproval(t, second, t0.Add(3*time.Minute)))
	// Asked at the same time: by id.
	tieA := insert(second, newApproval(t, second, t0.Add(4*time.Minute)))
	tieB := insert(f, newApproval(t, f, t0.Add(4*time.Minute)))
	if tieB.ID < tieA.ID {
		tieA, tieB = tieB, tieA
	}
	insert(ended, newApproval(t, ended, t0.Add(time.Minute)))
	mustReport(t, s, ended.exec.ID, ended.rep(accepting), execution.EndReport{
		Outcome: execution.OutcomeSucceeded, StopReason: execution.StopCompleted, Termination: execution.TerminationVerified})
	elsewhere := insert(other, newApproval(t, other, t0))

	runOf := map[string]execution.AgentRun{f.exec.ID: f.run, second.exec.ID: second.run, other.exec.ID: other.run}
	check := func(name string, got []store.PendingApproval, err error, want ...approval.Request) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(got) != len(want) {
			t.Fatalf("%s: %d requests %+v, want %d", name, len(got), got, len(want))
		}
		for i, w := range want {
			run := runOf[w.ExecutionID]
			if g := got[i]; !reflect.DeepEqual(g.Request, w) || g.RunID != run.ID || g.RunTask != run.Task {
				t.Errorf("%s: [%d] = %+v, want %+v of run %s (%q)", name, i, g, w, run.ID, run.Task)
			}
		}
	}

	now := t0.Add(10 * time.Minute)
	got, err := s.ListPendingApprovalRequests(ctx, f.account.ID, now, 200)
	check("the account's", got, err, oldest, onSecond, tieA, tieB)
	got, err = s.ListPendingApprovalRequests(ctx, f.account.ID, now, 2)
	check("capped at 2", got, err, oldest, onSecond)
	got, err = s.ListPendingApprovalRequests(ctx, f.account.ID, now, 0)
	check("limit 0", got, err)
	got, err = s.ListPendingApprovalRequests(ctx, f.account.ID, expiring.ExpiresAt.Add(-time.Second), 200)
	check("before an expiry", got, err, oldest, expiring, onSecond, tieA, tieB)
	// Expired at its expires_at: a decision then is refused too.
	got, err = s.ListPendingApprovalRequests(ctx, f.account.ID, oldest.ExpiresAt, 200)
	check("at the oldest's expiry", got, err, onSecond, tieA, tieB)
	got, err = s.ListPendingApprovalRequests(ctx, other.account.ID, now, 200)
	check("another account's", got, err, elsewhere)
	got, err = s.ListPendingApprovalRequests(ctx, "", now, 200)
	check("no account", got, err)
	got, err = s.ListPendingApprovalRequests(ctx, ids.New(ids.Account), now, 200)
	check("an unknown account", got, err)
}

// A worker with an execution that has not ended cannot be removed (D-060).
func testUnendedExecutions(t *testing.T, s store.Store) {
	ctx := context.Background()
	f := newRunFixture(t, s)
	unended := func(id string) bool {
		t.Helper()
		var got bool
		tx(t, s, func(tx store.Tx) error {
			var err error
			got, err = tx.HasUnendedExecutions(ctx, id)
			return err
		})
		return got
	}
	if !unended(f.worker) {
		t.Fatal("a dispatched execution is not unended")
	}
	if unended(createWorker(t, s)) {
		t.Fatal("a worker without executions has unended ones")
	}
	// Every account's, unscoped: what the control plane watches after a
	// restart.
	other := newRunFixture(t, s)
	listed := func(id string) (execution.Execution, bool) {
		t.Helper()
		all, err := s.ListUnendedExecutionsUnscoped(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range all {
			if e.EndedAt != nil {
				t.Errorf("listed an ended execution: %+v", e)
			}
			if e.ID == id {
				return e, true
			}
		}
		return execution.Execution{}, false
	}
	for _, x := range []runFixture{f, other} {
		if got, ok := listed(x.exec.ID); !ok || !reflect.DeepEqual(got, getExec(t, s, x.exec.ID)) {
			t.Errorf("unended %s: %+v, listed %v", x.exec.ID, got, ok)
		}
	}
	mustReport(t, s, f.exec.ID, f.rep(accepting), execution.Accepted{InstanceID: accepting, WorktreePath: worktree, Branch: branchName})
	mustReport(t, s, f.exec.ID, f.rep(accepting), execution.Running{})
	if _, ok := listed(f.exec.ID); !ok {
		t.Error("a running execution is not listed")
	}
	mustReport(t, s, f.exec.ID, f.rep(accepting), execution.EndReport{
		Outcome: execution.OutcomeCancelled, StopReason: execution.StopCancelRequested, Termination: execution.TerminationVerified,
	})
	if unended(f.worker) {
		t.Fatal("an ended execution is still unended")
	}
	if _, ok := listed(f.exec.ID); ok {
		t.Error("an ended execution is listed")
	}
	if _, ok := listed(other.exec.ID); !ok {
		t.Error("another account's dispatched execution is not listed")
	}
}

// testExecutionLockOrdersItsEvents: GetExecutionForUpdate holds off the
// worker's events about the execution until the transaction ends, so an
// event the control plane records under it (a cancel intent) is committed
// before any worker event stored after it, and a reader paging the
// timeline never has it appear behind its cursor (#156 M1).
func testExecutionLockOrdersItsEvents(t *testing.T, s store.Store) {
	ctx := context.Background()
	f := newRunFixture(t, s)
	acceptAndRun(t, s, f)
	if err := s.InTx(ctx, func(tx store.Tx) error {
		_, err := tx.GetExecutionForUpdate(ctx, ids.New(ids.Execution))
		return err
	}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("an unknown execution: %v, want ErrNotFound", err)
	}

	locked, release := make(chan struct{}), make(chan struct{})
	held := make(chan error, 1)
	go func() {
		held <- s.InTx(ctx, func(tx store.Tx) error {
			e, err := tx.GetExecutionForUpdate(ctx, f.exec.ID)
			if err != nil {
				return err
			}
			if e.ID != f.exec.ID || e.State != execution.StateRunning {
				return fmt.Errorf("locked %+v", e)
			}
			if err := tx.AppendEvents(ctx, events.New(events.ExecutionCancelRequested, events.SubjectExecution, f.exec.ID, t0,
				map[string]any{"account_id": f.account.ID})); err != nil {
				return err
			}
			close(locked)
			<-release
			return nil
		})
	}()
	select {
	case <-locked:
	case err := <-held:
		t.Fatalf("lock: %v", err)
	}
	ingested := make(chan error, 1)
	go func() {
		_, err := ingest(s, f.exec.ID, f.rep(accepting), toolEvent(f.exec.ID, 1, "v1"))
		ingested <- err
	}()
	select {
	case err := <-ingested:
		close(release)
		t.Fatalf("the worker's event was stored while the execution was locked (err %v)", err)
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	if err := <-held; err != nil {
		t.Fatal(err)
	}
	if err := <-ingested; err != nil {
		t.Fatal(err)
	}
	evts := execEvents(t, s, f.exec.ID)
	if len(evts) != 2 || evts[0].Type != events.ExecutionCancelRequested || evts[1].SubjectSeq != 1 {
		t.Fatalf("timeline %v, want the cancel intent, then seq 1", evts)
	}
}
