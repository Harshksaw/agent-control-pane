package runbridge

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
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
	asked := eventMessage("exec_x", executor.Event{Seq: 5, Kind: executor.KindApprovalAsked, Approval: &executor.Approval{
		ToolCallID: "call-1", Options: []string{"allow_once", "allow_always", "reject_once"},
	}}).GetExecutionEvent().GetApprovalAsked()
	if len(asked.GetOptions()) != 2 {
		t.Fatalf("approval options = %v, want allow once and deny only", asked.GetOptions())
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
