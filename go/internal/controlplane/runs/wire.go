package runs

import (
	"fmt"
	"slices"
	"strings"
	"time"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
)

// Translation between orchestrator.execution.v1 and the domain. Nothing
// else in the package touches the generated types' enums.

func dispatchMsg(run execution.AgentRun, e execution.Execution) *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_ExecutionDispatch{ExecutionDispatch: &executionv1.ExecutionDispatch{
		ExecutionId: e.ID, RunId: run.ID, Attempt: uint32(e.Attempt), AgentType: run.AgentType,
		Workspace: &executionv1.Workspace{RepoPath: run.Workspace.RepoPath, BaseRef: run.Workspace.BaseRef},
		Task:      run.Task,
		Limits: &executionv1.Limits{
			WallClockMs: uint64(run.Limits.WallClock.Milliseconds()),
			TokenLimit:  uint64(max(run.Limits.TokenLimit, 0)),
		},
		Policy: policyToProto(run.Limits.Policy),
		// As stored when it was first dispatched: never chosen again.
		Isolation: isolationToProto(e.Isolation),
	}}}
}

func cancelMsg(executionID string) *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_ExecutionCancel{
		ExecutionCancel: &executionv1.ExecutionCancel{ExecutionId: executionID},
	}}
}

func ackMsg(executionID string, lastContiguous uint64, endRecorded bool) *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_ExecutionEventsAck{
		ExecutionEventsAck: &executionv1.ExecutionEventsAck{
			ExecutionId: executionID, LastContiguousSeq: lastContiguous, EndRecorded: endRecorded,
		},
	}}
}

func decisionMsg(executionID, approvalID string, c approval.Choice, accountID string) *workerv1.ControlPlaneMessage {
	d := executionv1.Decision_DECISION_DENY
	if c == approval.AllowOnce {
		d = executionv1.Decision_DECISION_ALLOW_ONCE
	}
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_ApprovalDecision{
		ApprovalDecision: &executionv1.ApprovalDecision{
			ApprovalId: approvalID, ExecutionId: executionID, Decision: d, DecidedBy: accountID,
		},
	}}
}

func heldReplyMsg(answers []*executionv1.HeldExecutionsReply_Answer) *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_HeldExecutionsReply{
		HeldExecutionsReply: &executionv1.HeldExecutionsReply{Answers: answers},
	}}
}

// continueMsg asks the worker to send an execution's events again from
// lastContiguous + 1, and its end after them: a HeldExecutionsReply with
// one ACTION_CONTINUE, which the worker applies whenever it arrives on its
// current connection. The service sends it when events it was sent could
// not be stored (a database blip, an early seq), since the worker re-sends
// on its own only after a reconnect (D-039).
func continueMsg(executionID string, lastContiguous uint64) *workerv1.ControlPlaneMessage {
	return heldReplyMsg([]*executionv1.HeldExecutionsReply_Answer{{
		ExecutionId: executionID, Action: executionv1.HeldExecutionsReply_ACTION_CONTINUE, LastContiguousSeq: lastContiguous,
	}})
}

func policyToProto(p approval.PolicyName) executionv1.Policy {
	switch p {
	case approval.PolicyReadOnly:
		return executionv1.Policy_POLICY_READ_ONLY
	case approval.PolicyAsk:
		return executionv1.Policy_POLICY_ASK
	case approval.PolicyTrusted:
		return executionv1.Policy_POLICY_TRUSTED
	}
	return executionv1.Policy_POLICY_UNSPECIFIED
}

func isolationToProto(i execution.Isolation) executionv1.Isolation {
	switch i {
	case execution.IsolationRunUser:
		return executionv1.Isolation_ISOLATION_RUN_USER
	case execution.IsolationHost:
		return executionv1.Isolation_ISOLATION_HOST
	}
	return executionv1.Isolation_ISOLATION_UNSPECIFIED
}

