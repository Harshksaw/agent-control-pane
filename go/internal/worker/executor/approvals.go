package executor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	acp "github.com/caelis-labs/acp-go-sdk"

	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// Approvals (design §6, plan task A7). Every permission request the agent
// makes is decided here, on the worker:
//
//   - The run's policy decides it first, through Classify, which resolves
//     the worktree and every path on this host (symlinks included) before
//     the pure policy compares them (D-042). Allow and deny are answered at
//     once, decided by "policy".
//   - "Ask" waits for a person. The request gets an id, its approval_asked
//     event is buffered (fsynced before it is sent, and never compacted),
//     and the pump also hands it to the Sender as a request of its own
//     while it is pending (SendApprovalAsked); a new connection asks for
//     the pending ones again (PendingApprovals). While the control plane
//     is away it simply waits: a lost connection never answers anything.
//   - One expiry rule: at ApprovalExpiry after asking, on this process's
//     clock, the request is denied (expired), whether or not the control
//     plane is reachable.
//   - A person's decision (Decide) is an intent: applied only while the
//     request is pending. A repeat of the applied decision changes nothing;
//     any other decision after the answer is recorded as too late, once.
//   - A stop answers a pending request cancelled (design §5 step 1), as
//     does the agent withdrawing it.
//
// Only "this once" options are ever chosen: an allow answers the agent's
// allow_once option, a deny its reject_once option (or cancelled, if it
// offers none). The approval_answered event is the record of each answer.
//
// Pending requests live in memory: a restarted worker stops every
// execution an earlier process ran, so nothing can answer them after a
// restart, and the control plane closes them when the recovery end
// arrives.

// DefaultApprovalExpiry is how long a request waits for a person before it
// is denied (design §6).
const DefaultApprovalExpiry = 30 * time.Minute

// Approval answers, as Approval.Decision has them.
const (
	DecisionAllow     = "allow"
	DecisionDeny      = "deny"
	DecisionExpired   = "expired"
	DecisionCancelled = "cancelled"
	// DecisionTooLate is not an answer to the request: a person's decision
	// reached the worker after the request was answered, and was not
	// applied.
	DecisionTooLate = "too_late"
)

// ByPolicy is Approval.By for an answer the policy gave.
const ByPolicy = "policy"

// ErrUnknownApproval is Decide's error for an approval id this process
// never asked for the execution.
var ErrUnknownApproval = errors.New("unknown approval request")

// approvalAnswer is how a request was answered.
type approvalAnswer struct {
	decision string
	by       string
}

// pendingApproval is a request waiting for a person.
type pendingApproval struct {
	asked Event // its approval_asked event, as buffered
	// result takes the one answer that wins (answerLocked).
	result chan approvalAnswer
}

// answerLocked answers the pending request id, if it still is, and
// reports whether it did. Exactly one answer wins: a decision, the
// expiry, a stop or the agent withdrawing it. x.mu is held.
func (x *execution) answerLocked(id string, a approvalAnswer) bool {
	p, ok := x.pending[id]
	if !ok {
		return false
	}
	delete(x.pending, id)
	x.answered[id] = a
	p.result <- a
	return true
}

func (x *execution) answer(id string, a approvalAnswer) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.answerLocked(id, a)
}

// pendingAsked reports whether ev is the approval_asked event of a request
// still waiting for a person.
func (x *execution) pendingAsked(ev Event) bool {
	if ev.Kind != KindApprovalAsked || ev.Approval == nil {
		return false
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	_, ok := x.pending[ev.Approval.ID]
	return ok
}

func (x *execution) onPermission(ctx context.Context, p acp.RequestPermissionRequest) acp.RequestPermissionResponse {
	x.flushMessage(false)
	call := approval.ToolCall{Paths: paths(p.ToolCall.Locations)}
	if p.ToolCall.Title != nil {
		call.Title = *p.ToolCall.Title
	}
	if p.ToolCall.Kind != nil {
		call.Kind = approval.ToolKind(*p.ToolCall.Kind)
	}
	var offered []string
	for _, o := range p.Options {
		offered = append(offered, string(o.Kind))
	}

	x.mu.Lock()
	policy := approval.Policy{Name: approval.PolicyName(x.rec.Dispatch.Policy), Worktree: x.workdir}
	x.mu.Unlock()
	verdict := Classify(policy, call)

	id := ids.New(ids.ApprovalRequest)
	asked := Event{Kind: KindApprovalAsked, Approval: &Approval{
		ID: id, ToolCallID: string(p.ToolCall.ToolCallId), Title: call.Title, Kind: string(call.Kind),
		Paths: call.Paths, Options: offered, Expires: x.e.cfg.ApprovalExpiry,
	}}

	var a approvalAnswer
	switch verdict {
	case approval.VerdictAllow, approval.VerdictDeny:
		a = approvalAnswer{DecisionAllow, ByPolicy}
		if verdict == approval.VerdictDeny {
			a.decision = DecisionDeny
		}
		x.mu.Lock()
		x.emitLocked(asked)
		// Answered already: a person's decision on it is too late.
		x.answered[id] = a
		x.mu.Unlock()
	default:
		a = x.waitForPerson(ctx, id, asked)
	}

	resp := acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}
	switch a.decision {
	case DecisionAllow:
		if o, ok := option(p.Options, acp.PermissionOptionKindAllowOnce); ok {
			resp = selected(o)
			break
		}
		// The agent offers no way to allow this once ("always" is never
		// chosen): it is refused, by the worker.
		a = approvalAnswer{DecisionDeny, ByPolicy}
		fallthrough
	case DecisionDeny, DecisionExpired:
		if o, ok := option(p.Options, acp.PermissionOptionKindRejectOnce); ok {
			resp = selected(o)
		}
	}
	x.emit(Event{Kind: KindApprovalAnswered, Approval: &Approval{
		ID: id, ToolCallID: string(p.ToolCall.ToolCallId), Decision: a.decision, By: a.by,
	}})
	return resp
}

