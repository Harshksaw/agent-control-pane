package runs_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/runs"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// The isolation is chosen from what the worker's connection offers, stored
// on the execution, and sent with every dispatch, the re-sent ones too
// (credential boundary CB4).
func TestCreateChoosesTheIsolationOnceAndDispatches(t *testing.T) {
	f := newFixture(t)
	v := f.create("claude-code", time.Minute)
	if v.Run.State != execution.RunQueued || v.Execution.State != execution.StateDispatched ||
		v.Execution.Isolation != execution.IsolationRunUser || v.Reachability == nil || v.Reachability.Unreachable {
		t.Fatalf("created %+v", v)
	}
	sent := f.conns.take()
	if len(sent) != 1 || sent[0].GetExecutionDispatch().GetIsolation() != executionv1.Isolation_ISOLATION_RUN_USER ||
		sent[0].GetExecutionDispatch().GetLimits().GetWallClockMs() != 60_000 ||
		sent[0].GetExecutionDispatch().GetPolicy() != executionv1.Policy_POLICY_ASK {
		t.Fatalf("sent %v, want one run-user dispatch", sent)
	}

	// The worker comes back without its run user: the re-sent dispatch
	// still says run user, and the gateway refuses to deliver it there.
	f.conns.set(func(c *fakeConns) { c.runUser = false })
	f.reconnect()
	f.send(instA, held())
	for _, m := range f.conns.take() {
		if d := m.GetExecutionDispatch(); d != nil && d.GetIsolation() != executionv1.Isolation_ISOLATION_RUN_USER {
			t.Fatalf("re-sent dispatch with isolation %s", d.GetIsolation())
		}
	}

	// Without the run user only the mock agent runs, on the host.
	mock := f.create(execution.MockAgentType, time.Minute)
	if mock.Execution.Isolation != execution.IsolationHost ||
		f.conns.take()[0].GetExecutionDispatch().GetIsolation() != executionv1.Isolation_ISOLATION_HOST {
		t.Fatalf("mock run: %+v", mock.Execution)
	}
	_, err := f.svc.Create(context.Background(), f.account, runs.CreateRequest{WorkerID: f.worker, AgentType: "claude-code",
		RepoPath: "/srv/repo", BaseRef: "main", Task: "fix it"})
	if !errors.Is(err, execution.ErrIsolationUnavailable) {
		t.Fatalf("a real agent without the run user: err = %v, want ErrIsolationUnavailable", err)
	}
}

func TestCreateRefusals(t *testing.T) {
	f := newFixture(t)
	req := runs.CreateRequest{WorkerID: f.worker, AgentType: "claude-code", RepoPath: "/srv/repo", BaseRef: "main", Task: "fix it"}
	create := func(account string, r runs.CreateRequest) error {
		_, err := f.svc.Create(context.Background(), account, r)
		return err
	}
	if err := create("", req); !errors.Is(err, runs.ErrNoSuchWorker) {
		t.Errorf("no account: %v", err)
	}
	if err := create(ids.New(ids.Account), req); !errors.Is(err, runs.ErrNoSuchWorker) {
		t.Errorf("another account: %v", err)
	}
	bad := req
	bad.Task = ""
	if err := create(f.account, bad); !errors.Is(err, runs.ErrInvalid) {
		t.Errorf("no task: %v", err)
	}
	bad.Task = " \n\t"
	if err := create(f.account, bad); !errors.Is(err, runs.ErrInvalid) {
		t.Errorf("a blank task: %v", err)
	}
	bad = req
	bad.BaseRef = ""
	if err := create(f.account, bad); !errors.Is(err, runs.ErrInvalid) {
		t.Errorf("no base ref: %v", err)
	}
	bad = req
	bad.RepoPath = "srv/repo"
	if err := create(f.account, bad); !errors.Is(err, runs.ErrInvalid) {
		t.Errorf("a relative repository path: %v", err)
	}
	bad = req
	bad.WallClock = 25 * time.Hour
	if err := create(f.account, bad); !errors.Is(err, runs.ErrInvalid) {
		t.Errorf("over the maximum wall clock: %v", err)
	}
	bad = req
	bad.Policy = "yolo"
	if err := create(f.account, bad); !errors.Is(err, runs.ErrInvalid) {
		t.Errorf("unknown policy: %v", err)
	}
	f.conns.set(func(c *fakeConns) { c.managed = false })
	if err := create(f.account, req); !errors.Is(err, runs.ErrNoManagedRuns) {
		t.Errorf("no managed_runs: %v", err)
	}
	f.conns.set(func(c *fakeConns) { c.connected = false })
	if err := create(f.account, req); !errors.Is(err, runs.ErrWorkerOffline) {
		t.Errorf("offline: %v", err)
	}
	if runs, _ := f.svc.List(context.Background(), f.account); len(runs) != 0 {
		t.Errorf("refused creates stored %d runs", len(runs))
	}
}

