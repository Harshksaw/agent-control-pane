package workerws_test

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

var update = flag.Bool("update", false, "rewrite golden contract fixtures")

// The golden messages below are shared by the Go, Python and TypeScript
// contract tests: Go writes the fixtures, the other languages decode them.
// Changing one is a deliberate act: run
// `go test ./internal/transport/workerws -run Golden -update` and review the diff.

func goldenHello() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_Hello{Hello: &workerv1.WorkerHello{
		WorkerId:                  "worker_01j00000000000000000000000",
		WorkerVersion:             "1.2.3",
		SupportedProtocolVersions: []string{"orchestrator.worker.v1"},
		Os:                        "linux",
		Architecture:              "arm64",
		DisplayName:               "contract-fixture",
		Capabilities: &workerv1.WorkerCapabilities{
			Agents:    []string{"claude-code"},
			Features:  []string{"pty"},
			Resources: &workerv1.WorkerResources{CpuCount: 8, MemoryBytes: 17179869184},
		},
	}}}
}

func goldenSessionOutput() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionOutput{SessionOutput: &workerv1.SessionOutput{
		SessionId: "tsess_00000000000000000000000000",
		Seq:       1,
		Data:      []byte("hi"),
	}}}
}

func goldenSessionAnnounce() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionAnnounce{SessionAnnounce: &workerv1.SessionAnnounce{
		TmuxName:     "ro-main",
		WorkspaceDir: "/srv/project",
		AgentType:    "claude-code",
	}}}
}

func goldenRejectedUnauthorized() *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_Rejected{Rejected: &workerv1.WorkerRejected{
		Reason: workerv1.WorkerRejected_REASON_UNAUTHORIZED,
		Detail: "hello worker_id does not match the credential",
	}}}
}

// goldenHelloWithInstance is a current worker's hello: an instance id and
// the managed_runs feature. The older goldenHello above, without them, must
// still decode.
func goldenHelloWithInstance() *workerv1.WorkerMessage {
	m := goldenHello()
	h := m.GetHello()
	h.InstanceId = "5f0c2a9e8b7d4c3e9a1f6b2d8c4e7a90"
	h.Capabilities.Features = []string{"pty", "tmux", "managed_runs"}
	return m
}

func goldenRejectedAnotherInstance() *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_Rejected{Rejected: &workerv1.WorkerRejected{
		Reason: workerv1.WorkerRejected_REASON_ANOTHER_INSTANCE_CONNECTED,
		Detail: "another instance of this worker is connected",
	}}}
}

const (
	goldenExecutionID = "exec_01j00000000000000000000000"
	goldenRunID       = "arun_01j00000000000000000000000"
	goldenAccountID   = "acct_01j00000000000000000000000"
)

func goldenExecutionDispatch() *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_ExecutionDispatch{ExecutionDispatch: &executionv1.ExecutionDispatch{
		ExecutionId: goldenExecutionID,
		RunId:       goldenRunID,
		Attempt:     1,
		AgentType:   "claude-code",
		Workspace:   &executionv1.Workspace{RepoPath: "/srv/project", BaseRef: "main"},
		Task:        "Fix the failing test in pkg/clock",
		Limits:      &executionv1.Limits{WallClockMs: 1_800_000, TokenLimit: 2_000_000},
		Policy:      executionv1.Policy_POLICY_ASK,
		Isolation:   executionv1.Isolation_ISOLATION_RUN_USER,
	}}}
}

func goldenEnded() *executionv1.ExecutionEnded {
	return &executionv1.ExecutionEnded{
		ExecutionId:  goldenExecutionID,
		Outcome:      executionv1.Outcome_OUTCOME_LIMIT_REACHED,
		StopReason:   executionv1.StopReason_STOP_REASON_WALL_CLOCK,
		Termination:  executionv1.Termination_TERMINATION_UNVERIFIED,
		LeftoverPids: []int32{4242, 4243},
		Usage:        &executionv1.Usage{InputTokens: 1200, OutputTokens: 340, TotalTokens: 1540, CostMicros: 21000, Currency: "USD"},
		Diff: &executionv1.DiffSummary{
			BaseCommit: "1111111111111111111111111111111111111111", HeadCommit: "2222222222222222222222222222222222222222",
			Branch: "ro/" + goldenRunID, FilesChanged: 3, LinesAdded: 40, LinesDeleted: 7, Bytes: 2048,
			Sha256: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		},
		EndedUnixMs: 1_760_500_000_000,
		LastSeq:     17,
		Detail:      "wall clock reached",
		Recovery:    true,
	}
}

func goldenExecutionAcceptedEnded() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ExecutionAccepted{ExecutionAccepted: &executionv1.ExecutionAccepted{
		ExecutionId: goldenExecutionID,
		State:       executionv1.ExecutionAccepted_STATE_ENDED,
		Ended:       goldenEnded(),
		// A recovery end: the record names the earlier, accepting process.
		InstanceId: "0a1b2c3d4e5f60718293a4b5c6d7e8f9",
	}}}
}

