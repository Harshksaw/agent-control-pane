package runbridge

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git"
)

func TestEndReportTranslation(t *testing.T) {
	at := time.UnixMilli(1_700_000_000_123)
	end := ended("exec_x", executor.EndReport{
		Outcome: executor.OutcomeFailed, StopReason: executor.StopWorkspaceFailed, Error: "no such ref",
		Termination: executor.TerminationUnverified, TerminationNote: "same user",
		LeftoverPIDs: []int{41, 42}, Usage: json.RawMessage(`{"used":10,"size":100,"cost":{"amount":0.0123456,"currency":"USD"}}`),
		Branch: "ro/exec_x", BaseCommit: "abc", LastSeq: 7, EndedAt: at, Recovery: true,
	})
	if end.GetOutcome() != executionv1.Outcome_OUTCOME_FAILED || end.GetStopReason() != executionv1.StopReason_STOP_REASON_AGENT_ERROR ||
		end.GetTermination() != executionv1.Termination_TERMINATION_UNVERIFIED || len(end.GetLeftoverPids()) != 2 ||
		end.GetLastSeq() != 7 || end.GetEndedUnixMs() != 1_700_000_000_123 || !end.GetRecovery() ||
		end.GetDiff().GetBranch() != "ro/exec_x" || end.GetDiff().GetBaseCommit() != "abc" {
		t.Fatalf("end = %v", end)
	}
	// The protocol's reason is coarser: the detail names the worker's.
	if d := end.GetDetail(); !strings.Contains(d, "workspace_failed") || !strings.Contains(d, "no such ref") || !strings.Contains(d, "same user") {
		t.Fatalf("detail = %q", d)
	}
	if u := end.GetUsage(); u.GetCostMicros() != 12346 || u.GetCurrency() != "USD" || u.GetTotalTokens() != 0 {
		t.Fatalf("usage = %v", u)
	}
	for r, want := range map[executor.StopReason]executionv1.StopReason{
		executor.StopEndTurn:          executionv1.StopReason_STOP_REASON_END_TURN,
		executor.StopCancelled:        executionv1.StopReason_STOP_REASON_CANCEL_REQUESTED,
		executor.StopWallClock:        executionv1.StopReason_STOP_REASON_WALL_CLOCK,
		executor.StopWorkerShutdown:   executionv1.StopReason_STOP_REASON_WORKER_SHUTDOWN,
		executor.StopWorkerRestarted:  executionv1.StopReason_STOP_REASON_WORKER_RESTARTED,
		executor.StopRevoked:          executionv1.StopReason_STOP_REASON_CREDENTIAL_REVOKED,
		executor.StopUnknownExecution: executionv1.StopReason_STOP_REASON_UNKNOWN_EXECUTION,
		executor.StopModeMismatch:     executionv1.StopReason_STOP_REASON_AGENT_ERROR,
	} {
		if got, _ := stopReason(r); got != want {
			t.Errorf("%s = %s, want %s", r, got, want)
		}
	}
}

// Each of the executor's refusal reasons has its own protocol reason; only
// RefusedUnavailable, which the protocol has none for, is unspecified.
func TestRefusalReasons(t *testing.T) {
	for r, want := range map[executor.RefusalReason]executionv1.ExecutionRefused_Reason{
		executor.RefusedInvalid:              executionv1.ExecutionRefused_REASON_INVALID,
		executor.RefusedUnknownAgent:         executionv1.ExecutionRefused_REASON_UNKNOWN_AGENT,
		executor.RefusedNoSuchRepo:           executionv1.ExecutionRefused_REASON_NO_SUCH_REPO,
		executor.RefusedIsolationUnavailable: executionv1.ExecutionRefused_REASON_ISOLATION_UNAVAILABLE,
		executor.RefusedLingeringUnavailable: executionv1.ExecutionRefused_REASON_LINGERING_UNAVAILABLE,
		executor.RefusedAgentSettings:        executionv1.ExecutionRefused_REASON_AGENT_SETTINGS,
		executor.RefusedSignIn:               executionv1.ExecutionRefused_REASON_SIGN_IN_UNAVAILABLE,
		executor.RefusedUnavailable:          executionv1.ExecutionRefused_REASON_UNSPECIFIED,
	} {
		if got := refusedReason(r); got != want {
			t.Errorf("%s = %s, want %s", r, got, want)
		}
	}
	// The control plane names a refusal by the protocol's name
	// (runs.refusalName): the same as the worker's.
	if n := strings.ToLower(strings.TrimPrefix(executionv1.ExecutionRefused_REASON_SIGN_IN_UNAVAILABLE.String(), "REASON_")); n != string(executor.RefusedSignIn) {
		t.Errorf("the control plane names it %q, the worker %q", n, executor.RefusedSignIn)
	}
}