// Create, accept, run, events, end: each event acknowledged at the stored
// seq, the end with end_recorded once its timeline is complete (D-039), and
// the run follows its execution.
func TestARunToItsEnd(t *testing.T) {
	f := newFixture(t)
	v := f.create("claude-code", time.Minute)
	id := v.Execution.ID
	f.conns.take()

	f.send(instA, accepted(id, instA, executionv1.ExecutionAccepted_STATE_ACCEPTED))
	if got := f.get(v.Run.ID); got.Run.State != execution.RunRunning || got.Execution.State != execution.StateAccepted ||
		got.Execution.InstanceID != instA {
		t.Fatalf("after acceptance: %+v", got)
	}
	f.send(instA, event(id, 1, started()))
	f.send(instA, event(id, 2, tool("read main.go")))
	f.send(instA, event(id, 3, &executionv1.MessageSummary{Text: "done: rols_abcdefghijklmnopqrstuvwxyz", Final: true}))
	sent := f.conns.take()
	if a := acks(sent); len(a) != 3 || a[2].GetLastContiguousSeq() != 3 || a[2].GetEndRecorded() {
		t.Fatalf("acks %v", a)
	}
	e := f.exec(id)
	if e.State != execution.StateRunning || e.WorktreePath != "/srv/wt/x" || e.Branch != "ro/x" {
		t.Fatalf("after started: %+v", e)
	}

	f.send(instA, succeeded(id, 3))
	if a := lastAck(t, f.conns.take()); a.GetLastContiguousSeq() != 3 || !a.GetEndRecorded() {
		t.Fatalf("end ack %v, want end_recorded at 3", a)
	}
	got := f.get(v.Run.ID)
	if got.Run.State != execution.RunEnded || got.Run.Outcome != execution.OutcomeSucceeded ||
		got.Execution.Outcome != execution.OutcomeSucceeded || got.Execution.Diff == nil || got.Reachability != nil {
		t.Fatalf("after the end: %+v", got)
	}
	evts := f.events(id)
	if !slices.Equal(subjectSeqs(evts), []uint64{1, 2, 3}) || countType(evts, events.ExecutionEnded) != 1 {
		t.Fatalf("timeline %v", evts)
	}
	for _, ev := range evts {
		if ev.Type == events.ExecutionMessageReported && ev.Payload["text"] != "done: rols_[REDACTED]" {
			t.Errorf("final message stored as %v", ev.Payload["text"])
		}
	}
	timeline, err := f.svc.Events(context.Background(), v.Run.ID, f.account)
	if err != nil || len(timeline) != len(evts) {
		t.Errorf("Events = %d, %v; want %d", len(timeline), err, len(evts))
	}
	if _, err := f.svc.Events(context.Background(), v.Run.ID, ids.New(ids.Account)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another account's Events: err = %v", err)
	}

	// The end again (its ack was lost): acknowledged again, nothing new.
	f.send(instA, succeeded(id, 3))
	if a := lastAck(t, f.conns.take()); !a.GetEndRecorded() {
		t.Fatalf("repeated end ack %v", a)
	}
	if n := countType(f.events(id), events.ExecutionEnded); n != 1 {
		t.Fatalf("%d ended events after a repeat, want 1", n)
	}
}