func goldenExecutionRefused() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ExecutionRefused{ExecutionRefused: &executionv1.ExecutionRefused{
		ExecutionId: goldenExecutionID,
		Reason:      executionv1.ExecutionRefused_REASON_LINGERING_UNAVAILABLE,
		Detail:      "isolation unavailable: enable lingering",
	}}}
}

func goldenToolCall() *executionv1.ToolCall {
	return &executionv1.ToolCall{
		ToolCallId: "call_1", Title: "Edit pkg/clock/clock.go", Kind: "edit",
		Status: executionv1.ToolCallStatus_TOOL_CALL_STATUS_IN_PROGRESS, Paths: []string{"pkg/clock/clock.go"},
	}
}

func goldenExecutionEventToolCall() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ExecutionEvent{ExecutionEvent: &executionv1.ExecutionEvent{
		ExecutionId: goldenExecutionID, Seq: 3, TimeUnixMs: 1_760_499_000_000,
		Kind: &executionv1.ExecutionEvent_ToolCall{ToolCall: goldenToolCall()},
	}}}
}

func goldenExecutionEventGap() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ExecutionEvent{ExecutionEvent: &executionv1.ExecutionEvent{
		ExecutionId: goldenExecutionID, Seq: 4, TimeUnixMs: 1_760_499_100_000,
		Kind: &executionv1.ExecutionEvent_Gap{Gap: &executionv1.Gap{CoversFrom: 4, CoversTo: 9}},
	}}}
}

func goldenExecutionEventsAck() *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_ExecutionEventsAck{ExecutionEventsAck: &executionv1.ExecutionEventsAck{
		ExecutionId: goldenExecutionID, LastContiguousSeq: 17, EndRecorded: true,
	}}}
}

func goldenApprovalAsked() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ApprovalAsked{ApprovalAsked: &executionv1.ApprovalAsked{
		ApprovalId: "approval_1", ExecutionId: goldenExecutionID, ToolCall: goldenToolCall(),
		Options:     []executionv1.Decision{executionv1.Decision_DECISION_ALLOW_ONCE, executionv1.Decision_DECISION_DENY},
		AskedUnixMs: 1_760_499_200_000, ExpiresAfterMs: 1_800_000,
	}}}
}

func goldenApprovalDecision() *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_ApprovalDecision{ApprovalDecision: &executionv1.ApprovalDecision{
		ApprovalId: "approval_1", ExecutionId: goldenExecutionID,
		Decision: executionv1.Decision_DECISION_ALLOW_ONCE, DecidedBy: goldenAccountID,
	}}}
}

func goldenExecutionCancel() *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_ExecutionCancel{ExecutionCancel: &executionv1.ExecutionCancel{
		ExecutionId: goldenExecutionID,
	}}}
}

func goldenExecutionEnded() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ExecutionEnded{ExecutionEnded: goldenEnded()}}
}

func goldenHeldExecutions() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_HeldExecutions{HeldExecutions: &executionv1.HeldExecutions{
		Executions: []*executionv1.HeldExecutions_Held{
			{ExecutionId: goldenExecutionID, LastSeq: 17, State: executionv1.ExecutionAccepted_STATE_RUNNING},
		},
	}}}
}

func goldenHeldExecutionsReply() *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_HeldExecutionsReply{HeldExecutionsReply: &executionv1.HeldExecutionsReply{
		Answers: []*executionv1.HeldExecutionsReply_Answer{
			{ExecutionId: goldenExecutionID, Action: executionv1.HeldExecutionsReply_ACTION_CONTINUE, LastContiguousSeq: 12},
			{ExecutionId: "exec_01j00000000000000000000001", Action: executionv1.HeldExecutionsReply_ACTION_UNKNOWN},
		},
	}}}
}

// The parallel terminals messages (D-035).

const goldenSessionID = "tsess_01j00000000000000000000000"

func goldenHelloParallel() *workerv1.WorkerMessage {
	m := goldenHelloWithInstance()
	c := m.GetHello().Capabilities
	c.Agents = []string{"claude-code", "codex", "opencode"}
	c.Features = append(c.Features, workerws.FeatureParallelTerminals)
	c.MaxTerminalSessions = 4
	return m
}

func goldenSessionAnnounceReplaces() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionAnnounce{SessionAnnounce: &workerv1.SessionAnnounce{
		TmuxName:          "ro-k3f9",
		WorkspaceDir:      "/home/ro-agent/projects/website",
		AgentType:         "codex",
		ReplacesSessionId: goldenSessionID,
		StartRequestId:    "treq_01j00000000000000000000000",
	}}}
}

