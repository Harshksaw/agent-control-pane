package runs_test

import (
	"context"
	"errors"
	"testing"
	"time"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/runs"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// Approvals on the control plane (plan task A7): a person's decision is
// sent again until the worker answers the request, the worker's too-late
// answer is recorded in the timeline only, and requests nobody can answer
// any more are closed when the execution ends.

func askedMsg(id, apprID string) *executionv1.ApprovalAsked {
	return &executionv1.ApprovalAsked{ApprovalId: apprID, ExecutionId: id, ToolCall: tool("rm -rf build"),
		AskedUnixMs: t0.UnixMilli(), ExpiresAfterMs: 30 * 60 * 1000,
		Options: []executionv1.Decision{executionv1.Decision_DECISION_ALLOW_ONCE, executionv1.Decision_DECISION_DENY}}
}

func askedAlone(m *executionv1.ApprovalAsked) *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ApprovalAsked{ApprovalAsked: m}}
}

func answered(apprID string, o executionv1.ApprovalOutcome, by string) *executionv1.ApprovalAnswered {
	return &executionv1.ApprovalAnswered{ApprovalId: apprID, Outcome: o, DecidedBy: by}
}

func decisions(msgs []*workerv1.ControlPlaneMessage) []*executionv1.ApprovalDecision {
	var out []*executionv1.ApprovalDecision
	for _, m := range msgs {
		if d := m.GetApprovalDecision(); d != nil {
			out = append(out, d)
		}
	}
	return out
}

func (f *fixture) request(id, apprID string) approval.Request {
	f.t.Helper()
	reqs, err := f.st.ListApprovalRequests(context.Background(), id, f.account)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, r := range reqs {
		if r.ID == apprID {
			return r
		}
	}
	f.t.Fatalf("no request %s in %+v", apprID, reqs)
	return approval.Request{}
}

// A decision made while the worker is away is recorded and sent after its
// next hello, the first click only, and again after every hello until the
// worker's answer arrives; then never again.
func TestDecisionsAreSentAgainUntilAnswered(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, id := f.running(time.Hour)
	apprID := ids.New(ids.ApprovalRequest)
	// On its own first, then in the timeline: stored once.
	f.send(instA, askedAlone(askedMsg(id, apprID)))
	f.send(instA, event(id, 2, askedMsg(id, apprID)))
	if r := f.request(id, apprID); !r.Pending() || r.Call.Title != "rm -rf build" {
		t.Fatalf("request %+v", r)
	}

	f.conns.take()
	f.svc.Gone(ctx, f.from(instA))
	f.conns.set(func(c *fakeConns) { c.connected = false })
	if sent, err := f.svc.Decide(ctx, apprID, f.account, "allow_once"); err != nil || sent {
		t.Fatalf("decide while away: %v, %v", sent, err)
	}
	// Only the first decision counts: a different one is refused, the same
	// one again records nothing.
	if _, err := f.svc.Decide(ctx, apprID, f.account, "deny"); !errors.Is(err, runs.ErrAlreadyDecided) {
		t.Fatalf("a different second click: err = %v, want ErrAlreadyDecided", err)
	}
	if sent, err := f.svc.Decide(ctx, apprID, f.account, "allow_once"); err != nil || sent {
		t.Fatalf("the same click again: %v, %v", sent, err)
	}
	if n := countType(f.events(id), events.ExecutionApprovalDecisionRequested); n != 1 {
		t.Fatalf("%d intents, want 1", n)
	}

	for range 2 {
		f.conns.set(func(c *fakeConns) { c.connected = true })
		f.reconnect()
		f.send(instA, held(id))
		msgs := f.conns.take()
		if got := bodies(msgs); len(got) < 2 || got[0] != "reply" {
			t.Fatalf("after the hello: %v", got)
		}
		d := decisions(msgs)
		if len(d) != 1 || d[0].GetApprovalId() != apprID || d[0].GetExecutionId() != id ||
			d[0].GetDecision() != executionv1.Decision_DECISION_ALLOW_ONCE || d[0].GetDecidedBy() != f.account {
			t.Fatalf("decisions sent again: %v", d)
		}
	}

	f.send(instA, event(id, 3, answered(apprID, executionv1.ApprovalOutcome_APPROVAL_OUTCOME_ALLOWED, f.account)))
	if r := f.request(id, apprID); r.Outcome != approval.OutcomeAllowed || r.DecidedBy != approval.ByAccount(f.account) {
		t.Fatalf("after the answer: %+v", r)
	}
	f.conns.take()
	f.reconnect()
	f.send(instA, held(id))
	if d := decisions(f.conns.take()); len(d) != 0 {
		t.Fatalf("an answered request's decision was sent again: %v", d)
	}
}