// D-039: an end that arrives before all its events (one was not stored)
// is stored but not acknowledged as recorded; the worker is asked to send
// again, and end_recorded follows the ack that completes the timeline.
func TestEndRecordedWaitsForEveryEvent(t *testing.T) {
	f := newFixture(t)
	_, id := f.running(time.Minute)

	f.st.down.Store(true)
	f.send(instA, event(id, 2, tool("one"))) // lost: the store is down
	f.st.down.Store(false)
	f.send(instA, event(id, 3, tool("two"))) // early now
	f.send(instA, succeeded(id, 3))
	sent := f.conns.take()
	if a := lastAck(t, sent); a.GetLastContiguousSeq() != 1 || a.GetEndRecorded() {
		t.Fatalf("end ack %v, want 1 and no end_recorded", a)
	}
	if e := f.exec(id); e.State != execution.StateEnded {
		t.Fatalf("the end was not stored: %+v", e)
	}
	f.svc.Check(context.Background())
	sent = f.conns.take()
	if a := answers(sent)[id]; a.GetAction() != executionv1.HeldExecutionsReply_ACTION_CONTINUE || a.GetLastContiguousSeq() != 1 {
		t.Fatalf("after the check: %v, want a continue from 1", sent)
	}
	// The worker replays.
	f.send(instA, event(id, 2, tool("one")))
	if a := lastAck(t, f.conns.take()); a.GetLastContiguousSeq() != 2 || a.GetEndRecorded() {
		t.Fatalf("ack at 2: %v", a)
	}
	f.send(instA, event(id, 3, tool("two")))
	if a := lastAck(t, f.conns.take()); a.GetLastContiguousSeq() != 3 || !a.GetEndRecorded() {
		t.Fatalf("ack at 3: %v, want end_recorded", a)
	}
	f.send(instA, succeeded(id, 3))
	if a := lastAck(t, f.conns.take()); !a.GetEndRecorded() {
		t.Fatalf("the repeated end: %v", a)
	}
	if n := countType(f.events(id), events.ExecutionEnded); n != 1 {
		t.Fatalf("%d ended events, want 1", n)
	}
}

// A restarted instance's recovery end is acknowledged as recorded once
// stored, though events are missing: the accepting instance's can never
// arrive (D-039). Identical repeats of it, from it or a later instance, are
// acknowledged and change nothing (D-064); a different one is refused.
func TestRecoveryEndAndItsRepeats(t *testing.T) {
	f := newFixture(t)
	v, id := f.running(time.Minute)
	f.send(instA, event(id, 2, tool("one")))
	f.conns.take()

	f.reconnect()
	f.send(instB, held(id))
	if a := answers(f.conns.take())[id]; a.GetAction() != executionv1.HeldExecutionsReply_ACTION_CONTINUE || a.GetLastContiguousSeq() != 2 {
		t.Fatalf("answer for the restarted instance: %v", a)
	}
	f.send(instB, event(id, 3, tool("from b"))) // refused: only the end
	restarted := endMsg(id, 7, executionv1.Outcome_OUTCOME_FAILED, executionv1.StopReason_STOP_REASON_WORKER_RESTARTED, true)
	f.send(instB, restarted)
	sent := f.conns.take()
	if a := lastAck(t, sent); a.GetLastContiguousSeq() != 2 || !a.GetEndRecorded() {
		t.Fatalf("recovery end ack %v, want end_recorded at 2", a)
	}
	e := f.exec(id)
	if e.RecoveringInstanceID != instB || e.StopReason != execution.StopWorkerRestarted || e.LastContiguousSeq != 2 {
		t.Fatalf("after recovery: %+v", e)
	}
	if got := f.get(v.Run.ID); got.Run.Outcome != execution.OutcomeFailed || got.Run.StopReason != execution.StopWorkerRestarted {
		t.Fatalf("run after recovery: %+v", got.Run)
	}

	for _, inst := range []string{instB, instC} {
		f.reconnect()
		f.send(inst, restarted)
		if a := lastAck(t, f.conns.take()); !a.GetEndRecorded() {
			t.Fatalf("identical end from %s: ack %v, want end_recorded", inst, a)
		}
	}
	other := endMsg(id, 7, executionv1.Outcome_OUTCOME_CANCELLED, executionv1.StopReason_STOP_REASON_CANCEL_REQUESTED, true)
	f.send(instC, other)
	if acks(f.conns.take()) != nil {
		t.Fatal("a different end was acknowledged")
	}
	if got := f.exec(id); got.StopReason != execution.StopWorkerRestarted || got.RecoveringInstanceID != instB {
		t.Fatalf("repeats changed it: %+v", got)
	}
	if n := countType(f.events(id), events.ExecutionEnded); n != 1 {
		t.Fatalf("%d ended events, want 1", n)
	}
}