func goldenSessionAssignedSlot() *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionAssigned{SessionAssigned: &workerv1.SessionAssigned{
		SessionId: "tsess_01j00000000000000000000001",
		TmuxName:  "ro-k3f9",
	}}}
}

func goldenSessionStart() *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionStart{SessionStart: &workerv1.SessionStart{
		RequestId:         "treq_01j00000000000000000000000",
		AgentType:         "codex",
		TmuxName:          "ro-k3f9",
		ReplacesSessionId: goldenSessionID,
		Directory:         "~/projects/website",
	}}}
}

func goldenSessionEnd() *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionEnd{SessionEnd: &workerv1.SessionEnd{
		RequestId: "treq_01j00000000000000000000001",
		SessionId: goldenSessionID,
	}}}
}

func goldenSessionCommandRefused() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionCommandRefused{SessionCommandRefused: &workerv1.SessionCommandRefused{
		RequestId: "treq_01j00000000000000000000000",
		Reason:    workerv1.SessionCommandRefused_REASON_FOLDER_IN_USE,
		Detail:    "claude-code is already running in /home/ro-agent/projects/website",
	}}}
}

func goldenProjectsReport() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ProjectsReport{ProjectsReport: &workerv1.ProjectsReport{
		Root: "/home/ro-agent",
		Projects: []*workerv1.ProjectsReport_Project{
			{Path: "/home/ro-agent/projects/website", Git: true},
			{Path: "/home/ro-agent/notes"},
		},
		Truncated: true,
	}}}
}

// The file browser messages (D-047).

const goldenFilesRequestID = "freq_01j00000000000000000000000"

func goldenHelloFileBrowser() *workerv1.WorkerMessage {
	m := goldenHelloParallel()
	c := m.GetHello().Capabilities
	c.Features = append(c.Features, workerws.FeatureFileBrowser)
	return m
}

func goldenFilesRequestList() *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_FilesRequest{FilesRequest: &workerv1.FilesRequest{
		RequestId: goldenFilesRequestID,
		Kind:      &workerv1.FilesRequest_List{List: &workerv1.ListDirectory{Path: "~/projects/website"}},
	}}}
}

func goldenFilesRequestRead() *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_FilesRequest{FilesRequest: &workerv1.FilesRequest{
		RequestId: "freq_01j00000000000000000000001",
		Kind: &workerv1.FilesRequest_Read{Read: &workerv1.ReadFile{
			Path:           "/home/ro-agent/projects/website/.env",
			AllowSensitive: true,
		}},
	}}}
}

func goldenFilesReplyListing() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_FilesReply{FilesReply: &workerv1.FilesReply{
		RequestId: goldenFilesRequestID,
		Last:      true,
		Body: &workerv1.FilesReply_Listing{Listing: &workerv1.DirectoryListing{
			Path: "/home/ro-agent/projects/website",
			Entries: []*workerv1.DirectoryListing_Entry{
				{Name: "node_modules", Kind: workerv1.DirectoryListing_KIND_DIRECTORY, ModifiedUnixMs: 1761350400000, Ignored: true},
				{Name: "src", Kind: workerv1.DirectoryListing_KIND_DIRECTORY, ModifiedUnixMs: 1761350400000, ChangedInside: true},
				{Name: ".env", Kind: workerv1.DirectoryListing_KIND_FILE, Size: 120, ModifiedUnixMs: 1761350400000, Sensitive: true, Ignored: true},
				{Name: "caf\uFFFD.txt", Kind: workerv1.DirectoryListing_KIND_FILE, Size: 3, ModifiedUnixMs: 1761350400000, InvalidName: true},
				{Name: "README.md", Kind: workerv1.DirectoryListing_KIND_FILE, Size: 12, ModifiedUnixMs: 1761350400000, Git: workerv1.DirectoryListing_GIT_STATE_MODIFIED},
				{Name: "shared", Kind: workerv1.DirectoryListing_KIND_SYMLINK, ModifiedUnixMs: 1761350400000, OutsideRoot: true},
			},
			Git:    &workerv1.GitInfo{RepoRoot: "/home/ro-agent/projects/website", Branch: "main", Head: "9bbc7d8", Ahead: 1, HasUpstream: true},
			Root:   "/home/ro-agent",
			Parent: "/home/ro-agent/projects",
		}},
	}}}
}

func goldenFilesReplyContent() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_FilesReply{FilesReply: &workerv1.FilesReply{
		RequestId: "freq_01j00000000000000000000003",
		Last:      true,
		Body: &workerv1.FilesReply_Content{Content: &workerv1.FileContent{
			Path:   "/home/ro-agent/projects/website/README.md",
			Size:   12,
			Data:   []byte("hello world\n"),
			Sha256: "a948904f2f0f479b8f8197694b30184b0d2ed1c1cd2a1ec0fb85d299a192a447",
		}},
	}}}
}