// A decision the worker's queue refused is sent again at the next check,
// once.
func TestRefusedDecisionIsSentAgainAtTheCheck(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, id := f.running(time.Hour)
	apprID := ids.New(ids.ApprovalRequest)
	f.send(instA, event(id, 2, askedMsg(id, apprID)))
	f.conns.take()
	f.conns.set(func(c *fakeConns) { c.full = true })
	if sent, err := f.svc.Decide(ctx, apprID, f.account, "deny"); err != nil || sent {
		t.Fatalf("decide on a full queue: %v, %v", sent, err)
	}
	f.svc.Check(ctx) // still full: kept
	f.conns.set(func(c *fakeConns) { c.full = false })
	f.svc.Check(ctx)
	d := decisions(f.conns.take())
	if len(d) != 1 || d[0].GetDecision() != executionv1.Decision_DECISION_DENY {
		t.Fatalf("after the check: %v", d)
	}
	f.svc.Check(ctx)
	if d := decisions(f.conns.take()); len(d) != 0 {
		t.Fatalf("sent again at a later check: %v", d)
	}
}

// The worker's too-late answer is in the timeline as too_late, and changes
// nothing about the request, which keeps the answer it had (here expired).
func TestTooLateIsRecordedInTheTimelineOnly(t *testing.T) {
	f := newFixture(t)
	_, id := f.running(time.Hour)
	apprID := ids.New(ids.ApprovalRequest)
	f.send(instA, event(id, 2, askedMsg(id, apprID)))
	f.send(instA, event(id, 3, answered(apprID, executionv1.ApprovalOutcome_APPROVAL_OUTCOME_EXPIRED, "")))
	f.send(instA, event(id, 4, answered(apprID, executionv1.ApprovalOutcome_APPROVAL_OUTCOME_TOO_LATE, f.account)))
	r := f.request(id, apprID)
	if r.Outcome != approval.OutcomeExpired || r.DecidedBy != (approval.Decider{}) {
		t.Fatalf("request %+v, want expired", r)
	}
	var outcomes []any
	for _, e := range f.events(id) {
		if e.Type == events.ExecutionApprovalAnswered {
			outcomes = append(outcomes, e.Payload["outcome"])
		}
	}
	if len(outcomes) != 2 || outcomes[0] != "expired" || outcomes[1] != "too_late" {
		t.Fatalf("answered events' outcomes %v", outcomes)
	}
	if lc := f.exec(id).LastContiguousSeq; lc != 4 {
		t.Fatalf("last contiguous %d", lc)
	}
}