// A repeat with different content is an integrity error; a gap advances
// past its range; an event before the acceptance is dropped, with no ack.
func TestEventRules(t *testing.T) {
	f := newFixture(t)
	v := f.create("claude-code", time.Minute)
	id := v.Execution.ID
	f.conns.take()

	f.send(instA, event(id, 1, started()))
	if sent := f.conns.take(); len(sent) != 0 {
		t.Fatalf("an event before acceptance got %v", sent)
	}
	if evts := f.events(id); len(evts) != 0 {
		t.Fatalf("an event before acceptance was stored: %v", evts)
	}

	f.send(instA, accepted(id, instA, executionv1.ExecutionAccepted_STATE_RUNNING))
	if e := f.exec(id); e.State != execution.StateRunning {
		t.Fatalf("accepted running: %+v", e)
	}
	f.send(instA, event(id, 1, started()))
	f.send(instA, event(id, 2, &executionv1.Gap{CoversFrom: 2, CoversTo: 9}))
	f.send(instA, event(id, 10, tool("after the gap")))
	f.send(instA, event(id, 10, tool("something else")))
	f.send(instA, event(id, 11, nil)) // a kind this control plane does not know
	if a := lastAck(t, f.conns.take()); a.GetLastContiguousSeq() != 11 {
		t.Fatalf("ack %v, want 11", a)
	}
	e := f.exec(id)
	if e.IntegrityErrors != 1 || e.LastContiguousSeq != 11 || e.WorktreePath != "/srv/wt/x" {
		t.Fatalf("after the rules: %+v", e)
	}
	evts := f.events(id)
	if !slices.Equal(subjectSeqs(evts), []uint64{1, 2, 10, 11}) || countType(evts, events.ExecutionOtherReported) != 1 {
		t.Fatalf("timeline seqs %v", subjectSeqs(evts))
	}
}

