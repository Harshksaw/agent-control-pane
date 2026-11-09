package runbridge

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/agents"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
)

// Translation between orchestrator.execution.v1 and the executor's own
// types. Every string that leaves is valid UTF-8 and capped, so a frame is
// never dropped by the writer as unencodable, nor refused by the control
// plane's read limit: a dropped frame would leave a hole in an execution's
// seqs that nothing resends until the next reconnect.

// Caps on what one frame carries.
const (
	maxTitle  = 1 << 10
	maxDetail = 4 << 10
	maxPath   = 1 << 10
	maxPaths  = 16 << 10 // all of one tool call's paths
	maxPIDs   = 256
	// maxFrame is what a message may take. It leaves MaxFrameBytes room
	// for the envelope.
	maxFrame = workerws.MaxFilesPartBytes
)

// clean makes s valid UTF-8 and at most n bytes, cut at a rune boundary.
func clean(s string, n int) string {
	s = strings.ToValidUTF8(s, "�")
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

func cleanPaths(paths []string) []string {
	var out []string
	total := 0
	for _, p := range paths {
		p = clean(p, maxPath)
		if total += len(p); total > maxPaths {
			break
		}
		out = append(out, p)
	}
	return out
}

func unixMS(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// ---- control plane -> executor -----------------------------------------

// refusal is a dispatch refused before it reaches the executor.
type refusal struct {
	reason executionv1.ExecutionRefused_Reason
	detail string
}

// fromDispatch translates a dispatch. The protocol's unspecified values
// are refused as invalid here: the executor reads an empty isolation as
// host, and has no container isolation.
func fromDispatch(m *executionv1.ExecutionDispatch) (executor.Dispatch, *refusal) {
	d := executor.Dispatch{
		ExecutionID: m.GetExecutionId(),
		RunID:       m.GetRunId(),
		Attempt:     int(m.GetAttempt()),
		AgentType:   m.GetAgentType(),
		Workspace:   executor.Workspace{RepoPath: m.GetWorkspace().GetRepoPath(), BaseRef: m.GetWorkspace().GetBaseRef()},
		Task:        m.GetTask(),
		Limits: executor.Limits{
			Duration: time.Duration(min(m.GetLimits().GetWallClockMs(), uint64(math.MaxInt64/int64(time.Millisecond)))) * time.Millisecond,
			Tokens:   int64(min(m.GetLimits().GetTokenLimit(), math.MaxInt64)),
		},
	}
	invalid := func(format string, args ...any) (executor.Dispatch, *refusal) {
		return d, &refusal{reason: executionv1.ExecutionRefused_REASON_INVALID, detail: fmt.Sprintf(format, args...)}
	}
	if m.GetLimits().GetWallClockMs() == 0 {
		return invalid("a wall-clock limit is required")
	}
	switch m.GetPolicy() {
	case executionv1.Policy_POLICY_READ_ONLY:
		d.Policy = agents.PolicyReadOnly
	case executionv1.Policy_POLICY_ASK:
		d.Policy = agents.PolicyAsk
	case executionv1.Policy_POLICY_TRUSTED:
		d.Policy = agents.PolicyTrusted
	default:
		return invalid("unknown approval policy %s", m.GetPolicy())
	}
	switch m.GetIsolation() {
	case executionv1.Isolation_ISOLATION_HOST:
		d.Isolation = executor.IsolationHost
	case executionv1.Isolation_ISOLATION_RUN_USER:
		d.Isolation = executor.IsolationRunUser
	case executionv1.Isolation_ISOLATION_CONTAINER:
		return d, &refusal{reason: executionv1.ExecutionRefused_REASON_ISOLATION_UNAVAILABLE, detail: "isolation unavailable: this worker has no container isolation"}
	default:
		return invalid("unknown isolation %s", m.GetIsolation())
	}
	return d, nil
}

// refusedReason is the protocol's reason for the executor's.
func refusedReason(r executor.RefusalReason) executionv1.ExecutionRefused_Reason {
	switch r {
	case executor.RefusedInvalid:
		return executionv1.ExecutionRefused_REASON_INVALID
	case executor.RefusedUnknownAgent:
		return executionv1.ExecutionRefused_REASON_UNKNOWN_AGENT
	case executor.RefusedNoSuchRepo:
		return executionv1.ExecutionRefused_REASON_NO_SUCH_REPO
	case executor.RefusedIsolationUnavailable:
		return executionv1.ExecutionRefused_REASON_ISOLATION_UNAVAILABLE
	case executor.RefusedLingeringUnavailable:
		return executionv1.ExecutionRefused_REASON_LINGERING_UNAVAILABLE
	case executor.RefusedAgentSettings:
		return executionv1.ExecutionRefused_REASON_AGENT_SETTINGS
	case executor.RefusedSignIn:
		return executionv1.ExecutionRefused_REASON_SIGN_IN_UNAVAILABLE
	}
	return executionv1.ExecutionRefused_REASON_UNSPECIFIED
}

// ---- executor -> control plane -----------------------------------------

func wrap(body any) *workerv1.WorkerMessage {
	switch b := body.(type) {
	case *executionv1.HeldExecutions:
		return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_HeldExecutions{HeldExecutions: b}}
	case *executionv1.ExecutionAccepted:
		return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ExecutionAccepted{ExecutionAccepted: b}}
	case *executionv1.ExecutionRefused:
		return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ExecutionRefused{ExecutionRefused: b}}
	case *executionv1.ExecutionEvent:
		return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ExecutionEvent{ExecutionEvent: b}}
	case *executionv1.ExecutionEnded:
		return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ExecutionEnded{ExecutionEnded: b}}
	case *executionv1.ApprovalAsked:
		return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ApprovalAsked{ApprovalAsked: b}}
	}
	panic(fmt.Sprintf("runbridge: no WorkerMessage body for %T", body))
}

