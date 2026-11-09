package executor

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor"
)

// These are the executor's own types. The wire messages
// (orchestrator.execution.v1, plan task A4) are translated to and from them
// at the connection, so nothing here depends on generated code.

// Dispatch asks the worker to run one execution. The execution id is the
// dispatch id: a repeat is answered from the record and never starts
// anything twice.
type Dispatch struct {
	ExecutionID string    `json:"execution_id"`
	RunID       string    `json:"run_id"`
	Attempt     int       `json:"attempt"`
	AgentType   string    `json:"agent_type"`
	Workspace   Workspace `json:"workspace"`
	Task        string    `json:"task"`
	Limits      Limits    `json:"limits"`
	// Policy is the approval policy name (design §6): read-only, ask or
	// trusted. The worker evaluates it on every permission request
	// (approvals.go); any other value is refused.
	Policy string `json:"policy,omitempty"`
	// Isolation is how the agent is kept from the worker. Empty is
	// IsolationHost.
	Isolation Isolation `json:"isolation,omitempty"`
}

// Isolation is how an execution's agent is kept from the worker and the
// owner's credentials.
type Isolation string

// Isolations.
const (
	// IsolationHost runs the agent as the worker's user, in a worktree of
	// the repository (design §7). Not a boundary, and its stops are never
	// reported verified (S3): only for the mock agent, in tests (D-049).
	IsolationHost Isolation = "host"
	// IsolationRunUser runs the agent as the run user, in a clone under the
	// runs root, with an allowlisted environment (D-049, credential
	// boundary spec §5). Only where Config.RunUser is set.
	IsolationRunUser Isolation = "run_user"
)

// sameUserNote is the TerminationNote of a host execution's stop.
const sameUserNote = "the agent ran as the worker's own user, which can move a process out of its scope: the stop is not verified (D-049)"

// sameUser reports whether d's agent runs as the worker's own user.
func sameUser(d Dispatch) bool { return d.Isolation != IsolationRunUser }

// isolationOf is the dispatch's isolation, IsolationHost if it named none.
func isolationOf(d Dispatch) string {
	if d.Isolation == "" {
		return string(IsolationHost)
	}
	return string(d.Isolation)
}

// Workspace names the repository and the ref the execution starts from.
type Workspace struct {
	RepoPath string `json:"repo_path"`
	BaseRef  string `json:"base_ref"`
}

// Limits on one execution.
type Limits struct {
	// Duration is the wall-clock limit, timed on the worker's monotonic
	// clock from the start (design §4, durations not deadlines).
	Duration time.Duration `json:"duration"`
	// Tokens is the best-effort token limit; zero means none. Not enforced
	// yet (plan task D1).
	Tokens int64 `json:"tokens,omitempty"`
}

// State of an execution on the worker.
type State string

// Execution states, as the record holds them and a repeat dispatch is
// answered with.
const (
	StateAccepted State = "accepted"
	StateRunning  State = "running"
	StateEnded    State = "ended"
)

// Outcome of an execution (state model: AgentRun.outcome, without `lost`,
// which only the control plane decides).
type Outcome string

// Outcomes.
const (
	OutcomeSucceeded    Outcome = "succeeded"
	OutcomeFailed       Outcome = "failed"
	OutcomeCancelled    Outcome = "cancelled"
	OutcomeLimitReached Outcome = "limit_reached"
)

// StopReason says why an execution ended.
type StopReason string