// The reconnect sequence: each held execution is answered continue, cancel
// or unknown, and dispatches still dispatched and pending cancels are sent
// again, whether listed or not.
func TestReconnectAnswers(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, runningID := f.running(time.Hour)
	f.send(instA, event(runningID, 2, tool("x")))
	cancelled, cancelledID := f.running(time.Hour)
	if _, err := f.svc.Cancel(ctx, cancelled.Run.ID, f.account); err != nil {
		t.Fatal(err)
	}
	dispatched := f.create("claude-code", time.Hour) // its acceptance never arrives
	unacceptedCancel := f.create("claude-code", time.Hour)
	if _, err := f.svc.Cancel(ctx, unacceptedCancel.Run.ID, f.account); err != nil {
		t.Fatal(err)
	}
	f.conns.take()

	unknown := ids.New(ids.Execution)
	f.reconnect()
	f.send(instA, held(runningID, cancelledID, unknown))
	sent := f.conns.take()
	got := answers(sent)
	if a := got[runningID]; a.GetAction() != executionv1.HeldExecutionsReply_ACTION_CONTINUE || a.GetLastContiguousSeq() != 2 {
		t.Errorf("running: %v", a)
	}
	if a := got[cancelledID]; a.GetAction() != executionv1.HeldExecutionsReply_ACTION_CANCEL {
		t.Errorf("cancelled: %v", a)
	}
	if a := got[unknown]; a.GetAction() != executionv1.HeldExecutionsReply_ACTION_UNKNOWN {
		t.Errorf("unknown: %v", a)
	}
	if len(got) != 3 || bodies(sent)[0] != "reply" {
		t.Errorf("answers %v", bodies(sent))
	}
	var redispatched, recancelled []string
	for _, m := range sent {
		if d := m.GetExecutionDispatch(); d != nil {
			redispatched = append(redispatched, d.GetExecutionId())
		}
		if c := m.GetExecutionCancel(); c != nil {
			recancelled = append(recancelled, c.GetExecutionId())
		}
	}
	slices.Sort(redispatched)
	want := []string{dispatched.Execution.ID, unacceptedCancel.Execution.ID}
	slices.Sort(want)
	if !slices.Equal(redispatched, want) || !slices.Equal(recancelled, []string{unacceptedCancel.Execution.ID}) {
		t.Errorf("re-sent dispatches %v and cancels %v", redispatched, recancelled)
	}

	// Another worker's execution is as unknown to this one as a made-up id.
	g := newFixture(t)
	_, foreign := g.running(time.Hour)
	f.send(instA, held(foreign))
	if a := answers(f.conns.take())[foreign]; a.GetAction() != executionv1.HeldExecutionsReply_ACTION_UNKNOWN {
		t.Errorf("another worker's execution: %v", a)
	}
}

// The database is down when a worker says hello: nothing is answered until
// it is back, then the check answers in full.
func TestReconnectAnswerRetriedAfterAnOutage(t *testing.T) {
	f := newFixture(t)
	_, id := f.running(time.Hour)
	f.reconnect()
	f.st.down.Store(true)
	f.send(instA, held(id))
	f.svc.Check(context.Background())
	if sent := f.conns.take(); len(sent) != 0 {
		t.Fatalf("sent %v during the outage", sent)
	}
	f.st.down.Store(false)
	f.svc.Check(context.Background())
	if a := answers(f.conns.take())[id]; a.GetAction() != executionv1.HeldExecutionsReply_ACTION_CONTINUE {
		t.Fatalf("after the outage: %v", a)
	}
}

// A dispatch the worker leaves unanswered (D-063) stays dispatched: it is
// re-sent on each hello and recorded lost only after its deadline plus
// grace, never on its own before.
func TestUnansweredDispatchStaysDispatchedUntilLost(t *testing.T) {
	f := newFixture(t)
	v := f.create("claude-code", 10*time.Minute)
	id := v.Execution.ID
	f.conns.take()
	for range 3 {
		f.clock.Advance(time.Minute)
		f.svc.Check(context.Background())
		if sent := f.conns.take(); len(sent) != 0 {
			t.Fatalf("re-sent without a hello: %v", bodies(sent))
		}
		f.reconnect()
		f.send(instA, held())
		if !has(f.conns.take(), "dispatch") {
			t.Fatal("the hello did not re-send the dispatch")
		}
	}
	f.clock.Advance(10 * time.Minute) // 13 min: past the wall clock, not the grace
	f.svc.Check(context.Background())
	if e := f.exec(id); e.State != execution.StateDispatched {
		t.Fatalf("before deadline + grace: %+v", e)
	}
	f.clock.Advance(3 * time.Minute) // 16 min > 10 + 5 + 5 s
	f.svc.Check(context.Background())
	got := f.get(v.Run.ID)
	if got.Execution.Outcome != execution.OutcomeLost || got.Run.Outcome != execution.OutcomeLost ||
		got.Execution.Termination != execution.TerminationUnverified {
		t.Fatalf("after deadline + grace: %+v", got)
	}
	f.send(instA, held())
	if has(f.conns.take(), "dispatch") {
		t.Fatal("a lost execution's dispatch was re-sent")
	}
}

