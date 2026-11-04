package execution

import (
	"fmt"
	"slices"
)

// Outcome is how a run or an execution ended.
type Outcome string

// Outcomes.
const (
	OutcomeSucceeded    Outcome = "succeeded"
	OutcomeFailed       Outcome = "failed"
	OutcomeCancelled    Outcome = "cancelled"
	OutcomeLimitReached Outcome = "limit_reached"
	// OutcomeLost is recorded by the control plane, never reported by a
	// worker: nothing was heard by the deadline plus grace. A late report
	// replaces it.
	OutcomeLost Outcome = "lost"
)

// StopReason says why it ended, within its outcome.
type StopReason string

// Stop reasons, grouped by the outcome they belong to (see reasonsFor).
const (
	StopCompleted StopReason = "completed" // the agent finished its turn

	StopAgentFailed     StopReason = "agent_failed"     // the agent or its adapter failed
	StopRefused         StopReason = "refused"          // the worker refused the dispatch; nothing started
	StopWorkerRestarted StopReason = "worker_restarted" // a restarted worker stopped what its previous process left (F4)
	StopWorkerShutdown  StopReason = "worker_shutdown"  // the worker stopped it while shutting down

	StopCancelRequested StopReason = "cancel_requested" // the owner cancelled, or the worker was revoked (F11)

	StopWallClock  StopReason = "wall_clock"
	StopTokenLimit StopReason = "token_limit"

	StopUnreachable StopReason = "unreachable" // lost: nothing heard by the deadline plus grace
)

var reasonsFor = map[Outcome][]StopReason{
	OutcomeSucceeded: {StopCompleted},
	OutcomeFailed:    {StopAgentFailed, StopRefused, StopWorkerRestarted, StopWorkerShutdown},
	// The worker reports what it stopped for its own shutdown as cancelled:
	// nothing went wrong with the agent (worker/executor outcomeFor).
	OutcomeCancelled:    {StopCancelRequested, StopWorkerShutdown},
	OutcomeLimitReached: {StopWallClock, StopTokenLimit},
	OutcomeLost:         {StopUnreachable},
}

// CheckEnd reports whether reason is a stop reason of outcome.
func CheckEnd(o Outcome, reason StopReason) error {
	reasons, ok := reasonsFor[o]
	if !ok {
		return fmt.Errorf("%w: unknown outcome %q", ErrInvalidEnd, o)
	}
	if !slices.Contains(reasons, reason) {
		return fmt.Errorf("%w: %q is not a stop reason of %s", ErrInvalidEnd, reason, o)
	}
	return nil
}

// Termination is whether the worker confirmed that nothing of the execution
// is still running.
type Termination string

// Terminations.
const (
	// TerminationVerified: the worker checked that the execution's cgroup is
	// empty or its container gone.
	TerminationVerified Termination = "verified"
	// TerminationUnverified: it could not check (the process-group fallback,
	// a failed check, or a lost execution).
	TerminationUnverified Termination = "unverified"
)

// Usage is what the adapter reported, if anything. Zero means not reported.
type Usage struct {
	InputTokens  int64
	OutputTokens int64
}

// DiffSummary describes the execution's branch against its base. The diff
// itself stays on the worker.
type DiffSummary struct {
	BaseCommit   string
	HeadCommit   string
	FilesChanged int
	LinesAdded   int
	LinesDeleted int
	Bytes        int64
	SHA256       string // hex
	// Omitted lists the added or deleted files over the worker's blob
	// threshold (64 MiB, D-068.1): the diff marks each one binary, and this
	// says which files those were and how large. Also any file left out of
	// the diff as too large for the worker's git (D-068.3).
	Omitted []OmittedFile `json:"omitted,omitempty"`
	// OmittedIncomplete says Omitted may not be all of them.
	OmittedIncomplete bool `json:"omitted_incomplete,omitempty"`
}

// OmittedFile is one file a diff summary lists as omitted.
type OmittedFile struct {
	Path     string `json:"path"`
	Bytes    int64  `json:"bytes"`
	Added    bool   `json:"added"`
	Modified bool   `json:"modified,omitempty"`
}

// EndReport is what a worker reports when an execution ends.
type EndReport struct {
	Outcome      Outcome
	StopReason   StopReason
	Termination  Termination
	LeftoverPIDs []int // only with TerminationUnverified
	Usage        Usage
	Diff         *DiffSummary
}

func (r EndReport) check() error {
	if r.Outcome == OutcomeLost {
		return fmt.Errorf("%w: a worker cannot report lost", ErrInvalidEnd)
	}
	if err := CheckEnd(r.Outcome, r.StopReason); err != nil {
		return err
	}
	switch r.Termination {
	case TerminationVerified:
		if len(r.LeftoverPIDs) > 0 {
			return fmt.Errorf("%w: verified termination with leftover pids %v", ErrInvalidEnd, r.LeftoverPIDs)
		}
	case TerminationUnverified:
	default:
		return fmt.Errorf("%w: unknown termination %q", ErrInvalidEnd, r.Termination)
	}
	return nil
}