func TestEventTranslation(t *testing.T) {
	now := time.Now()
	gap := eventMessage("exec_x", executor.Event{Seq: 4, Time: now, Kind: executor.KindGap, Gap: &executor.Gap{Through: 9, Events: 6}}).GetExecutionEvent()
	if g := gap.GetGap(); gap.GetSeq() != 4 || g.GetCoversFrom() != 4 || g.GetCoversTo() != 9 {
		t.Fatalf("gap = %v", gap)
	}
	// Kinds the protocol has no field for keep their seq, with no kind.
	for _, k := range []executor.Kind{executor.KindModeChanged, executor.KindCancelRequested} {
		ev := eventMessage("exec_x", executor.Event{Seq: 3, Time: now, Kind: k}).GetExecutionEvent()
		if ev.GetSeq() != 3 || ev.GetKind() != nil {
			t.Fatalf("%s = %v", k, ev)
		}
	}
	tool := eventMessage("exec_x", executor.Event{Seq: 2, Kind: executor.KindToolCall, ToolCall: &executor.ToolCall{
		ID: "call-1", Title: "Read \xff", Kind: "read", Status: "in_progress", Paths: []string{"/a", "/b"},
	}}).GetExecutionEvent().GetToolCall()
	if tool.GetStatus() != executionv1.ToolCallStatus_TOOL_CALL_STATUS_IN_PROGRESS || len(tool.GetPaths()) != 2 || !utf8.ValidString(tool.GetTitle()) {
		t.Fatalf("tool call = %v", tool)
	}
	askedEv := executor.Event{Seq: 5, Time: now, Kind: executor.KindApprovalAsked, Approval: &executor.Approval{
		ID: "appr_x", ToolCallID: "call-1", Kind: "execute", Options: []string{"allow_once", "allow_always", "reject_once"},
		Expires: 30 * time.Minute,
	}}
	asked := eventMessage("exec_x", askedEv).GetExecutionEvent().GetApprovalAsked()
	if !slices.Equal(asked.GetOptions(), []executionv1.Decision{executionv1.Decision_DECISION_ALLOW_ONCE, executionv1.Decision_DECISION_DENY}) ||
		asked.GetApprovalId() != "appr_x" || asked.GetExecutionId() != "exec_x" || asked.GetExpiresAfterMs() != 30*60*1000 ||
		asked.GetAskedUnixMs() != now.UnixMilli() || asked.GetToolCall().GetKind() != "execute" {
		t.Fatalf("approval asked = %v", asked)
	}
	// The request on its own says the same as the event.
	if alone := askedMessage("exec_x", askedEv).GetApprovalAsked(); !proto.Equal(alone, asked) {
		t.Fatalf("asked on its own = %v, in the event %v", alone, asked)
	}
	// An agent offering no allow_once can only be denied.
	onlyAlways := eventMessage("exec_x", executor.Event{Seq: 5, Kind: executor.KindApprovalAsked, Approval: &executor.Approval{
		ID: "appr_x", Options: []string{"allow_always", "reject_once"},
	}}).GetExecutionEvent().GetApprovalAsked()
	if !slices.Equal(onlyAlways.GetOptions(), []executionv1.Decision{executionv1.Decision_DECISION_DENY}) {
		t.Fatalf("options without allow_once = %v", onlyAlways.GetOptions())
	}
	for d, want := range map[string]executionv1.ApprovalOutcome{
		executor.DecisionAllow:     executionv1.ApprovalOutcome_APPROVAL_OUTCOME_ALLOWED,
		executor.DecisionDeny:      executionv1.ApprovalOutcome_APPROVAL_OUTCOME_DENIED,
		executor.DecisionExpired:   executionv1.ApprovalOutcome_APPROVAL_OUTCOME_EXPIRED,
		executor.DecisionCancelled: executionv1.ApprovalOutcome_APPROVAL_OUTCOME_CANCELLED,
		executor.DecisionTooLate:   executionv1.ApprovalOutcome_APPROVAL_OUTCOME_TOO_LATE,
	} {
		got := eventMessage("exec_x", executor.Event{Seq: 7, Kind: executor.KindApprovalAnswered, Approval: &executor.Approval{
			ID: "appr_x", Decision: d, By: "policy",
		}}).GetExecutionEvent().GetApprovalAnswered()
		if got.GetApprovalId() != "appr_x" || got.GetOutcome() != want || got.GetDecidedBy() != "policy" {
			t.Fatalf("%s answered = %v", d, got)
		}
	}
	limit := eventMessage("exec_x", executor.Event{Seq: 6, Kind: executor.KindLimitReached, Limit: "wall_clock"}).GetExecutionEvent()
	if limit.GetLimitReached().GetReason() != executionv1.StopReason_STOP_REASON_WALL_CLOCK {
		t.Fatalf("limit = %v", limit)
	}
}