// Stop reasons.
const (
	// The agent ended its turn.
	StopEndTurn StopReason = "end_turn"
	// The agent ended its turn for a reason of its own (ACP stopReason
	// max_tokens, max_turn_requests, refusal, or cancelled when nobody
	// asked); AgentStopReason has the agent's word.
	StopAgent StopReason = "agent_stopped"
	// The agent process exited or the connection broke mid-turn.
	StopAgentExited StopReason = "agent_exited"
	// The workspace could not be prepared.
	StopWorkspaceFailed StopReason = "workspace_failed"
	// The agent could not be started or failed the ACP handshake.
	StopAgentFailed StopReason = "agent_failed"
	// The session mode could not be pinned, or the agent left it.
	StopModeMismatch StopReason = "mode_mismatch"
	// A restarted worker found the execution an earlier process ran.
	StopWorkerRestarted StopReason = "worker_restarted"
	// The wall-clock limit was reached.
	StopWallClock StopReason = "wall_clock"
	// The owner cancelled the run.
	StopCancelled StopReason = "cancelled"
	// The worker's credential was revoked (failure model F11).
	StopRevoked StopReason = "revoked"
	// The worker itself shut down.
	StopWorkerShutdown StopReason = "worker_shutdown"
	// The control plane answered `unknown` for it on reconnect (design §4).
	StopUnknownExecution StopReason = "unknown_execution"
)

// Termination says whether the end of an execution's processes was
// verified (state model: Execution.termination).
type Termination string

// Termination values.
const (
	TerminationVerified   Termination = "verified"
	TerminationUnverified Termination = "unverified"
)

// EndReport is how an execution ended. It is written to the record before
// it is sent, and a repeat dispatch is answered with it.
type EndReport struct {
	Outcome    Outcome    `json:"outcome"`
	StopReason StopReason `json:"stop_reason"`
	// AgentStopReason is the ACP stopReason, if the turn ended with one.
	AgentStopReason string `json:"agent_stop_reason,omitempty"`
	// Error is a short description for failed ends. It never carries agent
	// output.
	Error string `json:"error,omitempty"`

	Termination Termination `json:"termination"`
	// TerminationNote says why a stop the containment verified is still
	// reported unverified: under IsolationHost the agent is the worker's
	// own user, and can move itself out of its scope (S3, D-049).
	TerminationNote string          `json:"termination_note,omitempty"`
	LeftoverPIDs    []int           `json:"leftover_pids,omitempty"`
	Containment     supervisor.Kind `json:"containment,omitempty"`

	// Usage is the last usage the agent reported, as the agent sent it.
	Usage json.RawMessage `json:"usage,omitempty"`

	// The worktree and branch survive every end. Under IsolationRunUser
	// the branch is fetched back from the run's clone, which is then
	// removed; Worktree is set only if the fetch failed and the clone was
	// kept, and names it.
	Worktree   string `json:"worktree,omitempty"`
	Branch     string `json:"branch,omitempty"`
	BaseCommit string `json:"base_commit,omitempty"`

	// LastSeq is the seq of the execution's last event.
	LastSeq uint64    `json:"last_seq"`
	EndedAt time.Time `json:"ended_at"`

	// Recovery marks the end a restarted worker instance determined and
	// verified itself, on the same machine, for an execution an earlier
	// instance accepted (failure model F4, F12; D-064). The other recovery
	// end report is the end the accepting instance (or an earlier
	// restarted one) had recorded, relayed unchanged: the connection marks
	// it recovery when it sends it from another instance (runbridge). A
	// record from another machine reports nothing.
	Recovery bool `json:"recovery,omitempty"`

	// Diff summarizes the branch against BaseCommit at the end (plan task
	// A10): what the agent committed, after the run user's clone was
	// fetched back. Nil when there is no branch. With BaseCommit alone (no
	// SHA256) when the fetch back failed or git could not summarize it.
	Diff *DiffSummary `json:"diff,omitempty"`
}

// DiffSummary is the canonical diff of an execution's branch against its
// base commit (git.Diff), as the end report has it: the review page gets
// the same bytes on request, and their sha256 says whether the branch
// moved since.
type DiffSummary struct {
	BaseCommit   string `json:"base_commit"`
	HeadCommit   string `json:"head_commit"`
	FilesChanged int    `json:"files_changed"`
	LinesAdded   int64  `json:"lines_added"`
	LinesDeleted int64  `json:"lines_deleted"`
	Bytes        int64  `json:"bytes"`
	SHA256       string `json:"sha256"`
	// OmittedFiles lists the changed files with a blob over git's omission
	// threshold (git.OmitThreshold), set even when git could not write the diff.
	OmittedFiles []git.OmittedFile `json:"omitted,omitempty"`
	// OmittedIncomplete says OmittedFiles may not be all of them.
	OmittedIncomplete bool `json:"omitted_incomplete,omitempty"`
}