func goldenFilesReplyError() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_FilesReply{FilesReply: &workerv1.FilesReply{
		RequestId: "freq_01j00000000000000000000002",
		Last:      true,
		Body: &workerv1.FilesReply_Error{Error: &workerv1.FilesError{
			Code:   workerv1.FilesError_CODE_SENSITIVE,
			Detail: ".env may hold secrets; it is shown only when the owner confirms",
		}},
	}}}
}

// The first part of a split listing: everything the first part carries, an
// entry in every git state, and a socket.
func goldenFilesReplyListingFirstPart() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_FilesReply{FilesReply: &workerv1.FilesReply{
		RequestId: "freq_01j00000000000000000000004",
		Last:      false,
		Body: &workerv1.FilesReply_Listing{Listing: &workerv1.DirectoryListing{
			Path:   "/home/ro-agent/projects/shop-api",
			Root:   "/home/ro-agent",
			Parent: "/home/ro-agent/projects",
			Git: &workerv1.GitInfo{
				RepoRoot: "/home/ro-agent/projects/shop-api", Branch: "feature/checkout", Head: "4e6e404",
				Ahead: 1, Behind: 3, HasUpstream: true,
			},
			Entries: []*workerv1.DirectoryListing_Entry{
				{Name: "assets", Kind: workerv1.DirectoryListing_KIND_DIRECTORY, ModifiedUnixMs: 1761350400000, ChangedInside: true},
				{Name: "added.go", Kind: workerv1.DirectoryListing_KIND_FILE, Size: 10, ModifiedUnixMs: 1761350400000, Git: workerv1.DirectoryListing_GIT_STATE_ADDED},
				{Name: "conflict.txt", Kind: workerv1.DirectoryListing_KIND_FILE, Size: 20, ModifiedUnixMs: 1761350400000, Git: workerv1.DirectoryListing_GIT_STATE_CONFLICTED},
				{Name: "events.sock", Kind: workerv1.DirectoryListing_KIND_OTHER, ModifiedUnixMs: 1761350400000},
				{Name: "moved.md", Kind: workerv1.DirectoryListing_KIND_FILE, Size: 30, ModifiedUnixMs: 1761350400000, Git: workerv1.DirectoryListing_GIT_STATE_RENAMED},
				{Name: "new.txt", Kind: workerv1.DirectoryListing_KIND_FILE, Size: 40, ModifiedUnixMs: 1761350400000, Git: workerv1.DirectoryListing_GIT_STATE_UNTRACKED},
			},
		}},
	}}}
}

// The second and last part of the split listing above: its index, entries,
// and truncated.
func goldenFilesReplyListingLastPart() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_FilesReply{FilesReply: &workerv1.FilesReply{
		RequestId: "freq_01j00000000000000000000004",
		Last:      true,
		Part:      1,
		Body: &workerv1.FilesReply_Listing{Listing: &workerv1.DirectoryListing{
			Entries: []*workerv1.DirectoryListing_Entry{
				{Name: "README.md", Kind: workerv1.DirectoryListing_KIND_FILE, Size: 12, ModifiedUnixMs: 1761350400000},
			},
			Truncated: true,
		}},
	}}}
}

// A listing in one part, both first and last: cut at the cap, in a
// repository whose git status failed.
func goldenFilesReplyListingTruncated() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_FilesReply{FilesReply: &workerv1.FilesReply{
		RequestId: "freq_01j00000000000000000000005",
		Last:      true,
		Body: &workerv1.FilesReply_Listing{Listing: &workerv1.DirectoryListing{
			Path:   "/home/ro-agent/projects/shop-api/node_modules",
			Root:   "/home/ro-agent",
			Parent: "/home/ro-agent/projects/shop-api",
			Git:    &workerv1.GitInfo{RepoRoot: "/home/ro-agent/projects/shop-api", Unavailable: true},
			Entries: []*workerv1.DirectoryListing_Entry{
				{Name: "zod", Kind: workerv1.DirectoryListing_KIND_DIRECTORY, ModifiedUnixMs: 1761350400000},
			},
			Truncated: true,
		}},
	}}}
}

func goldenFilesReplyContentBinary() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_FilesReply{FilesReply: &workerv1.FilesReply{
		RequestId: "freq_01j00000000000000000000006",
		Last:      true,
		Body: &workerv1.FilesReply_Content{Content: &workerv1.FileContent{
			Path:      "/home/ro-agent/projects/shop-api/dist/app.wasm",
			Size:      3_000_000,
			Binary:    true,
			Truncated: true,
			Sha256:    "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		}},
	}}}
}

func goldenFilesReplyErrorInvalidName() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_FilesReply{FilesReply: &workerv1.FilesReply{
		RequestId: "freq_01j00000000000000000000007",
		Last:      true,
		Body: &workerv1.FilesReply_Error{Error: &workerv1.FilesError{
			Code:   workerv1.FilesError_CODE_INVALID_NAME,
			Detail: `"/home/ro-agent/projects/link" resolves to a name that cannot be shown`,
		}},
	}}}
}