func stateOf(s executor.State) executionv1.ExecutionAccepted_State {
	switch s {
	case executor.StateAccepted:
		return executionv1.ExecutionAccepted_STATE_ACCEPTED
	case executor.StateRunning:
		return executionv1.ExecutionAccepted_STATE_RUNNING
	case executor.StateEnded:
		return executionv1.ExecutionAccepted_STATE_ENDED
	}
	return executionv1.ExecutionAccepted_STATE_UNSPECIFIED
}

func heldMessage(held []executor.Held) *workerv1.WorkerMessage {
	m := &executionv1.HeldExecutions{}
	for _, h := range held {
		m.Executions = append(m.Executions, &executionv1.HeldExecutions_Held{
			ExecutionId: h.ExecutionID, LastSeq: h.LastSeq, State: stateOf(h.State),
		})
	}
	return wrap(m)
}

func refusedMessage(id string, reason executionv1.ExecutionRefused_Reason, detail string) *workerv1.WorkerMessage {
	return wrap(&executionv1.ExecutionRefused{ExecutionId: clean(id, maxTitle), Reason: reason, Detail: clean(detail, maxDetail)})
}

func acceptedMessage(r executor.Reply) *workerv1.WorkerMessage {
	m := &executionv1.ExecutionAccepted{ExecutionId: r.ExecutionID, State: stateOf(r.State), InstanceId: r.InstanceID}
	if r.End != nil {
		m.Ended = ended(r.ExecutionID, *r.End)
	}
	return wrap(m)
}

// endedMessage is the end report as sent; recovery marks it the recovery
// end report, as from an instance other than the accepting one.
func endedMessage(id string, end executor.EndReport, recovery bool) *workerv1.WorkerMessage {
	m := ended(id, end)
	m.Recovery = m.Recovery || recovery
	return wrap(m)
}

// gapMessage is a gap event covering from..to, for seqs the control plane
// lacks and the buffer no longer holds.
func gapMessage(id string, from, to uint64, at time.Time) *workerv1.WorkerMessage {
	return eventMessage(id, executor.Event{Seq: from, Time: at, Kind: executor.KindGap, Gap: &executor.Gap{Through: to, Events: int(to - from + 1)}})
}

