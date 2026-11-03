package runs_test

import (
	"context"
	"errors"
	"testing"
	"time"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/runs"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// Cases from #157's challenge.

// LOW-2: the first click counts even when the worker's queue refused it.
// Allow hits a full queue; a later Deny is refused, so the worker never
// gets a decision the person did not make first; the check sends Allow.
func TestTheFirstDecisionCountsThroughAFullQueue(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, id := f.running(time.Hour)
	apprID := ids.New(ids.ApprovalRequest)
	f.send(instA, event(id, 2, askedMsg(id, apprID)))
	f.conns.take()
	f.conns.set(func(c *fakeConns) { c.full = true })
	if sent, err := f.svc.Decide(ctx, apprID, f.account, "allow_once"); err != nil || sent {
		t.Fatalf("allow on a full queue: %v, %v", sent, err)
	}
	f.conns.set(func(c *fakeConns) { c.full = false })
	if _, err := f.svc.Decide(ctx, apprID, f.account, "deny"); !errors.Is(err, runs.ErrAlreadyDecided) {
		t.Fatalf("deny after allow: err = %v", err)
	}
	if d := decisions(f.conns.take()); len(d) != 0 {
		t.Fatalf("the refused click was sent: %v", d)
	}
	f.svc.Check(ctx)
	d := decisions(f.conns.take())
	if len(d) != 1 || d[0].GetDecision() != executionv1.Decision_DECISION_ALLOW_ONCE {
		t.Fatalf("after the check: %v", d)
	}
	// The same click again is answered, and sends the first one again.
	if sent, err := f.svc.Decide(ctx, apprID, f.account, "allow_once"); err != nil || !sent {
		t.Fatalf("allow again: %v, %v", sent, err)
	}
	if d := decisions(f.conns.take()); len(d) != 1 || d[0].GetDecision() != executionv1.Decision_DECISION_ALLOW_ONCE {
		t.Fatalf("sent again: %v", d)
	}
}

// LOW-1: the end can arrive before its last event, and that event can be
// the worker's answer. The answer is recorded before what the complete
// timeline leaves pending is closed, so the request keeps it.
func TestAnAnswerCompletingTheTimelineIsKept(t *testing.T) {
	f := newFixture(t)
	_, id := f.running(time.Hour)
	apprID := ids.New(ids.ApprovalRequest)
	f.send(instA, event(id, 2, askedMsg(id, apprID)))
	f.send(instA, succeeded(id, 3))
	f.send(instA, event(id, 3, answered(apprID, executionv1.ApprovalOutcome_APPROVAL_OUTCOME_EXPIRED, "")))
	if r := f.request(id, apprID); r.Outcome != approval.OutcomeExpired {
		t.Fatalf("request %+v, want expired", r)
	}
}

// LOW-3: expires_at is the control plane's receive time plus the worker's
// expiry, whatever the worker's clock says; Decide judges it on the control
// plane's clock. LOW-4: a click at expires_at is refused while the request
// is still pending here, and records nothing.
func TestExpiryIsTimedFromReceipt(t *testing.T) {
	ctx := context.Background()
	for name, skew := range map[string]time.Duration{"worker ahead": 2 * time.Hour, "worker behind": -2 * time.Hour} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			_, id := f.running(3 * time.Hour)
			f.clock.Advance(time.Minute)
			received := f.clock.Now()
			apprID := ids.New(ids.ApprovalRequest)
			m := askedMsg(id, apprID)
			m.AskedUnixMs = received.Add(skew).UnixMilli()
			f.send(instA, event(id, 2, m))
			r := f.request(id, apprID)
			if !r.ExpiresAt.Equal(received.Add(30*time.Minute)) || r.AskedAt.After(received) {
				t.Fatalf("asked %s expires %s; received %s", r.AskedAt, r.ExpiresAt, received)
			}
			f.clock.Advance(29 * time.Minute)
			if _, err := f.svc.Decide(ctx, apprID, f.account, "deny"); err != nil {
				t.Fatalf("a click before the expiry: %v", err)
			}
		})
	}

	f := newFixture(t)
	_, id := f.running(3 * time.Hour)
	apprID := ids.New(ids.ApprovalRequest)
	f.send(instA, event(id, 2, askedMsg(id, apprID)))
	f.clock.Advance(30 * time.Minute)
	if !f.request(id, apprID).Pending() {
		t.Fatal("not pending")
	}
	if _, err := f.svc.Decide(ctx, apprID, f.account, "allow_once"); !errors.Is(err, runs.ErrNotPending) {
		t.Fatalf("a click at the expiry: err = %v, want ErrNotPending", err)
	}
	if n := countType(f.events(id), events.ExecutionApprovalDecisionRequested); n != 0 {
		t.Fatalf("%d intents recorded for a refused click", n)
	}
}