// Home agent (D-046). The ids are made by the worker (hreq_) and the
// control plane (treq_).
const goldenHomeSessionID = "tsess_01j0000000000000000000home"

func goldenHelloHomeAgent() *workerv1.WorkerMessage {
	m := goldenHelloParallel()
	c := m.GetHello().Capabilities
	c.Features = append(c.Features, workerws.FeatureHomeAgent)
	return m
}

func goldenSessionStartHome() *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionStart{SessionStart: &workerv1.SessionStart{
		RequestId: "treq_01j00000000000000000000010",
		AgentType: "claude-code",
		Role:      workerv1.SessionRole_SESSION_ROLE_HOME,
	}}}
}

func goldenSessionAnnounceHome() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionAnnounce{SessionAnnounce: &workerv1.SessionAnnounce{
		TmuxName:       "ro-home",
		WorkspaceDir:   "/home/ro-agent/projects",
		AgentType:      "claude-code",
		StartRequestId: "treq_01j00000000000000000000010",
		Role:           workerv1.SessionRole_SESSION_ROLE_HOME,
	}}}
}

func goldenHomeCommandOpen() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_HomeCommand{HomeCommand: &workerv1.HomeCommand{
		RequestId:     "hreq_01j00000000000000000000000",
		HomeSessionId: goldenHomeSessionID,
		Kind:          &workerv1.HomeCommand_Open{Open: &workerv1.OpenAgent{AgentType: "codex", Directory: "~/projects/website"}},
	}}}
}

func goldenHomeCommandEnd() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_HomeCommand{HomeCommand: &workerv1.HomeCommand{
		RequestId:     "hreq_01j00000000000000000000001",
		HomeSessionId: goldenHomeSessionID,
		Kind: &workerv1.HomeCommand_End{End: &workerv1.EndAgent{
			SessionId: goldenSessionID,
			Reason:    "its task is done and its branch is pushed",
		}},
	}}}
}

func goldenHomeCommandStatus() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_HomeCommand{HomeCommand: &workerv1.HomeCommand{
		RequestId:     "hreq_01j00000000000000000000002",
		HomeSessionId: goldenHomeSessionID,
		Kind:          &workerv1.HomeCommand_StatusOf{StatusOf: "hreq_01j00000000000000000000001"},
	}}}
}

func goldenHomeCommandResultDone() *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_HomeCommandResult{HomeCommandResult: &workerv1.HomeCommandResult{
		RequestId: "hreq_01j00000000000000000000000",
		State:     workerv1.HomeCommandResult_STATE_DONE,
		SessionId: "tsess_01j00000000000000000000001",
	}}}
}

func goldenHomeCommandResultAwaitingOwner() *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_HomeCommandResult{HomeCommandResult: &workerv1.HomeCommandResult{
		RequestId: "hreq_01j00000000000000000000001",
		State:     workerv1.HomeCommandResult_STATE_AWAITING_OWNER,
	}}}
}

func goldenHomeCommandResultRefused() *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_HomeCommandResult{HomeCommandResult: &workerv1.HomeCommandResult{
		RequestId: "hreq_01j00000000000000000000000",
		State:     workerv1.HomeCommandResult_STATE_REFUSED,
		Reason:    "folder_in_use",
		Detail:    "codex is already running in /home/ro-agent/projects/website",
	}}}
}

const (
	goldenContextRequestID = "creq_01j00000000000000000000000"
	goldenContextDirectory = "~/projects/website"
	goldenContextSHA256    = "b5bb9d8014a0f9b1d61e21e796d78dccdf1352f23cd32812f4850b878ae4944c"
)

func goldenContextRequest(req *workerv1.ContextRequest) *workerv1.ControlPlaneMessage {
	req.RequestId = goldenContextRequestID
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_ContextRequest{ContextRequest: req}}
}

func goldenContextBegin() *workerv1.ControlPlaneMessage {
	return goldenContextRequest(&workerv1.ContextRequest{Kind: &workerv1.ContextRequest_Begin{Begin: &workerv1.ContextBegin{
		Directory:      goldenContextDirectory,
		Name:           "spec.pdf",
		Size:           2202009,
		AllowSensitive: true,
	}}})
}

func goldenContextChunk() *workerv1.ControlPlaneMessage {
	return goldenContextRequest(&workerv1.ContextRequest{Kind: &workerv1.ContextRequest_Chunk{Chunk: &workerv1.ContextChunk{
		Index: 3,
		Data:  []byte{0x25, 0x50, 0x44, 0x46, 0x00, 0xff},
	}}})
}