func ended(id string, end executor.EndReport) *executionv1.ExecutionEnded {
	reason, lossy := stopReason(end.StopReason)
	var detail []string
	if lossy {
		// The protocol has a coarser reason: say which it was.
		detail = append(detail, string(end.StopReason))
	}
	if end.AgentStopReason != "" && end.StopReason == executor.StopAgent {
		detail = append(detail, "agent stop reason "+end.AgentStopReason)
	}
	for _, s := range []string{end.Error, end.TerminationNote} {
		if s != "" {
			detail = append(detail, s)
		}
	}
	m := &executionv1.ExecutionEnded{
		ExecutionId: id,
		Outcome:     outcome(end.Outcome),
		StopReason:  reason,
		Termination: termination(end.Termination),
		Usage:       usage(end.Usage),
		EndedUnixMs: unixMS(end.EndedAt),
		LastSeq:     end.LastSeq,
		Detail:      clean(strings.Join(detail, ": "), maxDetail),
		Recovery:    end.Recovery,
	}
	for i, pid := range end.LeftoverPIDs {
		if i == maxPIDs {
			break
		}
		m.LeftoverPids = append(m.LeftoverPids, int32(pid))
	}
	if end.Branch != "" || end.BaseCommit != "" {
		m.Diff = &executionv1.DiffSummary{BaseCommit: clean(end.BaseCommit, maxTitle), Branch: clean(end.Branch, maxTitle)}
		if d := end.Diff; d != nil {
			m.Diff = DiffSummary(*d, end.Branch)
		}
	}
	return m
}

// DiffSummary is the protocol's DiffSummary of d, on branch.
func DiffSummary(d executor.DiffSummary, branch string) *executionv1.DiffSummary {
	return &executionv1.DiffSummary{
		BaseCommit: clean(d.BaseCommit, maxTitle), HeadCommit: clean(d.HeadCommit, maxTitle), Branch: clean(branch, maxTitle),
		FilesChanged: uint32(min(max(d.FilesChanged, 0), 1<<31)), LinesAdded: uint64(max(d.LinesAdded, 0)),
		LinesDeleted: uint64(max(d.LinesDeleted, 0)), Bytes: uint64(max(d.Bytes, 0)), Sha256: clean(d.SHA256, maxTitle),
		Omitted: omittedFiles(d, 16), OmittedIncomplete: d.OmittedIncomplete,
	}
}