func isolationName(i executionv1.Isolation) string {
	switch i {
	case executionv1.Isolation_ISOLATION_HOST:
		return string(execution.IsolationHost)
	case executionv1.Isolation_ISOLATION_RUN_USER:
		return string(execution.IsolationRunUser)
	case executionv1.Isolation_ISOLATION_CONTAINER:
		return "container"
	}
	return ""
}

var outcomes = map[executionv1.Outcome]execution.Outcome{
	executionv1.Outcome_OUTCOME_SUCCEEDED:     execution.OutcomeSucceeded,
	executionv1.Outcome_OUTCOME_FAILED:        execution.OutcomeFailed,
	executionv1.Outcome_OUTCOME_CANCELLED:     execution.OutcomeCancelled,
	executionv1.Outcome_OUTCOME_LIMIT_REACHED: execution.OutcomeLimitReached,
}

// stopReasons maps the wire's stop reasons onto the domain's.
// CREDENTIAL_REVOKED is a cancel the worker applied itself (failure model
// F11). UNKNOWN_EXECUTION has no mapping: it ends an execution this control
// plane said it does not have, and the worker never reports one.
var stopReasons = map[executionv1.StopReason]execution.StopReason{
	executionv1.StopReason_STOP_REASON_END_TURN:           execution.StopCompleted,
	executionv1.StopReason_STOP_REASON_CANCEL_REQUESTED:   execution.StopCancelRequested,
	executionv1.StopReason_STOP_REASON_WALL_CLOCK:         execution.StopWallClock,
	executionv1.StopReason_STOP_REASON_TOKENS:             execution.StopTokenLimit,
	executionv1.StopReason_STOP_REASON_AGENT_ERROR:        execution.StopAgentFailed,
	executionv1.StopReason_STOP_REASON_WORKER_SHUTDOWN:    execution.StopWorkerShutdown,
	executionv1.StopReason_STOP_REASON_WORKER_RESTARTED:   execution.StopWorkerRestarted,
	executionv1.StopReason_STOP_REASON_CREDENTIAL_REVOKED: execution.StopCancelRequested,
}

var terminations = map[executionv1.Termination]execution.Termination{
	executionv1.Termination_TERMINATION_VERIFIED:   execution.TerminationVerified,
	executionv1.Termination_TERMINATION_UNVERIFIED: execution.TerminationUnverified,
}

// endReport translates an ExecutionEnded. The domain checks the
// combination when it applies it. It depends only on the message, so a
// repeat translates to an identical report (execution.RepeatsEnd).
func endReport(m *executionv1.ExecutionEnded) (execution.EndReport, error) {
	o, ok := outcomes[m.GetOutcome()]
	if !ok {
		return execution.EndReport{}, fmt.Errorf("%w: outcome %s", execution.ErrInvalidEnd, m.GetOutcome())
	}
	reason, ok := stopReasons[m.GetStopReason()]
	if !ok {
		return execution.EndReport{}, fmt.Errorf("%w: stop reason %s", execution.ErrInvalidEnd, m.GetStopReason())
	}
	term, ok := terminations[m.GetTermination()]
	if !ok {
		return execution.EndReport{}, fmt.Errorf("%w: termination %s", execution.ErrInvalidEnd, m.GetTermination())
	}
	r := execution.EndReport{
		Outcome: o, StopReason: reason, Termination: term,
		Usage: execution.Usage{InputTokens: int64(min(m.GetUsage().GetInputTokens(), 1<<62)), OutputTokens: int64(min(m.GetUsage().GetOutputTokens(), 1<<62))},
	}
	for _, p := range m.GetLeftoverPids() {
		r.LeftoverPIDs = append(r.LeftoverPIDs, int(p))
	}
	if d := m.GetDiff(); d != nil {
		r.Diff = &execution.DiffSummary{
			BaseCommit: d.GetBaseCommit(), HeadCommit: d.GetHeadCommit(), FilesChanged: int(d.GetFilesChanged()),
			LinesAdded: int(min(d.GetLinesAdded(), 1<<31)), LinesDeleted: int(min(d.GetLinesDeleted(), 1<<31)),
			Bytes: int64(min(d.GetBytes(), 1<<62)), SHA256: d.GetSha256(), OmittedIncomplete: d.GetOmittedIncomplete(),
		}
		remaining := 32 // the store refuses beyond 32; the worker sends at most 16
		for _, o := range d.GetOmitted() {
			if remaining == 0 {
				break
			}
			p := o.GetPath()
			if len(p) > 1024 {
				p = p[:1024]
			}
			r.Diff.Omitted = append(r.Diff.Omitted, execution.OmittedFile{
				Path:  p,
				Bytes: int64(min(o.GetBytes(), 1<<62)),
				Added: o.GetAdded(), Modified: o.GetModified(),
			})
			remaining--
		}
	}
	return r, nil
}