func goldenContextCommit() *workerv1.ControlPlaneMessage {
	return goldenContextRequest(&workerv1.ContextRequest{Kind: &workerv1.ContextRequest_Commit{Commit: &workerv1.ContextCommit{
		Sha256: goldenContextSHA256,
	}}})
}

func goldenContextAbort() *workerv1.ControlPlaneMessage {
	return goldenContextRequest(&workerv1.ContextRequest{Kind: &workerv1.ContextRequest_Abort{Abort: &workerv1.ContextAbort{}}})
}

func goldenContextRemove() *workerv1.ControlPlaneMessage {
	return goldenContextRequest(&workerv1.ContextRequest{Kind: &workerv1.ContextRequest_Remove{Remove: &workerv1.ContextRemove{
		Directory: goldenContextDirectory,
		Name:      "spec.pdf",
	}}})
}

func goldenContextReply(reply *workerv1.ContextReply) *workerv1.WorkerMessage {
	reply.RequestId = goldenContextRequestID
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ContextReply{ContextReply: reply}}
}

func goldenHelloContextSlot() *workerv1.WorkerMessage {
	m := goldenHello()
	m.GetHello().Capabilities.Features = []string{workerws.FeatureContextSlot}
	return m
}

func goldenContextReady() *workerv1.WorkerMessage {
	return goldenContextReply(&workerv1.ContextReply{Body: &workerv1.ContextReply_Ready{Ready: &workerv1.ContextReady{}}})
}

func goldenContextAck() *workerv1.WorkerMessage {
	return goldenContextReply(&workerv1.ContextReply{Body: &workerv1.ContextReply_Ack{Ack: &workerv1.ContextAck{NextIndex: 4}}})
}

func goldenContextStored() *workerv1.WorkerMessage {
	return goldenContextReply(&workerv1.ContextReply{Body: &workerv1.ContextReply_Stored{Stored: &workerv1.ContextStored{
		Path:   "/home/ro-agent/projects/website/.ro-context/spec-2.pdf",
		Name:   "spec-2.pdf",
		Size:   2202009,
		Sha256: goldenContextSHA256,
	}}})
}

func goldenContextRemoved() *workerv1.WorkerMessage {
	return goldenContextReply(&workerv1.ContextReply{Body: &workerv1.ContextReply_Removed{Removed: &workerv1.ContextRemoved{}}})
}

func goldenContextError() *workerv1.WorkerMessage {
	return goldenContextReply(&workerv1.ContextReply{Body: &workerv1.ContextReply_Error{Error: &workerv1.ContextError{
		Code:   workerv1.ContextError_CODE_SLOT_FULL,
		Detail: "the slot holds 200 MiB, its limit",
	}}})
}

func checkGolden[M proto.Message](t *testing.T, name string, golden func() M) {
	t.Helper()
	path := filepath.Join("..", "..", "..", "..", "tests", "contract", "fixtures", "worker", "v1", name)
	got, err := proto.MarshalOptions{Deterministic: true}.Marshal(golden())
	if err != nil {
		t.Fatal(err)
	}
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture (run with -update to create): %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("encoding of the golden %s changed; if intended, rerun with -update and review the diff", name)
	}
	decoded := golden().ProtoReflect().New().Interface()
	if err := proto.Unmarshal(want, decoded); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(decoded, golden()) {
		t.Fatalf("fixture %s does not decode to the golden message", name)
	}
}

func TestGoldenWorkerHello(t *testing.T) {
	checkGolden(t, "worker_message_hello.binpb", goldenHello)
}

func TestGoldenSessionOutput(t *testing.T) {
	checkGolden(t, "worker_message_session_output.binpb", goldenSessionOutput)
}

func TestGoldenSessionAnnounce(t *testing.T) {
	checkGolden(t, "worker_message_session_announce.binpb", goldenSessionAnnounce)
}

func TestGoldenRejectedUnauthorized(t *testing.T) {
	checkGolden(t, "control_plane_message_rejected_unauthorized.binpb", goldenRejectedUnauthorized)
}

func TestGoldenWorkerHelloWithInstance(t *testing.T) {
	checkGolden(t, "worker_message_hello_instance.binpb", goldenHelloWithInstance)
}

func TestGoldenRejectedAnotherInstance(t *testing.T) {
	checkGolden(t, "control_plane_message_rejected_another_instance.binpb", goldenRejectedAnotherInstance)
}