// Requests nobody can answer any more are closed as cancelled: a lost
// execution's, a recovery end's, and those a complete timeline left
// pending, but only once that timeline is complete. Answered ones keep
// their answer.
func TestUnanswerableRequestsAreClosed(t *testing.T) {
	ctx := context.Background()
	cancelled := func(f *fixture, id, apprID string) bool {
		r := f.request(id, apprID)
		return r.Outcome == approval.OutcomeCancelled && r.DecidedBy == (approval.Decider{}) && r.DecidedAt != nil
	}

	t.Run("lost", func(t *testing.T) {
		f := newFixture(t)
		_, id := f.running(time.Minute)
		apprID := ids.New(ids.ApprovalRequest)
		f.send(instA, event(id, 2, askedMsg(id, apprID)))
		f.svc.Gone(ctx, f.from(instA))
		f.clock.Advance(10 * time.Minute)
		f.svc.Check(ctx)
		if !cancelled(f, id, apprID) {
			t.Fatalf("after lost: %+v", f.request(id, apprID))
		}
		if _, err := f.svc.Decide(ctx, apprID, f.account, "allow_once"); err == nil {
			t.Fatal("a closed request took a decision")
		}
	})

	t.Run("recovery end", func(t *testing.T) {
		f := newFixture(t)
		_, id := f.running(time.Hour)
		apprID := ids.New(ids.ApprovalRequest)
		f.send(instA, event(id, 2, askedMsg(id, apprID)))
		// The accepting instance's stop (and its cancelled answer) never
		// arrives; a restarted instance relays the end.
		f.reconnect()
		f.send(instB, endMsg(id, 4, executionv1.Outcome_OUTCOME_CANCELLED, executionv1.StopReason_STOP_REASON_WORKER_SHUTDOWN, true))
		if !cancelled(f, id, apprID) {
			t.Fatalf("after the recovery end: %+v", f.request(id, apprID))
		}
	})

	t.Run("complete timeline", func(t *testing.T) {
		f := newFixture(t)
		_, id := f.running(time.Hour)
		open, allowed := ids.New(ids.ApprovalRequest), ids.New(ids.ApprovalRequest)
		f.send(instA, event(id, 2, askedMsg(id, allowed)))
		f.send(instA, event(id, 3, answered(allowed, executionv1.ApprovalOutcome_APPROVAL_OUTCOME_ALLOWED, "policy")))
		f.send(instA, event(id, 4, askedMsg(id, open)))
		// The end arrives before its last event: nothing is closed yet,
		// the worker's answer may still be on its way.
		f.send(instA, succeeded(id, 5))
		if r := f.request(id, open); !r.Pending() {
			t.Fatalf("closed before the timeline was complete: %+v", r)
		}
		f.send(instA, event(id, 5, tool("ls")))
		if !cancelled(f, id, open) {
			t.Fatalf("after the timeline completed: %+v", f.request(id, open))
		}
		if r := f.request(id, allowed); r.Outcome != approval.OutcomeAllowed || r.DecidedBy != approval.ByPolicy() {
			t.Fatalf("an answered request changed: %+v", r)
		}
	})

	t.Run("complete across a control plane restart", func(t *testing.T) {
		f := newFixture(t)
		_, id := f.running(time.Hour)
		apprID := ids.New(ids.ApprovalRequest)
		f.send(instA, event(id, 2, askedMsg(id, apprID)))
		f.send(instA, succeeded(id, 3))
		// A new control plane does not know it waits for seq 3; the worker
		// sends the events again, then the end again.
		f.svc = f.newService()
		if err := f.svc.Recover(ctx); err != nil {
			t.Fatal(err)
		}
		f.send(instA, event(id, 3, tool("ls")))
		if r := f.request(id, apprID); !r.Pending() {
			t.Fatalf("closed before the end came again: %+v", r)
		}
		f.send(instA, succeeded(id, 3))
		if !cancelled(f, id, apprID) {
			t.Fatalf("after the repeated end: %+v", f.request(id, apprID))
		}
	})

	t.Run("end with everything stored", func(t *testing.T) {
		f := newFixture(t)
		_, id := f.running(time.Hour)
		apprID := ids.New(ids.ApprovalRequest)
		f.send(instA, event(id, 2, askedMsg(id, apprID)))
		f.send(instA, succeeded(id, 2))
		if !cancelled(f, id, apprID) {
			t.Fatalf("after the end: %+v", f.request(id, apprID))
		}
	})
}