// waitForPerson buffers the request, registers it pending and waits for
// its one answer: a person's decision, the expiry, a stop, or the agent
// withdrawing it.
func (x *execution) waitForPerson(ctx context.Context, id string, asked Event) approvalAnswer {
	p := &pendingApproval{result: make(chan approvalAnswer, 1)}
	x.mu.Lock()
	// The event and the registration under one lock: the pump, which
	// hands a pending request to the Sender after its event, sees both or
	// neither.
	if ev, ok := x.emitLocked(asked); ok {
		p.asked = ev
	} else {
		p.asked = asked
	}
	x.pending[id] = p
	x.mu.Unlock()

	stopExpiry := x.e.cfg.AfterFunc(x.e.cfg.ApprovalExpiry, func() {
		x.answer(id, approvalAnswer{decision: DecisionExpired})
	})
	defer stopExpiry()
	select {
	case a := <-p.result:
		return a
	case <-x.stopCh:
	case <-ctx.Done():
	}
	// A decision or the expiry may have won the race; the first answer
	// stands either way.
	x.answer(id, approvalAnswer{decision: DecisionCancelled})
	return <-p.result
}

func option(opts []acp.PermissionOption, kind acp.PermissionOptionKind) (acp.PermissionOption, bool) {
	for _, o := range opts {
		if o.Kind == kind {
			return o, true
		}
	}
	return acp.PermissionOption{}, false
}

func selected(o acp.PermissionOption) acp.RequestPermissionResponse {
	return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeSelected(o.OptionId)}
}

// Decide applies a person's decision to a pending request of the
// execution: c is approval.AllowOnce or approval.Deny, by the deciding
// account. It is applied only while the request is pending (design §6);
// the request's approval_answered event is the record. A repeat of the
// decision that was applied changes nothing. Any other decision on an
// answered request (expired, cancelled, answered at once by the policy,
// or decided by another click) is recorded once as an approval_answered
// event with DecisionTooLate, unless the execution has ended: nothing
// follows its end report. An approval id this process never asked for the
// execution (one an earlier worker process asked) is ErrUnknownApproval,
// and records nothing.
func (e *Executor) Decide(executionID, approvalID string, c approval.Choice, by string) error {
	var d string
	switch c {
	case approval.AllowOnce:
		d = DecisionAllow
	case approval.Deny:
		d = DecisionDeny
	default:
		return fmt.Errorf("%w: %q", approval.ErrInvalidDecision, c)
	}
	if !ids.Valid(ids.Account, by) {
		return fmt.Errorf("%w: decided by %q, not an account", approval.ErrInvalidDecision, by)
	}
	x, err := e.get(executionID)
	if err != nil {
		return err
	}
	want := approvalAnswer{decision: d, by: by}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.answerLocked(approvalID, want) {
		return nil
	}
	got, ok := x.answered[approvalID]
	switch {
	case !ok:
		return fmt.Errorf("%w %s of execution %s", ErrUnknownApproval, approvalID, executionID)
	case got == want:
		return nil // the decision already applied, sent again
	}
	key := approvalID + "/" + d + "/" + by
	if x.late[key] {
		return nil
	}
	x.late[key] = true
	x.emitLocked(Event{Kind: KindApprovalAnswered, Approval: &Approval{ID: approvalID, Decision: DecisionTooLate, By: by}})
	return nil
}

// PendingApprovals returns the approval_asked events of the execution's
// requests still waiting for a person, in seq order: what a new connection
// sends again once it has taken the execution up.
func (e *Executor) PendingApprovals(executionID string) ([]Event, error) {
	x, err := e.get(executionID)
	if err != nil {
		return nil, err
	}
	x.mu.Lock()
	out := make([]Event, 0, len(x.pending))
	for _, p := range x.pending {
		out = append(out, p.asked)
	}
	x.mu.Unlock()
	slices.SortFunc(out, func(a, b Event) int {
		switch {
		case a.Seq < b.Seq:
			return -1
		case a.Seq > b.Seq:
			return 1
		}
		return 0
	})
	return out, nil
}
