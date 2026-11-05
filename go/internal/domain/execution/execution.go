package execution

import (
	"fmt"
	"slices"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// State is where an Execution is.
type State string

// Execution states.
const (
	StateDispatched State = "dispatched" // sent (or to be re-sent) to the worker
	StateAccepted   State = "accepted"   // the worker wrote its record and holds it
	StateRunning    State = "running"
	StateStopping   State = "stopping" // the worker is stopping it
	StateEnded      State = "ended"
)

var moves = map[State][]State{
	StateDispatched: {StateAccepted, StateEnded},
	StateAccepted:   {StateRunning, StateStopping, StateEnded},
	StateRunning:    {StateStopping, StateEnded},
	StateStopping:   {StateEnded},
}

// CanMoveTo reports whether an execution in state s may move to next.
func (s State) CanMoveTo(next State) bool { return slices.Contains(moves[s], next) }

// Execution is one physical attempt at an AgentRun on one worker. See
// docs/architecture/state-model.md.
type Execution struct {
	ID       string
	RunID    string
	Attempt  int // from 1; v1 makes exactly one
	WorkerID string
	// InstanceID is the worker process that accepted it. Empty until then.
	InstanceID string
	// RecoveringInstanceID is the restarted process that sent the one
	// recovery end report, if any (failure model F12).
	RecoveringInstanceID string

	// Isolation is how its agent is kept from the worker, chosen once at
	// dispatch (ChooseIsolation) and never changed: the dispatch is re-sent
	// on every hello and must say the same each time.
	Isolation Isolation

	State             State
	LastContiguousSeq uint64
	WorktreePath      string
	Branch            string
	DispatchedAt      time.Time
	AcceptedAt        *time.Time
	EndedAt           *time.Time

	// Set once ended.
	Outcome      Outcome
	StopReason   StopReason
	Termination  Termination
	LeftoverPIDs []int
	Usage        Usage
	Diff         *DiffSummary
	// ReceivedLate: a report arrived after the execution was recorded lost.
	ReceivedLate bool

	// IntegrityErrors counts seqs reported again with different content.
	IntegrityErrors int
}

// NewExecution builds attempt number attempt of run, dispatched to the
// run's worker, with a fresh id.
func NewExecution(run AgentRun, attempt int, at time.Time) (Execution, error) {
	switch {
	case !ids.Valid(ids.AgentRun, run.ID):
		return Execution{}, fmt.Errorf("%w: run %q is not an arun_ id", ErrInvalidExecution, run.ID)
	case attempt < 1:
		return Execution{}, fmt.Errorf("%w: attempt %d, want 1 or more", ErrInvalidExecution, attempt)
	case run.State == RunEnded:
		return Execution{}, fmt.Errorf("%w: run %s has ended", ErrInvalidExecution, run.ID)
	}
	return Execution{
		ID: ids.NewAt(ids.Execution, at), RunID: run.ID, Attempt: attempt, WorkerID: run.WorkerID,
		State: StateDispatched, DispatchedAt: at,
	}, nil
}

// Report is something a worker reports about an execution's state:
// Accepted, Refused, Running, Stopping or an EndReport. Events go through
// CheckEventSender and Admit instead.
type Report interface{ report() }

// Accepted: the worker wrote its execution record and holds the execution.
type Accepted struct {
	// InstanceID is the worker process that wrote the record, and so
	// accepted the execution, as the record says. It becomes the
	// execution's writer. It need not be the sender: a restarted process
	// answers a re-sent dispatch from an earlier process's record, and then
	// names that process. It is not the writer itself, so it may send only
	// the recovery end report (failure model F12).
	InstanceID   string
	WorktreePath string
	Branch       string
}

// Refused: the worker will not run it (unknown agent, no such repository,
// isolation unavailable). Nothing was started.
type Refused struct{}

// Running: the agent has started, in the worktree and on the branch the
// worker reports (empty keeps what is recorded). Reported again while
// running, it only fills those in: a repeated acceptance can say running
// before the started event, which carries them, is replayed.
type Running struct {
	WorktreePath string
	Branch       string
}

// Stopping: the worker has begun the stop escalation.
type Stopping struct{}

func (Accepted) report()  {}
func (Refused) report()   {}
func (Running) report()   {}
func (Stopping) report()  {}
func (EndReport) report() {}

// Apply applies a report from the worker process instanceID of worker
// workerID. A report from anyone but the execution's writer is
// ErrReportRefused (see CheckSender); a report its state does not allow is
// ErrIllegalTransition.
//
// An end report identical to the stored end, from any instance of the
// execution's worker, changes nothing and is not an error (RepeatsEnd,
// D-064): the worker re-sends its end until it hears end_recorded.
func (e Execution) Apply(workerID, instanceID string, r Report, at time.Time) (Execution, error) {
	recovery, err := e.CheckSender(workerID, instanceID, r)
	if err != nil {
		return e, err
	}
	if e.RepeatsEnd(workerID, instanceID, r) {
		return e, nil
	}
	switch r := r.(type) {
	case Accepted:
		if e.lost() && e.InstanceID == "" {
			// Lost before its acceptance arrived: record who holds it, and
			// leave the end to the end report that follows.
			e.ReceivedLate = true
		} else if e, err = e.moveTo(StateAccepted); err != nil {
			return e, err
		}
		e.InstanceID, e.AcceptedAt = r.InstanceID, &at
		e.WorktreePath, e.Branch = r.WorktreePath, r.Branch
	case Refused:
		switch {
		case e.lost() && e.InstanceID == "":
			e.ReceivedLate = true // refused before it was recorded lost
		case e.State != StateDispatched:
			return e, fmt.Errorf("%w: execution %s refused while %s", ErrIllegalTransition, e.ID, e.State)
		}
		e.State, e.EndedAt = StateEnded, &at
		e.Outcome, e.StopReason, e.Termination = OutcomeFailed, StopRefused, TerminationVerified
	case Running:
		if e.State != StateRunning {
			if e, err = e.moveTo(StateRunning); err != nil {
				return e, err
			}
		}
		if r.WorktreePath != "" {
			e.WorktreePath = r.WorktreePath
		}
		if r.Branch != "" {
			e.Branch = r.Branch
		}
	case Stopping:
		return e.moveTo(StateStopping)
	case EndReport:
		if err := r.check(); err != nil {
			return e, err
		}
		if e.lost() {
			e.ReceivedLate = true // the true outcome replaces lost (design §3)
		} else if e, err = e.moveTo(StateEnded); err != nil {
			return e, err
		}
		if recovery {
			e.RecoveringInstanceID = instanceID
		}
		e.EndedAt = &at
		e.Outcome, e.StopReason, e.Termination = r.Outcome, r.StopReason, r.Termination
		e.LeftoverPIDs, e.Usage, e.Diff = slices.Clone(r.LeftoverPIDs), r.Usage, r.Diff
	default:
		return e, fmt.Errorf("%w: unknown report %T", ErrIllegalTransition, r)
	}
	return e, nil
}

// CheckSender decides whether the worker process instanceID of worker
// workerID may send r about this execution. Only the worker it was
// dispatched to may report on it. Before acceptance, any of that worker's
// instances may accept or refuse it; an acceptance must name the instance
// that accepted it (Accepted.InstanceID), which need not be the sender.
// Afterwards only the accepting instance may report, with two exceptions
// for a restarted worker (failure model F4, F12, D-064):
//
//   - one EndReport from a different instance is accepted as the recovery
//     end report, and recovery is true. After that, nothing new from the
//     recovering instance, or from any third instance, is accepted;
//   - an EndReport identical to the stored end (RepeatsEnd) is allowed
//     from any instance of the worker, the recovering one and later ones
//     included, and changes nothing. A restarted worker relays its
//     recorded end until it hears end_recorded, so refusing the repeat
//     would leave it holding the execution forever.
//
// Which connection a report came on is not known here; the caller checks
// that it is the worker's current one.
func (e Execution) CheckSender(workerID, instanceID string, r Report) (recovery bool, err error) {
	refuse := func(why string) (bool, error) {
		return false, fmt.Errorf("%w: execution %s: %s", ErrReportRefused, e.ID, why)
	}
	switch {
	case workerID != e.WorkerID:
		return refuse("from worker " + workerID + ", not its own")
	case instanceID == "":
		return refuse("from no instance")
	case e.RepeatsEnd(workerID, instanceID, r):
		return false, nil
	case e.InstanceID == "":
		switch r := r.(type) {
		case Accepted:
			if r.InstanceID == "" {
				return refuse("its acceptance names no accepting instance")
			}
			return false, nil
		case Refused:
			return false, nil
		}
		return refuse("not accepted yet")
	case instanceID == e.InstanceID:
		return false, nil
	case instanceID == e.RecoveringInstanceID:
		return refuse("its recovering instance has already sent its end report")
	case e.RecoveringInstanceID != "":
		return refuse("from a third instance of its worker")
	}
	if _, ok := r.(EndReport); ok {
		return true, nil
	}
	return refuse("from an instance other than the one that accepted it; only an end report may recover it")
}

// RepeatsEnd reports whether r is an end report identical to the end this
// execution has stored, from an instance of its own worker: a re-sent end
// whose acknowledgement was lost, or the end a restarted instance relays
// unchanged (D-064). The recovery flag is not part of it, and a recorded
// lost is never repeated: no worker reports lost.
func (e Execution) RepeatsEnd(workerID, instanceID string, r Report) bool {
	end, ok := r.(EndReport)
	return ok && workerID == e.WorkerID && instanceID != "" && e.InstanceID != "" &&
		e.State == StateEnded && !e.lost() && e.sameEnd(end)
}

// sameEnd reports whether e records exactly the end r reports.
func (e Execution) sameEnd(r EndReport) bool {
	if e.Outcome != r.Outcome || e.StopReason != r.StopReason || e.Termination != r.Termination ||
		!slices.Equal(e.LeftoverPIDs, r.LeftoverPIDs) || e.Usage != r.Usage {
		return false
	}
	if e.Diff == nil || r.Diff == nil {
		return e.Diff == nil && r.Diff == nil
	}
	d, o := *e.Diff, *r.Diff
	// The slices compare by their contents: a summary that lists omitted
	// files equals one listing the same files.
	return d.BaseCommit == o.BaseCommit && d.HeadCommit == o.HeadCommit &&
		d.FilesChanged == o.FilesChanged && d.LinesAdded == o.LinesAdded &&
		d.LinesDeleted == o.LinesDeleted && d.Bytes == o.Bytes && d.SHA256 == o.SHA256 &&
		d.OmittedIncomplete == o.OmittedIncomplete &&
		slices.EqualFunc(d.Omitted, o.Omitted, func(a, b OmittedFile) bool {
			return a == b
		})
}

// CheckEventSender decides whether the worker process instanceID of worker
// workerID may send events about this execution: only the instance that
// accepted it. A recovering instance sends its end report and nothing else.
func (e Execution) CheckEventSender(workerID, instanceID string) error {
	switch {
	case workerID != e.WorkerID:
		return fmt.Errorf("%w: execution %s: events from worker %s, not its own", ErrReportRefused, e.ID, workerID)
	case e.InstanceID == "":
		return fmt.Errorf("%w: execution %s: events before it was accepted", ErrReportRefused, e.ID)
	case instanceID != e.InstanceID:
		return fmt.Errorf("%w: execution %s: events from an instance other than the one that accepted it", ErrReportRefused, e.ID)
	}
	return nil
}

// NoteLateReport marks the execution received_late if it was recorded lost.
// Events that arrive after lost are still accepted (design §3).
func (e Execution) NoteLateReport() Execution {
	if e.lost() {
		e.ReceivedLate = true
	}
	return e
}

// MarkLost records that nothing was heard by the execution's deadline plus
// grace. Only the control plane decides this, and a late end report from
// the worker replaces it.
func (e Execution) MarkLost(at time.Time) (Execution, error) {
	e, err := e.moveTo(StateEnded)
	if err != nil {
		return e, err
	}
	e.EndedAt = &at
	e.Outcome, e.StopReason, e.Termination = OutcomeLost, StopUnreachable, TerminationUnverified
	return e, nil
}

func (e Execution) lost() bool { return e.State == StateEnded && e.Outcome == OutcomeLost }

func (e Execution) moveTo(next State) (Execution, error) {
	if !e.State.CanMoveTo(next) {
		return e, fmt.Errorf("%w: execution %s from %s to %s", ErrIllegalTransition, e.ID, e.State, next)
	}
	e.State = next
	return e, nil
}