// Heartbeats keep a connected execution heard, also while the database is
// down, so it is never unreachable nor lost however long the outage lasts
// (failure model F10). Unheard, it shows unreachable after 2 minutes, and
// is lost only after its deadline plus grace.
func TestHeartbeatsKeepAConnectedRunReachable(t *testing.T) {
	f := newFixture(t)
	v, id := f.running(5 * time.Minute)
	ctx := context.Background()
	f.st.down.Store(true)
	for range 30 { // 15 minutes, past the deadline and the grace
		f.clock.Advance(30 * time.Second)
		f.svc.Heard(ctx, f.from(instA))
		f.svc.Check(ctx)
	}
	f.st.down.Store(false)
	got := f.get(v.Run.ID)
	if got.Execution.State != execution.StateRunning || got.Reachability == nil || got.Reachability.Unreachable {
		t.Fatalf("after a 15-minute outage with heartbeats: %+v", got)
	}

	// The worker goes away: heartbeats stop.
	f.svc.Gone(ctx, f.from(instA))
	f.clock.Advance(90 * time.Second)
	if got := f.get(v.Run.ID); got.Reachability.Unreachable {
		t.Fatal("unreachable before 2 minutes")
	}
	f.svc.Heard(ctx, f.from(instA)) // a heartbeat with nothing held renews nothing
	f.clock.Advance(31 * time.Second)
	if got := f.get(v.Run.ID); !got.Reachability.Unreachable || got.Execution.State != execution.StateRunning {
		t.Fatalf("after 2 minutes unheard: %+v", got)
	}
	// Past its deadline plus grace already, and now unheard: lost.
	f.svc.Check(ctx)
	if e := f.exec(id); e.Outcome != execution.OutcomeLost {
		t.Fatalf("past deadline + grace and unheard: %+v", e)
	}
}

// After lost, the worker's late events and end are accepted, marked
// received_late, and the true outcome replaces lost (design §3).
func TestLateReportReplacesLost(t *testing.T) {
	f := newFixture(t)
	v, id := f.running(time.Minute)
	f.svc.Gone(context.Background(), f.from(instA))
	f.clock.Advance(10 * time.Minute)
	f.svc.Check(context.Background())
	if e := f.exec(id); e.Outcome != execution.OutcomeLost {
		t.Fatalf("not lost: %+v", e)
	}

	f.reconnect()
	f.send(instA, held(id))
	if a := answers(f.conns.take())[id]; a.GetAction() != executionv1.HeldExecutionsReply_ACTION_CONTINUE || a.GetLastContiguousSeq() != 1 {
		t.Fatalf("answer for a lost execution: %v", a)
	}
	f.send(instA, event(id, 2, &executionv1.LimitReached{Reason: executionv1.StopReason_STOP_REASON_WALL_CLOCK}))
	f.send(instA, endMsg(id, 2, executionv1.Outcome_OUTCOME_LIMIT_REACHED, executionv1.StopReason_STOP_REASON_WALL_CLOCK, false))
	if a := lastAck(t, f.conns.take()); a.GetLastContiguousSeq() != 2 || !a.GetEndRecorded() {
		t.Fatalf("late end ack %v", a)
	}
	got := f.get(v.Run.ID)
	if got.Execution.Outcome != execution.OutcomeLimitReached || !got.Execution.ReceivedLate ||
		got.Run.Outcome != execution.OutcomeLimitReached || got.Run.StopReason != execution.StopWallClock {
		t.Fatalf("after the late end: %+v", got)
	}
	if n := countType(f.events(id), events.ExecutionEnded); n != 2 {
		t.Fatalf("%d ended events, want lost and the late end", n)
	}
}

