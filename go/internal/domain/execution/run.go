package execution

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// Errors returned by the transitions in this package.
var (
	ErrInvalidRun        = errors.New("invalid agent run")
	ErrInvalidExecution  = errors.New("invalid execution")
	ErrIllegalTransition = errors.New("illegal state transition")
	ErrInvalidEnd        = errors.New("invalid end")
	ErrReportRefused     = errors.New("report refused")
	ErrInvalidSeq        = errors.New("invalid event seq")
)

// RunState is where an AgentRun is.
type RunState string

// Run states.
const (
	RunQueued   RunState = "queued"   // created; its execution is not yet accepted
	RunRunning  RunState = "running"  // its execution was accepted
	RunStopping RunState = "stopping" // a cancel was asked for; waiting for the worker's end report
	RunEnded    RunState = "ended"
)

var runMoves = map[RunState][]RunState{
	RunQueued:   {RunRunning, RunStopping, RunEnded},
	RunRunning:  {RunStopping, RunEnded},
	RunStopping: {RunEnded},
}

// CanMoveTo reports whether a run in state s may move to next.
func (s RunState) CanMoveTo(next RunState) bool { return slices.Contains(runMoves[s], next) }

// Workspace is where the agent works: a repository on the worker and the
// ref its branch starts from.
type Workspace struct {
	RepoPath string
	BaseRef  string
}

// Limits bound a run. The wall clock is the only hard limit (design §9).
type Limits struct {
	WallClock  time.Duration
	TokenLimit int64 // best effort; zero for none
	Policy     approval.PolicyName
}

// AgentRun is what the owner asked for. See docs/architecture/state-model.md.
type AgentRun struct {
	ID        string
	AccountID string
	WorkerID  string
	AgentType string // adapter name, as in TerminalSession.AgentType
	Workspace Workspace
	Task      string // the owner's own instruction, not agent output
	Limits    Limits

	State             RunState
	CreatedAt         time.Time
	CancelRequestedAt *time.Time
	EndedAt           *time.Time
	Outcome           Outcome    // set once ended
	StopReason        StopReason // set once ended
}

// RunSpec is what a new run needs.
type RunSpec struct {
	AccountID string
	WorkerID  string
	AgentType string
	Workspace Workspace
	Task      string
	Limits    Limits
}

// NewAgentRun builds a queued run with a fresh id.
func NewAgentRun(s RunSpec, at time.Time) (AgentRun, error) {
	bad := func(format string, a ...any) (AgentRun, error) {
		return AgentRun{}, fmt.Errorf("%w: "+format, append([]any{ErrInvalidRun}, a...)...)
	}
	switch {
	case !ids.Valid(ids.Account, s.AccountID):
		return bad("account %q is not an acct_ id", s.AccountID)
	case !ids.Valid(ids.Worker, s.WorkerID):
		return bad("worker %q is not a worker_ id", s.WorkerID)
	case s.AgentType == "":
		return bad("agent type is required")
	case s.Workspace.RepoPath == "":
		return bad("repository path is required")
	case s.Task == "":
		return bad("task is required")
	case s.Limits.WallClock <= 0:
		return bad("wall clock limit must be positive, got %s", s.Limits.WallClock)
	case s.Limits.TokenLimit < 0:
		return bad("token limit must not be negative, got %d", s.Limits.TokenLimit)
	}
	if _, err := approval.ParsePolicyName(string(s.Limits.Policy)); err != nil {
		return bad("%v", err)
	}
	return AgentRun{
		ID: ids.NewAt(ids.AgentRun, at), AccountID: s.AccountID, WorkerID: s.WorkerID,
		AgentType: s.AgentType, Workspace: s.Workspace, Task: s.Task, Limits: s.Limits,
		State: RunQueued, CreatedAt: at,
	}, nil
}

func (r AgentRun) moveTo(next RunState) (AgentRun, error) {
	if !r.State.CanMoveTo(next) {
		return r, fmt.Errorf("%w: run %s from %s to %s", ErrIllegalTransition, r.ID, r.State, next)
	}
	r.State = next
	return r, nil
}

// Start records that the run's execution was accepted.
func (r AgentRun) Start() (AgentRun, error) { return r.moveTo(RunRunning) }

// RequestCancel records the cancel intent. It is never an error to ask
// twice, or to ask after the run ended: the first request's time is kept,
// and an ended run is unchanged. A run that has not ended shows stopping
// until the worker reports the end.
func (r AgentRun) RequestCancel(at time.Time) AgentRun {
	if r.State == RunEnded {
		return r
	}
	if r.CancelRequestedAt == nil {
		r.CancelRequestedAt = &at
	}
	r.State = RunStopping
	return r
}

// End records how the run ended.
func (r AgentRun) End(o Outcome, reason StopReason, at time.Time) (AgentRun, error) {
	if err := CheckEnd(o, reason); err != nil {
		return r, err
	}
	r, err := r.moveTo(RunEnded)
	if err != nil {
		return r, err
	}
	r.Outcome, r.StopReason, r.EndedAt = o, reason, &at
	return r, nil
}

// ReplaceLost replaces a lost outcome with the true one from a late report
// (design §3). Only lost is ever replaced.
func (r AgentRun) ReplaceLost(o Outcome, reason StopReason, at time.Time) (AgentRun, error) {
	if r.State != RunEnded || r.Outcome != OutcomeLost {
		return r, fmt.Errorf("%w: run %s is %s/%s, not lost", ErrIllegalTransition, r.ID, r.State, r.Outcome)
	}
	if o == OutcomeLost {
		return r, fmt.Errorf("%w: lost cannot replace lost", ErrInvalidEnd)
	}
	if err := CheckEnd(o, reason); err != nil {
		return r, err
	}
	r.Outcome, r.StopReason, r.EndedAt = o, reason, &at
	return r, nil
}