// LOW-4: after a hello only the decisions of requests still pending are
// sent again, not those of answered ones on the same execution.
func TestOnlyPendingRequestsDecisionsAreSentAgain(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, id := f.running(time.Hour)
	done, open := ids.New(ids.ApprovalRequest), ids.New(ids.ApprovalRequest)
	f.send(instA, event(id, 2, askedMsg(id, done)))
	f.send(instA, event(id, 3, askedMsg(id, open)))
	for _, a := range []string{done, open} {
		if _, err := f.svc.Decide(ctx, a, f.account, "deny"); err != nil {
			t.Fatal(err)
		}
	}
	f.send(instA, event(id, 4, answered(done, executionv1.ApprovalOutcome_APPROVAL_OUTCOME_DENIED, f.account)))
	f.conns.take()
	f.reconnect()
	f.send(instA, held(id))
	d := decisions(f.conns.take())
	if len(d) != 1 || d[0].GetApprovalId() != open {
		t.Fatalf("sent again: %v, want only %s's", d, open)
	}
}

// failingApprovals fails the answers recorded in a transaction while
// armed, as a database error in the middle of an event's transaction would.
type failingApprovals struct {
	*outageStore
	armed bool
}

type failingApprovalsTx struct {
	store.Tx
	s *failingApprovals
}

func (s *failingApprovals) InTx(ctx context.Context, fn func(store.Tx) error) error {
	return s.outageStore.InTx(ctx, func(tx store.Tx) error { return fn(failingApprovalsTx{Tx: tx, s: s}) })
}

func (t failingApprovalsTx) DecideApprovalRequest(ctx context.Context, rep store.Reporter, id string, o approval.Outcome, by approval.Decider, at time.Time) (approval.Request, error) {
	if t.s.armed {
		return approval.Request{}, errDatabaseDown
	}
	return t.Tx.DecideApprovalRequest(ctx, rep, id, o, by, at)
}

// LOW-5: recording the worker's answer is part of the event's transaction.
// If it fails, the event is not stored either, the worker is asked to send
// it again, and the replay records the answer: the request is never left
// pending for the end to close as cancelled.
func TestAFailedAnswerIsRecordedOnReplay(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	fs := &failingApprovals{outageStore: f.st}
	f.svc = runs.New(fs, f.conns, f.clock, runs.Config{}, quiet)
	_, id := f.running(time.Hour)
	apprID := ids.New(ids.ApprovalRequest)
	f.send(instA, event(id, 2, askedMsg(id, apprID)))
	fs.armed = true
	answer := event(id, 3, answered(apprID, executionv1.ApprovalOutcome_APPROVAL_OUTCOME_ALLOWED, "policy"))
	f.send(instA, answer)
	if lc := f.exec(id).LastContiguousSeq; lc != 2 {
		t.Fatalf("the event was stored without its answer: last contiguous %d", lc)
	}
	fs.armed = false
	f.conns.take()
	f.svc.Check(ctx)
	if !has(f.conns.take(), "reply") {
		t.Fatal("the worker was not asked to send the event again")
	}
	f.send(instA, answer)
	f.send(instA, succeeded(id, 3))
	if r := f.request(id, apprID); r.Outcome != approval.OutcomeAllowed || r.DecidedBy != approval.ByPolicy() {
		t.Fatalf("request %+v, want allowed by the policy", r)
	}
}