// Cancel is an intent: recorded at once and idempotently, sent to the
// worker, and sent again on each hello until the execution ends, whatever
// the end is (a restarted worker's worker_restarted included).
func TestCancelStaysPendingUntilTheEnd(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	v, id := f.running(time.Hour)
	first, err := f.svc.Cancel(ctx, v.Run.ID, f.account)
	if err != nil || first.Run.State != execution.RunStopping || first.Run.CancelRequestedAt == nil {
		t.Fatalf("cancel: %+v, %v", first.Run, err)
	}
	if !has(f.conns.take(), "cancel") {
		t.Fatal("no cancel sent")
	}
	f.clock.Advance(time.Minute)
	again, err := f.svc.Cancel(ctx, v.Run.ID, f.account)
	if err != nil || !again.Run.CancelRequestedAt.Equal(*first.Run.CancelRequestedAt) {
		t.Fatalf("second cancel: %+v, %v", again.Run, err)
	}
	if n := countType(f.events(id), events.ExecutionCancelRequested); n != 1 {
		t.Fatalf("%d cancel events, want 1", n)
	}
	if _, err := f.svc.Cancel(ctx, v.Run.ID, ids.New(ids.Account)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("another account's cancel: %v", err)
	}
	f.conns.take()

	// The worker restarted while stopping it (the stop said ErrRecovering).
	f.reconnect()
	f.send(instB, held(id))
	if a := answers(f.conns.take())[id]; a.GetAction() != executionv1.HeldExecutionsReply_ACTION_CANCEL {
		t.Fatalf("answer: %v, want cancel", a)
	}
	f.send(instB, endMsg(id, 1, executionv1.Outcome_OUTCOME_FAILED, executionv1.StopReason_STOP_REASON_WORKER_RESTARTED, true))
	got := f.get(v.Run.ID)
	if got.Run.State != execution.RunEnded || got.Run.StopReason != execution.StopWorkerRestarted {
		t.Fatalf("after the restarted end: %+v", got.Run)
	}
	f.reconnect()
	f.send(instB, held())
	if has(f.conns.take(), "cancel") {
		t.Fatal("a cancel was re-sent after the end")
	}
	// Cancelling an ended run changes nothing.
	if after, err := f.svc.Cancel(ctx, v.Run.ID, f.account); err != nil || after.Run.State != execution.RunEnded {
		t.Fatalf("cancel after the end: %+v, %v", after.Run, err)
	}
}

// A refusal ends the run as failed/refused, once.
func TestRefusal(t *testing.T) {
	f := newFixture(t)
	v := f.create("claude-code", time.Minute)
	f.send(instA, refused(v.Execution.ID))
	f.send(instA, refused(v.Execution.ID))
	got := f.get(v.Run.ID)
	if got.Run.Outcome != execution.OutcomeFailed || got.Run.StopReason != execution.StopRefused {
		t.Fatalf("after refusal: %+v", got.Run)
	}
	evts := f.events(v.Execution.ID)
	if countType(evts, events.ExecutionEnded) != 1 || evts[0].Payload["refusal"] != "no_such_repo" {
		t.Fatalf("timeline %v", evts)
	}
}

// After a control-plane restart a new service watches the unended
// executions, heard from now, and answers their worker's hello.
func TestRecoverAfterRestart(t *testing.T) {
	f := newFixture(t)
	v, id := f.running(5 * time.Minute)
	f.clock.Advance(time.Hour) // the old service would have judged it lost
	f.svc = f.newService()
	if err := f.svc.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.svc.Check(context.Background())
	got := f.get(v.Run.ID)
	if got.Execution.State != execution.StateRunning || got.Reachability == nil || got.Reachability.Unreachable {
		t.Fatalf("after restart: %+v", got)
	}
	f.reconnect()
	f.send(instA, held(id))
	if a := answers(f.conns.take())[id]; a.GetLastContiguousSeq() != 1 {
		t.Fatalf("answer after restart: %v", a)
	}
	f.send(instA, event(id, 1, started())) // replayed: an identical repeat
	f.send(instA, event(id, 2, tool("new")))
	if a := lastAck(t, f.conns.take()); a.GetLastContiguousSeq() != 2 {
		t.Fatalf("ack %v", a)
	}
	if seqs := subjectSeqs(f.events(id)); !slices.Equal(seqs, []uint64{1, 2}) {
		t.Fatalf("seqs %v, want each once", seqs)
	}
}