func TestGoldenExecutionMessages(t *testing.T) {
	for name, golden := range map[string]func() *workerv1.ControlPlaneMessage{
		"control_plane_message_execution_dispatch.binpb":    goldenExecutionDispatch,
		"control_plane_message_execution_events_ack.binpb":  goldenExecutionEventsAck,
		"control_plane_message_approval_decision.binpb":     goldenApprovalDecision,
		"control_plane_message_execution_cancel.binpb":      goldenExecutionCancel,
		"control_plane_message_held_executions_reply.binpb": goldenHeldExecutionsReply,
	} {
		t.Run(name, func(t *testing.T) { checkGolden(t, name, golden) })
	}
	for name, golden := range map[string]func() *workerv1.WorkerMessage{
		"worker_message_execution_accepted_ended.binpb":  goldenExecutionAcceptedEnded,
		"worker_message_execution_refused.binpb":         goldenExecutionRefused,
		"worker_message_execution_event_tool_call.binpb": goldenExecutionEventToolCall,
		"worker_message_execution_event_gap.binpb":       goldenExecutionEventGap,
		"worker_message_approval_asked.binpb":            goldenApprovalAsked,
		"worker_message_execution_ended.binpb":           goldenExecutionEnded,
		"worker_message_held_executions.binpb":           goldenHeldExecutions,
	} {
		t.Run(name, func(t *testing.T) { checkGolden(t, name, golden) })
	}
}

func TestGoldenParallelTerminalsMessages(t *testing.T) {
	for name, golden := range map[string]func() *workerv1.ControlPlaneMessage{
		"control_plane_message_session_assigned_slot.binpb": goldenSessionAssignedSlot,
		"control_plane_message_session_start.binpb":         goldenSessionStart,
		"control_plane_message_session_end.binpb":           goldenSessionEnd,
	} {
		t.Run(name, func(t *testing.T) { checkGolden(t, name, golden) })
	}
	for name, golden := range map[string]func() *workerv1.WorkerMessage{
		"worker_message_hello_parallel.binpb":            goldenHelloParallel,
		"worker_message_session_announce_replaces.binpb": goldenSessionAnnounceReplaces,
		"worker_message_session_command_refused.binpb":   goldenSessionCommandRefused,
		"worker_message_projects_report.binpb":           goldenProjectsReport,
	} {
		t.Run(name, func(t *testing.T) { checkGolden(t, name, golden) })
	}
}

func TestGoldenFileBrowserMessages(t *testing.T) {
	for name, golden := range map[string]func() *workerv1.ControlPlaneMessage{
		"control_plane_message_files_request_list.binpb": goldenFilesRequestList,
		"control_plane_message_files_request_read.binpb": goldenFilesRequestRead,
	} {
		t.Run(name, func(t *testing.T) { checkGolden(t, name, golden) })
	}
	for name, golden := range map[string]func() *workerv1.WorkerMessage{
		"worker_message_hello_file_browser.binpb":             goldenHelloFileBrowser,
		"worker_message_files_reply_listing.binpb":            goldenFilesReplyListing,
		"worker_message_files_reply_content.binpb":            goldenFilesReplyContent,
		"worker_message_files_reply_error.binpb":              goldenFilesReplyError,
		"worker_message_files_reply_listing_first_part.binpb": goldenFilesReplyListingFirstPart,
		"worker_message_files_reply_listing_truncated.binpb":  goldenFilesReplyListingTruncated,
		"worker_message_files_reply_listing_last_part.binpb":  goldenFilesReplyListingLastPart,
		"worker_message_files_reply_content_binary.binpb":     goldenFilesReplyContentBinary,
		"worker_message_files_reply_error_invalid_name.binpb": goldenFilesReplyErrorInvalidName,
	} {
		t.Run(name, func(t *testing.T) { checkGolden(t, name, golden) })
	}
}

// The golden listings follow the documented order (folders first, then
// everything else, each by name compared case-insensitively), and every
// golden reply part fits MaxFilesPartBytes.
func TestGoldenFileBrowserRepliesKeepTheContract(t *testing.T) {
	for _, golden := range []func() *workerv1.WorkerMessage{
		goldenFilesReplyListing, goldenFilesReplyContent, goldenFilesReplyError,
		goldenFilesReplyListingFirstPart, goldenFilesReplyListingTruncated, goldenFilesReplyListingLastPart,
		goldenFilesReplyContentBinary, goldenFilesReplyErrorInvalidName,
	} {
		m := golden()
		if n := proto.Size(m); n > workerws.MaxFilesPartBytes {
			t.Errorf("%s: %d bytes, more than MaxFilesPartBytes", m.GetFilesReply().GetRequestId(), n)
		}
		entries := m.GetFilesReply().GetListing().GetEntries()
		less := func(a, b *workerv1.DirectoryListing_Entry) bool {
			ad, bd := a.GetKind() == workerv1.DirectoryListing_KIND_DIRECTORY, b.GetKind() == workerv1.DirectoryListing_KIND_DIRECTORY
			if ad != bd {
				return ad
			}
			return strings.ToLower(a.GetName()) < strings.ToLower(b.GetName())
		}
		for i := 1; i < len(entries); i++ {
			if less(entries[i], entries[i-1]) {
				t.Errorf("%s: %q sorts before %q", m.GetFilesReply().GetRequestId(), entries[i].GetName(), entries[i-1].GetName())
			}
		}
	}
}