// Reply answers a dispatch.
type Reply struct {
	ExecutionID string `json:"execution_id"`
	// State is the record's state. It is empty when the dispatch is
	// refused.
	State State `json:"state,omitempty"`
	// InstanceID is the worker process that accepted the execution, as its
	// record says. A restarted process answering a repeat dispatch names
	// the earlier one, so the control plane keeps that one as the writer
	// and takes only a recovery end report from this one (failure model
	// F12). Empty when the dispatch is refused.
	InstanceID string `json:"instance_id,omitempty"`
	// Refused says why nothing was accepted (unknown agent, no such
	// repository, invalid dispatch), for a human. Empty when accepted.
	Refused string `json:"refused,omitempty"`
	// Reason is Refused's kind, set with it: what the connection reports
	// as ExecutionRefused.reason, so nothing parses Refused.
	Reason RefusalReason `json:"reason,omitempty"`
	// End is the end report once the execution has ended.
	End *EndReport `json:"end,omitempty"`
	// NoAnswer says the worker may not answer this dispatch at all
	// (D-063): its record is another machine's or could not be read, its
	// end after a restart could not be verified, or the control plane
	// answered unknown for it. Something may have started and may still
	// run, so it is not a refusal; the control plane keeps the execution
	// dispatched and judges it lost after its deadline (F4, F12).
	NoAnswer bool `json:"no_answer,omitempty"`
}

// RefusalReason is why a dispatch was refused, as the protocol's
// ExecutionRefused.Reason has it.
type RefusalReason string

// Refusal reasons.
const (
	// A required field is empty or malformed.
	RefusedInvalid RefusalReason = "invalid"
	// The agent type is not an adapter this worker can run supervised.
	RefusedUnknownAgent RefusalReason = "unknown_agent"
	// The repository is not one, or is not where the dispatch says.
	RefusedNoSuchRepo RefusalReason = "no_such_repo"
	// The isolation asked for is not available on this worker.
	RefusedIsolationUnavailable RefusalReason = "isolation_unavailable"
	// Host isolation needs systemd user lingering, and it is off. The
	// executor never refuses with it today: a worker without lingering
	// builds no executor at all (D-062), so it never offers managed runs.
	RefusedLingeringUnavailable RefusalReason = "lingering_unavailable"
	// The repository carries agent settings the adapter would load and
	// cannot be told to ignore (AgentSpec.RefuseRepoPaths).
	RefusedAgentSettings RefusalReason = "agent_settings"
	// The worker has no sign-in for the agent, or only one that expires
	// before the run's wall-clock limit plus a margin (signin.Margin) is
	// up (D-077, Config.Credentials).
	RefusedSignIn RefusalReason = "sign_in_unavailable"
	// The worker cannot take it now (shutting down, no room for its
	// state); nothing was started. The protocol has no reason for these
	// (REASON_UNSPECIFIED, with Refused as the detail).
	RefusedUnavailable RefusalReason = "unavailable"
)

// RefusalError refuses a dispatch for Reason. An AgentResolver returns one
// to say why; any other error it returns refuses as RefusedUnknownAgent.
type RefusalError struct {
	Reason RefusalReason
	Err    error
}

func (e *RefusalError) Error() string { return e.Err.Error() }
func (e *RefusalError) Unwrap() error { return e.Err }

// refuse is a RefusalError for reason.
func refuse(reason RefusalReason, format string, args ...any) error {
	return &RefusalError{Reason: reason, Err: fmt.Errorf(format, args...)}
}

// Held is one execution the worker holds, for the reconnect sequence
// (design §4, step 2).
type Held struct {
	ExecutionID string
	State       State
	LastSeq     uint64
}
