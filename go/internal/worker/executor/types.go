package executor

import (
	"encoding/json"
	"time"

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
	// Policy is the approval policy name (design §6). It is carried and
	// recorded; evaluating it is plan task A7.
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

	// Recovery marks the one end report a restarted worker instance may
	// send for an execution an earlier instance accepted (failure model
	// F4, F12). It is set only for an end verified on the same machine.
	Recovery bool `json:"recovery,omitempty"`

	// TODO(A10): the diff summary (base and head commits, files, lines,
	// bytes, sha256) of what the worktree holds.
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
	// repository, invalid dispatch).
	Refused string `json:"refused,omitempty"`
	// End is the end report once the execution has ended.
	End *EndReport `json:"end,omitempty"`
}

// Held is one execution the worker holds, for the reconnect sequence
// (design §4, step 2).
type Held struct {
	ExecutionID string
	State       State
	LastSeq     uint64
}