var approvalOutcomes = map[executionv1.ApprovalOutcome]approval.Outcome{
	executionv1.ApprovalOutcome_APPROVAL_OUTCOME_ALLOWED:   approval.OutcomeAllowed,
	executionv1.ApprovalOutcome_APPROVAL_OUTCOME_DENIED:    approval.OutcomeDenied,
	executionv1.ApprovalOutcome_APPROVAL_OUTCOME_EXPIRED:   approval.OutcomeExpired,
	executionv1.ApprovalOutcome_APPROVAL_OUTCOME_CANCELLED: approval.OutcomeCancelled,
}

// tooLate is the approval_answered outcome the ledger records for a
// person's decision that reached the worker after the request was answered
// (APPROVAL_OUTCOME_TOO_LATE). The request keeps its own outcome.
const tooLate = "too_late"

// answer translates an ApprovalAnswered into what the store records. ok is
// false when it cannot be recorded as reported, a too-late decision
// included: that changes no request.
func answer(a *executionv1.ApprovalAnswered) (o approval.Outcome, by approval.Decider, ok bool) {
	o, ok = approvalOutcomes[a.GetOutcome()]
	if !ok {
		return "", approval.Decider{}, false
	}
	switch o {
	case approval.OutcomeExpired, approval.OutcomeCancelled:
		return o, approval.Decider{}, true
	}
	switch d := a.GetDecidedBy(); {
	case d == string(approval.DecidedByPolicy):
		return o, approval.ByPolicy(), true
	case ids.Valid(ids.Account, d):
		return o, approval.ByAccount(d), true
	}
	return "", approval.Decider{}, false
}

// request translates an ApprovalAsked, received at received on the control
// plane's clock, into a pending request. The worker enforces the expiry on
// its own clock; expires_at is the control plane's estimate of it, so it is
// timed from received, never from the worker's asked_unix_ms: a worker
// clock that is off would otherwise move it (Decide refuses a click after
// it). asked_at is the worker's time, for display, but never later than
// received. One without a valid approval id or a positive expiry is not a
// request the store can hold.
func request(m *executionv1.ApprovalAsked, received time.Time) (approval.Request, error) {
	received = received.UTC()
	asked := received
	if ms := m.GetAskedUnixMs(); ms > 0 {
		if w := time.UnixMilli(ms).UTC(); w.Before(received) {
			asked = w
		}
	}
	tc := m.GetToolCall()
	call := approval.ToolCall{Title: tc.GetTitle(), Kind: approval.ToolKind(tc.GetKind()), Paths: slices.Clone(tc.GetPaths())}
	expires := time.Duration(min(m.GetExpiresAfterMs(), uint64(24*time.Hour/time.Millisecond))) * time.Millisecond
	if expires <= 0 {
		return approval.Request{}, fmt.Errorf("%w: no expiry", approval.ErrInvalidRequest)
	}
	return approval.NewRequest(m.GetApprovalId(), m.GetExecutionId(), call, asked, received.Add(expires))
}