// A dispatch the queue refused is sent again at the next check.
func TestFullQueueDispatchIsResent(t *testing.T) {
	f := newFixture(t)
	f.conns.set(func(c *fakeConns) { c.full = true })
	v := f.create("claude-code", time.Minute)
	f.conns.set(func(c *fakeConns) { c.full = false })
	f.svc.Check(context.Background())
	sent := f.conns.take()
	if len(sent) != 1 || sent[0].GetExecutionDispatch().GetExecutionId() != v.Execution.ID {
		t.Fatalf("after the check: %v", bodies(sent))
	}
	f.svc.Check(context.Background())
	if sent := f.conns.take(); len(sent) != 0 {
		t.Fatalf("re-sent again: %v", bodies(sent))
	}
}

// An approval request the worker sends is stored, its answer recorded, and
// a person's decision recorded as an intent and forwarded (A7 does the
// rest).
func TestApprovalRouting(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, id := f.running(time.Hour)
	apprID := ids.New(ids.ApprovalRequest)
	asked := &executionv1.ApprovalAsked{ApprovalId: apprID, ExecutionId: id, ToolCall: tool("rm -rf build"),
		AskedUnixMs: t0.UnixMilli(), ExpiresAfterMs: 30 * 60 * 1000,
		Options: []executionv1.Decision{executionv1.Decision_DECISION_ALLOW_ONCE, executionv1.Decision_DECISION_DENY}}
	f.send(instA, event(id, 2, asked))
	reqs, err := f.st.ListApprovalRequests(ctx, id, f.account)
	if err != nil || len(reqs) != 1 || reqs[0].ID != apprID || !reqs[0].Pending() {
		t.Fatalf("requests %+v, %v", reqs, err)
	}
	if _, err := f.svc.Decide(ctx, apprID, f.account, "allow_always"); !errors.Is(err, runs.ErrInvalid) {
		t.Errorf("allow always: %v", err)
	}
	if _, err := f.svc.Decide(ctx, apprID, ids.New(ids.Account), "deny"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another account: %v", err)
	}
	f.conns.take()
	sent, err := f.svc.Decide(ctx, apprID, f.account, "deny")
	if err != nil || !sent {
		t.Fatalf("decide: %v, %v", sent, err)
	}
	msgs := f.conns.take()
	if d := msgs[0].GetApprovalDecision(); d.GetApprovalId() != apprID || d.GetDecision() != executionv1.Decision_DECISION_DENY ||
		d.GetDecidedBy() != f.account {
		t.Fatalf("sent %v", msgs)
	}
	if n := countType(f.events(id), events.ExecutionApprovalDecisionRequested); n != 1 {
		t.Fatalf("%d intents recorded", n)
	}
	f.send(instA, event(id, 3, &executionv1.ApprovalAnswered{ApprovalId: apprID,
		Outcome: executionv1.ApprovalOutcome_APPROVAL_OUTCOME_DENIED, DecidedBy: f.account}))
	reqs, _ = f.st.ListApprovalRequests(ctx, id, f.account)
	if len(reqs) != 1 || reqs[0].Outcome != approval.OutcomeDenied || reqs[0].DecidedBy != approval.ByAccount(f.account) {
		t.Fatalf("after the answer: %+v", reqs)
	}
	if _, err := f.svc.Decide(ctx, apprID, f.account, "allow_once"); !errors.Is(err, runs.ErrNotPending) {
		t.Errorf("deciding an answered request: %v", err)
	}
}