// omittedFiles is the wire's omitted list of d's: paths are cleaned the
// way protocol strings must be, and at most limit entries go over, so a
// strange repository cannot grow an end report.
func omittedFiles(d executor.DiffSummary, limit int) []*executionv1.OmittedFile {
	kept := make([]*executionv1.OmittedFile, 0, min(len(d.OmittedFiles), limit))
	for i, o := range d.OmittedFiles {
		if i == limit {
			break
		}
		kept = append(kept, &executionv1.OmittedFile{
			Path:     clean(o.Path, 768),
			Bytes:    uint64(max(o.Bytes, 0)),
			Added:    o.Added,
			Modified: o.Modified,
		})
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}

func outcome(o executor.Outcome) executionv1.Outcome {
	switch o {
	case executor.OutcomeSucceeded:
		return executionv1.Outcome_OUTCOME_SUCCEEDED
	case executor.OutcomeFailed:
		return executionv1.Outcome_OUTCOME_FAILED
	case executor.OutcomeCancelled:
		return executionv1.Outcome_OUTCOME_CANCELLED
	case executor.OutcomeLimitReached:
		return executionv1.Outcome_OUTCOME_LIMIT_REACHED
	}
	return executionv1.Outcome_OUTCOME_UNSPECIFIED
}

// stopReason is the protocol's stop reason for the executor's. lossy says
// the protocol's is coarser: the agent's own failures and the workspace's
// are all STOP_REASON_AGENT_ERROR, and the end's detail names which.
func stopReason(r executor.StopReason) (executionv1.StopReason, bool) {
	switch r {
	case executor.StopEndTurn:
		return executionv1.StopReason_STOP_REASON_END_TURN, false
	case executor.StopCancelled:
		return executionv1.StopReason_STOP_REASON_CANCEL_REQUESTED, false
	case executor.StopWallClock:
		return executionv1.StopReason_STOP_REASON_WALL_CLOCK, false
	case executor.StopWorkerShutdown:
		return executionv1.StopReason_STOP_REASON_WORKER_SHUTDOWN, false
	case executor.StopWorkerRestarted:
		return executionv1.StopReason_STOP_REASON_WORKER_RESTARTED, false
	case executor.StopRevoked:
		return executionv1.StopReason_STOP_REASON_CREDENTIAL_REVOKED, false
	case executor.StopUnknownExecution:
		return executionv1.StopReason_STOP_REASON_UNKNOWN_EXECUTION, false
	case executor.StopAgent, executor.StopAgentExited, executor.StopAgentFailed,
		executor.StopModeMismatch, executor.StopWorkspaceFailed:
		return executionv1.StopReason_STOP_REASON_AGENT_ERROR, true
	}
	return executionv1.StopReason_STOP_REASON_UNSPECIFIED, true
}

func termination(t executor.Termination) executionv1.Termination {
	switch t {
	case executor.TerminationVerified:
		return executionv1.Termination_TERMINATION_VERIFIED
	case executor.TerminationUnverified:
		return executionv1.Termination_TERMINATION_UNVERIFIED
	}
	return executionv1.Termination_TERMINATION_UNSPECIFIED
}

// usage reads an ACP usage_update as the agent sent it. ACP reports the
// session's cost and its context window (used, size), not token counts,
// so only the cost is carried; the token fields stay zero (not reported).
func usage(raw json.RawMessage) *executionv1.Usage {
	if len(raw) == 0 {
		return nil
	}
	var u struct {
		Cost *struct {
			Amount   float64 `json:"amount"`
			Currency string  `json:"currency"`
		} `json:"cost"`
	}
	if json.Unmarshal(raw, &u) != nil || u.Cost == nil {
		return nil
	}
	m := &executionv1.Usage{Currency: clean(u.Cost.Currency, 16)}
	if a := u.Cost.Amount * 1e6; a > 0 && a < math.MaxUint64 {
		m.CostMicros = uint64(math.Round(a))
	}
	return m
}

func isolation(s string) executionv1.Isolation {
	switch executor.Isolation(s) {
	case executor.IsolationHost:
		return executionv1.Isolation_ISOLATION_HOST
	case executor.IsolationRunUser:
		return executionv1.Isolation_ISOLATION_RUN_USER
	}
	return executionv1.Isolation_ISOLATION_UNSPECIFIED
}

// toolStatus is the protocol's status for an ACP tool call status.
func toolStatus(s string) executionv1.ToolCallStatus {
	switch s {
	case "pending":
		return executionv1.ToolCallStatus_TOOL_CALL_STATUS_PENDING
	case "in_progress":
		return executionv1.ToolCallStatus_TOOL_CALL_STATUS_IN_PROGRESS
	case "completed":
		return executionv1.ToolCallStatus_TOOL_CALL_STATUS_COMPLETED
	case "failed":
		return executionv1.ToolCallStatus_TOOL_CALL_STATUS_FAILED
	}
	return executionv1.ToolCallStatus_TOOL_CALL_STATUS_UNSPECIFIED
}

// decisions are the answers a person may give a request whose agent
// offered these option kinds: allow once if it offers allow_once, and deny
// always (the worker can always refuse: reject_once, or cancelled if the
// agent offers no such option). "Always" options are never offered (v1
// answers this once only).
func decisions(kinds []string) []executionv1.Decision {
	var out []executionv1.Decision
	if slices.Contains(kinds, "allow_once") {
		out = append(out, executionv1.Decision_DECISION_ALLOW_ONCE)
	}
	return append(out, executionv1.Decision_DECISION_DENY)
}

func approvalOutcome(d string) executionv1.ApprovalOutcome {
	switch d {
	case executor.DecisionAllow:
		return executionv1.ApprovalOutcome_APPROVAL_OUTCOME_ALLOWED
	case executor.DecisionDeny:
		return executionv1.ApprovalOutcome_APPROVAL_OUTCOME_DENIED
	case executor.DecisionExpired:
		return executionv1.ApprovalOutcome_APPROVAL_OUTCOME_EXPIRED
	case executor.DecisionCancelled:
		return executionv1.ApprovalOutcome_APPROVAL_OUTCOME_CANCELLED
	case executor.DecisionTooLate:
		return executionv1.ApprovalOutcome_APPROVAL_OUTCOME_TOO_LATE
	}
	return executionv1.ApprovalOutcome_APPROVAL_OUTCOME_UNSPECIFIED
}

// choice is the executor's choice for a person's decision; ok is false for
// DECISION_UNSPECIFIED or one this worker does not know, which is ignored.
func choice(d executionv1.Decision) (approval.Choice, bool) {
	switch d {
	case executionv1.Decision_DECISION_ALLOW_ONCE:
		return approval.AllowOnce, true
	case executionv1.Decision_DECISION_DENY:
		return approval.Deny, true
	}
	return "", false
}

// asked is the ApprovalAsked of an approval_asked event, for the event and
// for the request sent on its own.
func asked(id string, ev executor.Event) *executionv1.ApprovalAsked {
	a := ev.Approval
	return &executionv1.ApprovalAsked{
		ApprovalId:     clean(a.ID, maxTitle),
		ExecutionId:    id,
		ToolCall:       toolCall(a.ToolCallID, a.Title, a.Kind, "", a.Paths),
		Options:        decisions(a.Options),
		AskedUnixMs:    unixMS(ev.Time),
		ExpiresAfterMs: uint64(max(a.Expires.Milliseconds(), 0)),
	}
}

// askedMessage is a request waiting for a person, sent on its own.
func askedMessage(id string, ev executor.Event) *workerv1.WorkerMessage {
	m := asked(id, ev)
	if proto.Size(m) > maxFrame {
		m.ToolCall.Paths = nil // only paths can grow this far
	}
	return wrap(m)
}

// eventMessage translates one buffered event. A kind the protocol has no
// field for (mode_changed, cancel_requested) still takes its seq: it is
// sent with no kind, as a newer worker's kind reaches an older control
// plane, so the timeline stays contiguous.
func eventMessage(id string, ev executor.Event) *workerv1.WorkerMessage {
	m := &executionv1.ExecutionEvent{ExecutionId: id, Seq: ev.Seq, TimeUnixMs: unixMS(ev.Time)}
	switch ev.Kind {
	case executor.KindStarted:
		if s := ev.Started; s != nil {
			m.Kind = &executionv1.ExecutionEvent_Started{Started: &executionv1.Started{
				WorktreePath: clean(s.Worktree, maxPath), Branch: clean(s.Branch, maxTitle),
				BaseCommit: clean(s.BaseCommit, maxTitle), Isolation: isolation(s.Isolation),
			}}
		}
	case executor.KindToolCall:
		if t := ev.ToolCall; t != nil {
			m.Kind = &executionv1.ExecutionEvent_ToolCall{ToolCall: toolCall(t.ID, t.Title, t.Kind, t.Status, t.Paths)}
		}
	case executor.KindMessage:
		if msg := ev.Message; msg != nil {
			m.Kind = &executionv1.ExecutionEvent_MessageSummary{MessageSummary: &executionv1.MessageSummary{
				Text: clean(msg.Text, executor.MaxMessageText), Final: msg.Final,
			}}
		}
	case executor.KindUsage:
		if u := usage(ev.Usage); u != nil {
			m.Kind = &executionv1.ExecutionEvent_Usage{Usage: u}
		} else {
			m.Kind = &executionv1.ExecutionEvent_Usage{Usage: &executionv1.Usage{}}
		}
	case executor.KindApprovalAsked:
		if ev.Approval != nil {
			m.Kind = &executionv1.ExecutionEvent_ApprovalAsked{ApprovalAsked: asked(id, ev)}
		}
	case executor.KindApprovalAnswered:
		if a := ev.Approval; a != nil {
			m.Kind = &executionv1.ExecutionEvent_ApprovalAnswered{ApprovalAnswered: &executionv1.ApprovalAnswered{
				ApprovalId: clean(a.ID, maxTitle), Outcome: approvalOutcome(a.Decision), DecidedBy: clean(a.By, maxTitle),
			}}
		}
	case executor.KindLimitReached:
		reason := executionv1.StopReason_STOP_REASON_UNSPECIFIED
		switch ev.Limit {
		case string(executor.StopWallClock):
			reason = executionv1.StopReason_STOP_REASON_WALL_CLOCK
		case "tokens": // plan task D1
			reason = executionv1.StopReason_STOP_REASON_TOKENS
		}
		m.Kind = &executionv1.ExecutionEvent_LimitReached{LimitReached: &executionv1.LimitReached{Reason: reason}}
	case executor.KindGap:
		m.Kind = &executionv1.ExecutionEvent_Gap{Gap: &executionv1.Gap{CoversFrom: ev.Seq, CoversTo: ev.Last()}}
	}
	if proto.Size(m) > maxFrame {
		// Only paths and text can grow this far, and they are capped: a
		// last resort, so the seq still goes out.
		m.Kind = nil
	}
	return wrap(m)
}

func toolCall(id, title, kind, status string, paths []string) *executionv1.ToolCall {
	return &executionv1.ToolCall{
		ToolCallId: clean(id, maxTitle), Title: clean(title, maxTitle), Kind: clean(kind, maxTitle),
		Status: toolStatus(status), Paths: cleanPaths(paths),
	}
}
