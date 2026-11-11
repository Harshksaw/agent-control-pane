package memory

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
)

// Supervised runs, mirroring store/postgres/runs.go and the constraints in
// its migration 00004. Rows are kept as a PostgreSQL round trip returns
// them: times in UTC to the microsecond, empty lists as nil, and copies of
// anything a caller could change.

// GetAgentRun implements store.Store.
func (m *Store) GetAgentRun(_ context.Context, id, accountID string) (execution.AgentRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.ownedRun(id, accountID) {
		return execution.AgentRun{}, store.ErrNotFound
	}
	return m.state.runs[id], nil
}

// GetAgentRunUnscoped implements store.Store.
func (m *Store) GetAgentRunUnscoped(_ context.Context, id string) (execution.AgentRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.state.runs[id]
	if !ok {
		return execution.AgentRun{}, store.ErrNotFound
	}
	return r, nil
}

// ListAgentRuns implements store.Store.
func (m *Store) ListAgentRuns(_ context.Context, accountID string) ([]execution.AgentRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []execution.AgentRun
	for _, r := range m.state.runs {
		if accountID != "" && r.AccountID == accountID {
			out = append(out, r)
		}
	}
	// Newest first, ties broken by id descending, matching store/postgres.
	slices.SortFunc(out, func(a, b execution.AgentRun) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(b.ID, a.ID)
	})
	return out, nil
}

// ownedRun reports whether runID is one of accountID's runs. An empty
// accountID owns none. The caller holds m.mu.
func (m *Store) ownedRun(runID, accountID string) bool {
	r, ok := m.state.runs[runID]
	return ok && accountID != "" && r.AccountID == accountID
}

// ownedExecution is ownedRun for an execution.
func (m *Store) ownedExecution(executionID, accountID string) bool {
	e, ok := m.state.execs[executionID]
	return ok && m.ownedRun(e.RunID, accountID)
}

// GetExecution implements store.Store.
func (m *Store) GetExecution(_ context.Context, id, accountID string) (execution.Execution, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.ownedExecution(id, accountID) {
		return execution.Execution{}, store.ErrNotFound
	}
	return copyExecution(m.state.execs[id]), nil
}

// GetExecutionUnscoped implements store.Store.
func (m *Store) GetExecutionUnscoped(_ context.Context, id string) (execution.Execution, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.state.execs[id]
	if !ok {
		return execution.Execution{}, store.ErrNotFound
	}
	return copyExecution(e), nil
}

// ListExecutions implements store.Store.
func (m *Store) ListExecutions(_ context.Context, runID, accountID string) ([]execution.Execution, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.ownedRun(runID, accountID) {
		return nil, nil
	}
	var out []execution.Execution
	for _, e := range m.state.execs {
		if e.RunID == runID {
			out = append(out, copyExecution(e))
		}
	}
	slices.SortFunc(out, func(a, b execution.Execution) int { return a.Attempt - b.Attempt })
	return out, nil
}