// storedEvent translates one ExecutionEvent into the ledger entry the store
// numbers. Its content depends only on the message, so a resent event
// compares equal to the stored one (events.SameContent), and a different
// event at the same seq does not.
func storedEvent(m *executionv1.ExecutionEvent) store.ExecutionEvent {
	at := time.UnixMilli(m.GetTimeUnixMs()).UTC()
	ev := store.ExecutionEvent{Seq: m.GetSeq()}
	var (
		t       events.Type
		payload map[string]any
	)
	switch k := m.GetKind().(type) {
	case *executionv1.ExecutionEvent_Started:
		t, payload = events.ExecutionStarted, map[string]any{
			"worktree_path": k.Started.GetWorktreePath(), "branch": k.Started.GetBranch(),
			"base_commit": k.Started.GetBaseCommit(), "isolation": isolationName(k.Started.GetIsolation()),
		}
	case *executionv1.ExecutionEvent_ToolCall:
		tc := k.ToolCall
		t = events.ExecutionToolCallStarted
		switch tc.GetStatus() {
		case executionv1.ToolCallStatus_TOOL_CALL_STATUS_COMPLETED, executionv1.ToolCallStatus_TOOL_CALL_STATUS_FAILED:
			t = events.ExecutionToolCallFinished
		}
		payload = map[string]any{
			"tool_call_id": tc.GetToolCallId(), "title": tc.GetTitle(), "kind": tc.GetKind(),
			"status": toolStatusName(tc.GetStatus()), "paths": nonNil(tc.GetPaths()),
		}
	case *executionv1.ExecutionEvent_MessageSummary:
		// Only the final message's text is kept (state model).
		t, payload = events.ExecutionMessageReported, map[string]any{"final": k.MessageSummary.GetFinal()}
		if k.MessageSummary.GetFinal() {
			payload["text"] = logging.Redact(k.MessageSummary.GetText())
		}
	case *executionv1.ExecutionEvent_Usage:
		u := k.Usage
		t, payload = events.ExecutionUsageReported, map[string]any{
			"input_tokens": u.GetInputTokens(), "output_tokens": u.GetOutputTokens(), "total_tokens": u.GetTotalTokens(),
			"cost_micros": u.GetCostMicros(), "currency": u.GetCurrency(),
		}
	case *executionv1.ExecutionEvent_ApprovalAsked:
		a := k.ApprovalAsked
		t, payload = events.ExecutionApprovalAsked, map[string]any{
			"approval_request_id": a.GetApprovalId(), "title": a.GetToolCall().GetTitle(),
			"kind": a.GetToolCall().GetKind(), "paths": nonNil(a.GetToolCall().GetPaths()),
			"expires_after_ms": a.GetExpiresAfterMs(),
		}
	case *executionv1.ExecutionEvent_ApprovalAnswered:
		a := k.ApprovalAnswered
		o, _, _ := answer(a)
		outcome := string(o)
		if a.GetOutcome() == executionv1.ApprovalOutcome_APPROVAL_OUTCOME_TOO_LATE {
			outcome = tooLate
		}
		t, payload = events.ExecutionApprovalAnswered, map[string]any{
			"approval_request_id": a.GetApprovalId(), "outcome": outcome, "decided_by": a.GetDecidedBy(),
		}
	case *executionv1.ExecutionEvent_LimitReached:
		t, payload = events.ExecutionLimitReached, map[string]any{"reason": string(stopReasons[k.LimitReached.GetReason()])}
	case *executionv1.ExecutionEvent_Gap:
		t, payload = events.ExecutionEventsDropped, map[string]any{}
		ev.Gap = &execution.SeqRange{From: k.Gap.GetCoversFrom(), To: k.Gap.GetCoversTo()}
	default:
		// No kind, or one this control plane does not know: it still takes
		// its seq.
		t, payload = events.ExecutionOtherReported, map[string]any{}
	}
	ev.Event = events.New(t, events.SubjectExecution, m.GetExecutionId(), at, payload)
	return ev
}

func toolStatusName(s executionv1.ToolCallStatus) string {
	return strings.ToLower(strings.TrimPrefix(s.String(), "TOOL_CALL_STATUS_"))
}

func refusalName(r executionv1.ExecutionRefused_Reason) string {
	return strings.ToLower(strings.TrimPrefix(r.String(), "REASON_"))
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