// Every body field of both frame types is classified, and exactly the
// supervised-runs ones count as execution messages.
func TestIsExecutionMessage(t *testing.T) {
	want := map[protoreflect.Name]bool{
		"execution_accepted": true, "execution_refused": true, "execution_event": true,
		"approval_asked": true, "execution_ended": true, "held_executions": true,
		"execution_dispatch": true, "execution_events_ack": true, "approval_decision": true,
		"execution_cancel": true, "held_executions_reply": true,
	}
	execution := 0
	for _, frame := range []proto.Message{&workerv1.WorkerMessage{}, &workerv1.ControlPlaneMessage{}} {
		if workerws.IsExecutionMessage(frame) {
			t.Errorf("an empty %T counts as an execution message", frame)
		}
		fields := frame.ProtoReflect().Descriptor().Oneofs().ByName("body").Fields()
		for i := range fields.Len() {
			f := fields.Get(i)
			m := frame.ProtoReflect().New()
			m.Set(f, protoreflect.ValueOfMessage(m.NewField(f).Message()))
			if got := workerws.IsExecutionMessage(m.Interface()); got != want[f.Name()] {
				t.Errorf("%s.%s: IsExecutionMessage = %v, want %v", frame.ProtoReflect().Descriptor().Name(), f.Name(), got, want[f.Name()])
			}
			if want[f.Name()] {
				execution++
			}
		}
	}
	if execution != len(want) {
		t.Errorf("found %d execution fields, want %d", execution, len(want))
	}
}

func TestGoldenHomeAgentMessages(t *testing.T) {
	for name, golden := range map[string]func() *workerv1.ControlPlaneMessage{
		"control_plane_message_session_start_home.binpb":                 goldenSessionStartHome,
		"control_plane_message_home_command_result_done.binpb":           goldenHomeCommandResultDone,
		"control_plane_message_home_command_result_awaiting_owner.binpb": goldenHomeCommandResultAwaitingOwner,
		"control_plane_message_home_command_result_refused.binpb":        goldenHomeCommandResultRefused,
	} {
		t.Run(name, func(t *testing.T) { checkGolden(t, name, golden) })
	}
	for name, golden := range map[string]func() *workerv1.WorkerMessage{
		"worker_message_hello_home_agent.binpb":      goldenHelloHomeAgent,
		"worker_message_session_announce_home.binpb": goldenSessionAnnounceHome,
		"worker_message_home_command_open.binpb":     goldenHomeCommandOpen,
		"worker_message_home_command_end.binpb":      goldenHomeCommandEnd,
		"worker_message_home_command_status.binpb":   goldenHomeCommandStatus,
	} {
		t.Run(name, func(t *testing.T) { checkGolden(t, name, golden) })
	}
}

func TestGoldenContextSlotMessages(t *testing.T) {
	for name, golden := range map[string]func() *workerv1.ControlPlaneMessage{
		"control_plane_message_context_begin.binpb":  goldenContextBegin,
		"control_plane_message_context_chunk.binpb":  goldenContextChunk,
		"control_plane_message_context_commit.binpb": goldenContextCommit,
		"control_plane_message_context_abort.binpb":  goldenContextAbort,
		"control_plane_message_context_remove.binpb": goldenContextRemove,
	} {
		t.Run(name, func(t *testing.T) { checkGolden(t, name, golden) })
	}
	for name, golden := range map[string]func() *workerv1.WorkerMessage{
		"worker_message_hello_context_slot.binpb": goldenHelloContextSlot,
		"worker_message_context_ready.binpb":      goldenContextReady,
		"worker_message_context_ack.binpb":        goldenContextAck,
		"worker_message_context_stored.binpb":     goldenContextStored,
		"worker_message_context_removed.binpb":    goldenContextRemoved,
		"worker_message_context_error.binpb":      goldenContextError,
	} {
		t.Run(name, func(t *testing.T) { checkGolden(t, name, golden) })
	}
}

// A frame over MaxFrameBytes closes the whole connection, so a full chunk must
// fit with room to spare, even with a request id far longer than a real one.
func TestContextChunkFitsAFrame(t *testing.T) {
	m := &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_ContextRequest{ContextRequest: &workerv1.ContextRequest{
		RequestId: strings.Repeat("r", 128),
		Kind: &workerv1.ContextRequest_Chunk{Chunk: &workerv1.ContextChunk{
			Index: 1<<32 - 1,
			Data:  bytes.Repeat([]byte{0xff}, workerws.MaxContextChunkBytes),
		}},
	}}}
	if n := proto.Size(m); n > workerws.MaxFilesPartBytes {
		t.Errorf("a full chunk is %d bytes, more than %d", n, workerws.MaxFilesPartBytes)
	}
}