// ListUnendedExecutionsUnscoped implements store.Store.
func (m *Store) ListUnendedExecutionsUnscoped(_ context.Context) ([]execution.Execution, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []execution.Execution
	for _, e := range m.state.execs {
		if e.EndedAt == nil {
			out = append(out, copyExecution(e))
		}
	}
	slices.SortFunc(out, func(a, b execution.Execution) int {
		if c := a.DispatchedAt.Compare(b.DispatchedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

// GetApprovalRequest implements store.Store.
func (m *Store) GetApprovalRequest(_ context.Context, id, accountID string) (approval.Request, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.state.approvals[id]
	if !ok || !m.ownedExecution(r.ExecutionID, accountID) {
		return approval.Request{}, store.ErrNotFound
	}
	return copyApproval(r), nil
}

// ListApprovalRequests implements store.Store.
func (m *Store) ListApprovalRequests(_ context.Context, executionID, accountID string) ([]approval.Request, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.ownedExecution(executionID, accountID) {
		return nil, nil
	}
	var out []approval.Request
	for _, r := range m.state.approvals {
		if r.ExecutionID == executionID {
			out = append(out, copyApproval(r))
		}
	}
	slices.SortFunc(out, func(a, b approval.Request) int {
		if c := a.AskedAt.Compare(b.AskedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

// ListPendingApprovalRequests implements store.Store.
func (m *Store) ListPendingApprovalRequests(_ context.Context, accountID string, now time.Time, limit int) ([]store.PendingApproval, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if accountID == "" || limit < 1 {
		return nil, nil
	}
	var out []store.PendingApproval
	for _, r := range m.state.approvals {
		e, ok := m.state.execs[r.ExecutionID]
		if !ok || e.EndedAt != nil || !r.Pending() || !r.ExpiresAt.After(pgTime(now)) || !m.ownedRun(e.RunID, accountID) {
			continue
		}
		run := m.state.runs[e.RunID]
		out = append(out, store.PendingApproval{Request: copyApproval(r), RunID: run.ID, RunTask: run.Task})
	}
	slices.SortFunc(out, func(a, b store.PendingApproval) int {
		if c := a.Request.AskedAt.Compare(b.Request.AskedAt); c != 0 {
			return c
		}
		return strings.Compare(a.Request.ID, b.Request.ID)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// ListExecutionEvents implements store.Store.
func (m *Store) ListExecutionEvents(_ context.Context, executionID, accountID string) ([]events.Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.ownedExecution(executionID, accountID) {
		return nil, nil
	}
	var out []events.Event
	for _, e := range m.state.events {
		if e.SubjectKind == events.SubjectExecution && e.SubjectID == executionID {
			out = append(out, e)
		}
	}
	return out, nil
}

func (t *tx) InsertAgentRun(_ context.Context, r execution.AgentRun) error {
	if _, ok := t.state.workers[r.WorkerID]; !ok {
		return fmt.Errorf("insert agent run %s: worker %s: %w", r.ID, r.WorkerID, store.ErrNotFound)
	}
	if t.state.owners[r.WorkerID] != r.AccountID {
		return fmt.Errorf("insert agent run %s: worker %s: %w", r.ID, r.WorkerID, store.ErrForbidden)
	}
	if _, ok := t.state.runs[r.ID]; ok {
		return fmt.Errorf("insert agent run %s: %w", r.ID, store.ErrConflict)
	}
	t.state.runs[r.ID] = normalRun(r)
	return nil
}

func (t *tx) GetAgentRunForUpdate(_ context.Context, id string) (execution.AgentRun, error) {
	r, ok := t.state.runs[id]
	if !ok {
		return execution.AgentRun{}, store.ErrNotFound
	}
	return r, nil
}

func (t *tx) UpdateAgentRun(_ context.Context, r execution.AgentRun) error {
	stored, ok := t.state.runs[r.ID]
	if !ok {
		return fmt.Errorf("update agent run %s: %w", r.ID, store.ErrNotFound)
	}
	stored.State, stored.CancelRequestedAt, stored.EndedAt = r.State, r.CancelRequestedAt, r.EndedAt
	stored.Outcome, stored.StopReason = r.Outcome, r.StopReason
	t.state.runs[r.ID] = normalRun(stored)
	return nil
}

func (t *tx) InsertExecution(_ context.Context, e execution.Execution) error {
	if e.Isolation == "" {
		return fmt.Errorf("insert execution %s: %w: no isolation", e.ID, execution.ErrInvalidExecution)
	}
	if _, ok := t.state.runs[e.RunID]; !ok {
		return fmt.Errorf("insert execution %s: unknown run %s", e.ID, e.RunID)
	}
	if _, ok := t.state.workers[e.WorkerID]; !ok {
		return fmt.Errorf("insert execution %s: unknown worker %s", e.ID, e.WorkerID)
	}
	if _, ok := t.state.execs[e.ID]; ok {
		return fmt.Errorf("insert execution %s: %w", e.ID, store.ErrConflict)
	}
	for _, other := range t.state.execs {
		if other.RunID == e.RunID && other.Attempt == e.Attempt {
			return fmt.Errorf("insert execution %s: attempt %d of %s: %w", e.ID, e.Attempt, e.RunID, store.ErrConflict)
		}
	}
	t.state.execs[e.ID] = normalExecution(e)
	return nil
}

// GetExecutionForUpdate implements store.Tx. InTx runs one transaction at
// a time, so the row needs no lock of its own.
func (t *tx) GetExecutionForUpdate(_ context.Context, id string) (execution.Execution, error) {
	return t.lockExecution(id)
}

func (t *tx) lockExecution(id string) (execution.Execution, error) {
	e, ok := t.state.execs[id]
	if !ok {
		return execution.Execution{}, store.ErrNotFound
	}
	return copyExecution(e), nil
}

// checkConnection refuses a report that did not come on the worker's open
// session, as store/postgres does.
func (t *tx) checkConnection(executionID string, rep store.Reporter) error {
	if s, ok := t.state.sessions[rep.SessionID]; !ok || s.WorkerID != rep.WorkerID || !s.Open() {
		return fmt.Errorf("%w: execution %s: session %s is not worker %s's open connection",
			execution.ErrReportRefused, executionID, rep.SessionID, rep.WorkerID)
	}
	return nil
}

func (t *tx) ReportExecution(_ context.Context, id string, rep store.Reporter, r execution.Report, at time.Time) (execution.Execution, error) {
	// The session before the execution, as store/postgres locks them.
	if err := t.checkConnection(id, rep); err != nil {
		return execution.Execution{}, err
	}
	e, err := t.lockExecution(id)
	if err != nil {
		return e, err
	}
	next, err := e.Apply(rep.WorkerID, rep.InstanceID, r, at)
	if err != nil {
		return e, err
	}
	t.state.execs[id] = normalExecution(next)
	return copyExecution(t.state.execs[id]), nil
}

func (t *tx) MarkExecutionLost(_ context.Context, id string, at time.Time) (execution.Execution, error) {
	e, err := t.lockExecution(id)
	if err != nil {
		return e, err
	}
	next, err := e.MarkLost(at)
	if err != nil {
		return e, err
	}
	t.state.execs[id] = normalExecution(next)
	return copyExecution(t.state.execs[id]), nil
}

func (t *tx) AppendExecutionEvents(_ context.Context, id string, rep store.Reporter, evts ...store.ExecutionEvent) (store.EventIngest, error) {
	if err := t.checkConnection(id, rep); err != nil {
		return store.EventIngest{}, err
	}
	e, err := t.lockExecution(id)
	if err != nil {
		return store.EventIngest{}, err
	}
	if err := e.CheckEventSender(rep.WorkerID, rep.InstanceID); err != nil {
		return store.EventIngest{}, err
	}
	stored := func(seq uint64) (events.Event, bool, error) {
		for _, ev := range t.state.events {
			if ev.SubjectKind == events.SubjectExecution && ev.SubjectID == id && ev.SubjectSeq == seq {
				return ev, true, nil
			}
		}
		return events.Event{}, false, nil
	}
	insert := func(ev events.Event) error {
		if _, ok, _ := stored(ev.SubjectSeq); ok {
			return fmt.Errorf("append event %s: seq %d of %s: %w", ev.ID, ev.SubjectSeq, id, store.ErrConflict)
		}
		ev.OccurredAt = pgTime(ev.OccurredAt)
		t.state.events = append(t.state.events, ev)
		return nil
	}
	next, res, err := store.IngestExecutionEvents(e, evts, stored, insert)
	if err != nil {
		return store.EventIngest{}, err
	}
	t.state.execs[id] = normalExecution(next)
	return res, nil
}

// fencedExecution applies the event fence to a write its worker caused
// that is not a state report.
func (t *tx) fencedExecution(id string, rep store.Reporter) error {
	if err := t.checkConnection(id, rep); err != nil {
		return err
	}
	e, err := t.lockExecution(id)
	if err != nil {
		return fmt.Errorf("execution %s: %w", id, err)
	}
	return e.CheckEventSender(rep.WorkerID, rep.InstanceID)
}

func (t *tx) InsertApprovalRequest(_ context.Context, rep store.Reporter, r approval.Request) error {
	if !r.Pending() || r.DecidedBy != (approval.Decider{}) || r.DecidedAt != nil {
		return fmt.Errorf("%w: %s is stored as asked; an answer is recorded by deciding it", approval.ErrInvalidRequest, r.ID)
	}
	if err := t.fencedExecution(r.ExecutionID, rep); err != nil {
		return err
	}
	if _, ok := t.state.approvals[r.ID]; ok {
		return fmt.Errorf("insert approval request %s: %w", r.ID, store.ErrConflict)
	}
	t.state.approvals[r.ID] = normalApproval(r)
	return nil
}

func (t *tx) DecideApprovalRequest(_ context.Context, rep store.Reporter, id string, o approval.Outcome, by approval.Decider, at time.Time) (approval.Request, error) {
	r, ok := t.state.approvals[id]
	if !ok {
		return approval.Request{}, fmt.Errorf("decide approval request %s: %w", id, store.ErrNotFound)
	}
	if err := t.fencedExecution(r.ExecutionID, rep); err != nil {
		return approval.Request{}, err
	}
	owner := t.state.runs[t.state.execs[r.ExecutionID].RunID].AccountID
	if by.Kind == approval.DecidedByAccount && by.AccountID != owner {
		return r, fmt.Errorf("decide approval request %s: account %s did not create its run: %w", id, by.AccountID, store.ErrForbidden)
	}
	next, err := r.Decide(o, by, at)
	if err != nil {
		return r, err
	}
	t.state.approvals[id] = normalApproval(next)
	return copyApproval(t.state.approvals[id]), nil
}

func (t *tx) ListSubjectEvents(_ context.Context, kind events.SubjectKind, subjectID string) ([]events.Event, error) {
	var out []events.Event
	for _, e := range t.state.events {
		if e.SubjectKind == kind && e.SubjectID == subjectID {
			out = append(out, e)
		}
	}
	return out, nil
}

func (t *tx) CloseApprovalRequests(_ context.Context, executionID string, at time.Time) ([]approval.Request, error) {
	if _, err := t.lockExecution(executionID); err != nil {
		return nil, fmt.Errorf("close approval requests of %s: %w", executionID, err)
	}
	var closed []approval.Request
	for id, r := range t.state.approvals {
		if r.ExecutionID != executionID || !r.Pending() {
			continue
		}
		next, err := r.Decide(approval.OutcomeCancelled, approval.Decider{}, at)
		if err != nil {
			return nil, err
		}
		t.state.approvals[id] = normalApproval(next)
		closed = append(closed, copyApproval(t.state.approvals[id]))
	}
	slices.SortFunc(closed, func(a, b approval.Request) int {
		if c := a.AskedAt.Compare(b.AskedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return closed, nil
}

func normalRun(r execution.AgentRun) execution.AgentRun {
	r.CreatedAt = pgTime(r.CreatedAt)
	r.CancelRequestedAt, r.EndedAt = pgTimePtr(r.CancelRequestedAt), pgTimePtr(r.EndedAt)
	return r
}

func normalExecution(e execution.Execution) execution.Execution {
	e.DispatchedAt = pgTime(e.DispatchedAt)
	e.AcceptedAt, e.EndedAt = pgTimePtr(e.AcceptedAt), pgTimePtr(e.EndedAt)
	return copyExecution(e)
}

func copyExecution(e execution.Execution) execution.Execution {
	if len(e.LeftoverPIDs) == 0 {
		e.LeftoverPIDs = nil
	} else {
		e.LeftoverPIDs = slices.Clone(e.LeftoverPIDs)
	}
	if e.Diff != nil {
		d := *e.Diff
		e.Diff = &d
	}
	return e
}

func normalApproval(r approval.Request) approval.Request {
	r.AskedAt, r.ExpiresAt, r.DecidedAt = pgTime(r.AskedAt), pgTime(r.ExpiresAt), pgTimePtr(r.DecidedAt)
	return copyApproval(r)
}

func copyApproval(r approval.Request) approval.Request {
	if len(r.Call.Paths) == 0 {
		r.Call.Paths = nil
	} else {
		r.Call.Paths = slices.Clone(r.Call.Paths)
	}
	return r
}