// However many paths a tool call names, its frame fits.
func TestFramesFit(t *testing.T) {
	paths := make([]string, 5000)
	for i := range paths {
		paths[i] = "/" + strings.Repeat("p", 2000)
	}
	m := eventMessage("exec_x", executor.Event{Seq: 1, Kind: executor.KindToolCall, ToolCall: &executor.ToolCall{
		ID: strings.Repeat("i", 5000), Title: strings.Repeat("t", 1<<20), Paths: paths,
	}})
	if n := proto.Size(m); n > maxFrame {
		t.Fatalf("frame of %d bytes", n)
	}
	if m.GetExecutionEvent().GetToolCall() == nil {
		t.Fatal("the tool call was dropped instead of capped")
	}
	end := endedMessage("exec_x", executor.EndReport{Error: strings.Repeat("e", 1<<20), LeftoverPIDs: make([]int, 100_000)}, false)
	if n := proto.Size(end); n > maxFrame {
		t.Fatalf("end frame of %d bytes", n)
	}
}

func TestDispatchTranslation(t *testing.T) {
	m := &executionv1.ExecutionDispatch{
		ExecutionId: "exec_x", RunId: "arun_x", Attempt: 2, AgentType: "mock",
		Workspace: &executionv1.Workspace{RepoPath: "/r", BaseRef: "main"}, Task: "t",
		Limits: &executionv1.Limits{WallClockMs: 1500, TokenLimit: 10},
		Policy: executionv1.Policy_POLICY_ASK, Isolation: executionv1.Isolation_ISOLATION_RUN_USER,
	}
	d, rf := fromDispatch(m)
	if rf != nil || d.Limits.Duration != 1500*time.Millisecond || d.Limits.Tokens != 10 || d.Policy != "ask" ||
		d.Isolation != executor.IsolationRunUser || d.Attempt != 2 || d.Workspace.RepoPath != "/r" {
		t.Fatalf("dispatch = %+v, %v", d, rf)
	}
	m.Limits.WallClockMs = 1 << 63
	if d, _ := fromDispatch(m); d.Limits.Duration <= 0 {
		t.Fatalf("a huge wall clock overflowed to %s", d.Limits.Duration)
	}
}

// The list's flags go over the wire as they are.
func TestDiffSummaryCarriesTheList(t *testing.T) {
	m := DiffSummary(executor.DiffSummary{BaseCommit: "b", OmittedIncomplete: true,
		OmittedFiles: []git.OmittedFile{{Path: "re.bin", Bytes: 9, Modified: true}, {Path: "new.bin", Bytes: 8, Added: true}}}, "ro/x")
	o := m.GetOmitted()
	if !m.GetOmittedIncomplete() || len(o) != 2 || !o[0].GetModified() || o[0].GetAdded() || !o[1].GetAdded() || o[1].GetModified() {
		t.Fatalf("summary = %v", m)
	}
}
