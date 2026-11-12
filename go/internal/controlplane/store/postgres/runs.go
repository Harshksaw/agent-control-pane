package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
)

// Supervised runs (proposed). Tables are in migrations/00004.

const runCols = `id, account_id, worker_id, agent_type, repo_path, base_ref, task,
	wall_clock_ms, token_limit, policy, state, created_at, cancel_requested_at, ended_at, outcome, stop_reason`

// GetAgentRun implements store.Store.
func (s *Store) GetAgentRun(ctx context.Context, id, accountID string) (execution.AgentRun, error) {
	return one(scanRun, "get agent run")(s.pool.Query(ctx, `SELECT `+runCols+` FROM agent_runs
		WHERE id = $1 AND account_id = $2`, id, accountID))
}

// GetAgentRunUnscoped implements store.Store.
func (s *Store) GetAgentRunUnscoped(ctx context.Context, id string) (execution.AgentRun, error) {
	return one(scanRun, "get agent run")(s.pool.Query(ctx, `SELECT `+runCols+` FROM agent_runs WHERE id = $1`, id))
}

// ListAgentRuns implements store.Store.
func (s *Store) ListAgentRuns(ctx context.Context, accountID string) ([]execution.AgentRun, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+runCols+` FROM agent_runs
		WHERE account_id = $1 ORDER BY created_at DESC, id DESC`, accountID)
	if err != nil {
		return nil, fmt.Errorf("list agent runs: %w", err)
	}
	return pgx.CollectRows(rows, scanRun)
}

const execCols = `id, run_id, attempt, worker_id, coalesce(instance_id, ''), coalesce(recovering_instance_id, ''),
	state, last_contiguous_seq, worktree_path, branch, dispatched_at, accepted_at, ended_at,
	coalesce(outcome, ''), coalesce(stop_reason, ''), coalesce(termination, ''), leftover_pids,
	input_tokens, output_tokens, diff_summary, received_late, integrity_errors, coalesce(isolation, '')`

// ownedRun limits a query on executions to accountID's runs. An empty
// accountID matches no run.
const ownedRun = `EXISTS (SELECT 1 FROM agent_runs r WHERE r.id = executions.run_id AND r.account_id = $2)`

// ownedExecution limits a query on approval_requests to accountID's runs.
const ownedExecution = `EXISTS (SELECT 1 FROM executions e JOIN agent_runs r ON r.id = e.run_id
	WHERE e.id = approval_requests.execution_id AND r.account_id = $2)`

// GetExecution implements store.Store.
func (s *Store) GetExecution(ctx context.Context, id, accountID string) (execution.Execution, error) {
	return one(scanExecution, "get execution")(s.pool.Query(ctx, `SELECT `+execCols+` FROM executions
		WHERE id = $1 AND `+ownedRun, id, accountID))
}

// GetExecutionUnscoped implements store.Store.
func (s *Store) GetExecutionUnscoped(ctx context.Context, id string) (execution.Execution, error) {
	return one(scanExecution, "get execution")(s.pool.Query(ctx, `SELECT `+execCols+` FROM executions WHERE id = $1`, id))
}

// ListExecutions implements store.Store.
func (s *Store) ListExecutions(ctx context.Context, runID, accountID string) ([]execution.Execution, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+execCols+` FROM executions
		WHERE run_id = $1 AND `+ownedRun+` ORDER BY attempt`, runID, accountID)
	if err != nil {
		return nil, fmt.Errorf("list executions: %w", err)
	}
	return pgx.CollectRows(rows, scanExecution)
}

// ListUnendedExecutionsUnscoped implements store.Store.
func (s *Store) ListUnendedExecutionsUnscoped(ctx context.Context) ([]execution.Execution, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+execCols+` FROM executions
		WHERE ended_at IS NULL ORDER BY dispatched_at, id`)
	if err != nil {
		return nil, fmt.Errorf("list unended executions: %w", err)
	}
	return pgx.CollectRows(rows, scanExecution)
}

const approvalCols = `id, execution_id, tool_title, tool_kind, paths, asked_at, expires_at,
	coalesce(outcome, ''), coalesce(decided_by, ''), coalesce(decided_by_account_id, ''), decided_at`

// GetApprovalRequest implements store.Store.
func (s *Store) GetApprovalRequest(ctx context.Context, id, accountID string) (approval.Request, error) {
	return one(scanApproval, "get approval request")(s.pool.Query(ctx, `SELECT `+approvalCols+` FROM approval_requests
		WHERE id = $1 AND `+ownedExecution, id, accountID))
}

// ListApprovalRequests implements store.Store.
func (s *Store) ListApprovalRequests(ctx context.Context, executionID, accountID string) ([]approval.Request, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+approvalCols+` FROM approval_requests
		WHERE execution_id = $1 AND `+ownedExecution+` ORDER BY asked_at, id`, executionID, accountID)
	if err != nil {
		return nil, fmt.Errorf("list approval requests: %w", err)
	}
	return pgx.CollectRows(rows, scanApproval)
}

// pendingCols are approvalCols of approval_requests a, then the run's id
// and task.
const pendingCols = `a.id, a.execution_id, a.tool_title, a.tool_kind, a.paths, a.asked_at, a.expires_at,
	coalesce(a.outcome, ''), coalesce(a.decided_by, ''), coalesce(a.decided_by_account_id, ''), a.decided_at,
	r.id, r.task`

// ListPendingApprovalRequests implements store.Store.
func (s *Store) ListPendingApprovalRequests(ctx context.Context, accountID string, now time.Time, limit int) ([]store.PendingApproval, error) {
	if accountID == "" || limit < 1 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT `+pendingCols+` FROM approval_requests a
		JOIN executions e ON e.id = a.execution_id
		JOIN agent_runs r ON r.id = e.run_id
		WHERE r.account_id = $1 AND a.outcome IS NULL AND a.expires_at > $2 AND e.ended_at IS NULL
		ORDER BY a.asked_at, a.id LIMIT $3`, accountID, now, limit)
	if err != nil {
		return nil, fmt.Errorf("list pending approval requests: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (store.PendingApproval, error) {
		var p store.PendingApproval
		var err error
		p.Request, err = scanApprovalWith(row, &p.RunID, &p.RunTask)
		return p, err
	})
}

// ListExecutionEvents implements store.Store.
func (s *Store) ListExecutionEvents(ctx context.Context, executionID, accountID string) ([]events.Event, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+eventCols+` FROM events
		WHERE subject_kind = $3 AND subject_id = $1 AND EXISTS (SELECT 1 FROM executions e
			JOIN agent_runs r ON r.id = e.run_id WHERE e.id = events.subject_id AND r.account_id = $2)
		ORDER BY seq`, executionID, accountID, string(events.SubjectExecution))
	if err != nil {
		return nil, fmt.Errorf("list execution events: %w", err)
	}
	return pgx.CollectRows(rows, scanEvent)
}

func (t *tx) InsertAgentRun(ctx context.Context, r execution.AgentRun) error {
	// FOR SHARE keeps the owner fixed until the run is stored.
	var owner *string
	err := t.QueryRow(ctx, `SELECT account_id FROM workers WHERE id = $1 FOR SHARE`, r.WorkerID).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("insert agent run %s: worker %s: %w", r.ID, r.WorkerID, store.ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("insert agent run %s: %w", r.ID, err)
	}
	if owner == nil || *owner != r.AccountID {
		return fmt.Errorf("insert agent run %s: worker %s: %w", r.ID, r.WorkerID, store.ErrForbidden)
	}
	_, err = t.Exec(ctx, `
		INSERT INTO agent_runs (`+runCols+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULLIF($9, 0), $10, $11, $12, $13, $14, NULLIF($15, ''), NULLIF($16, ''))`,
		r.ID, r.AccountID, r.WorkerID, r.AgentType, r.Workspace.RepoPath, r.Workspace.BaseRef, r.Task,
		r.Limits.WallClock.Milliseconds(), r.Limits.TokenLimit, string(r.Limits.Policy), string(r.State),
		r.CreatedAt, r.CancelRequestedAt, r.EndedAt, string(r.Outcome), string(r.StopReason))
	return insertErr("insert agent run", err)
}

func (t *tx) GetAgentRunForUpdate(ctx context.Context, id string) (execution.AgentRun, error) {
	return one(scanRun, "get agent run for update")(t.Query(ctx, `SELECT `+runCols+` FROM agent_runs WHERE id = $1 FOR UPDATE`, id))
}

func (t *tx) UpdateAgentRun(ctx context.Context, r execution.AgentRun) error {
	return updateOne("update agent run", r.ID)(t.Exec(ctx, `
		UPDATE agent_runs SET state = $2, cancel_requested_at = $3, ended_at = $4,
			outcome = NULLIF($5, ''), stop_reason = NULLIF($6, '')
		WHERE id = $1`,
		r.ID, string(r.State), r.CancelRequestedAt, r.EndedAt, string(r.Outcome), string(r.StopReason)))
}

func (t *tx) InsertExecution(ctx context.Context, e execution.Execution) error {
	if e.Isolation == "" {
		return fmt.Errorf("insert execution %s: %w: no isolation", e.ID, execution.ErrInvalidExecution)
	}
	diff, err := diffJSON(e.Diff)
	if err != nil {
		return err
	}
	_, err = t.Exec(ctx, `
		INSERT INTO executions (id, run_id, attempt, worker_id, instance_id, recovering_instance_id,
			state, last_contiguous_seq, worktree_path, branch, dispatched_at, accepted_at, ended_at,
			outcome, stop_reason, termination, leftover_pids, input_tokens, output_tokens, diff_summary,
			received_late, integrity_errors, isolation)
		VALUES ($1, $2, $3, $4, NULLIF($5, ''), NULLIF($6, ''), $7, $8, $9, $10, $11, $12, $13,
			NULLIF($14, ''), NULLIF($15, ''), NULLIF($16, ''), $17, $18, $19, $20, $21, $22, $23)`,
		e.ID, e.RunID, e.Attempt, e.WorkerID, e.InstanceID, e.RecoveringInstanceID,
		string(e.State), int64(e.LastContiguousSeq), e.WorktreePath, e.Branch, e.DispatchedAt, e.AcceptedAt, e.EndedAt,
		string(e.Outcome), string(e.StopReason), string(e.Termination), pids(e.LeftoverPIDs),
		e.Usage.InputTokens, e.Usage.OutputTokens, diff, e.ReceivedLate, e.IntegrityErrors, string(e.Isolation))
	return insertErr("insert execution", err)
}

// writeExecution stores every field a transition can change.
func (t *tx) writeExecution(ctx context.Context, e execution.Execution) error {
	diff, err := diffJSON(e.Diff)
	if err != nil {
		return err
	}
	return updateOne("update execution", e.ID)(t.Exec(ctx, `
		UPDATE executions SET instance_id = NULLIF($2, ''), recovering_instance_id = NULLIF($3, ''),
			state = $4, last_contiguous_seq = $5, worktree_path = $6, branch = $7, accepted_at = $8,
			ended_at = $9, outcome = NULLIF($10, ''), stop_reason = NULLIF($11, ''),
			termination = NULLIF($12, ''), leftover_pids = $13, input_tokens = $14, output_tokens = $15,
			diff_summary = $16, received_late = $17, integrity_errors = $18
		WHERE id = $1`,
		e.ID, e.InstanceID, e.RecoveringInstanceID, string(e.State), int64(e.LastContiguousSeq),
		e.WorktreePath, e.Branch, e.AcceptedAt, e.EndedAt, string(e.Outcome), string(e.StopReason),
		string(e.Termination), pids(e.LeftoverPIDs), e.Usage.InputTokens, e.Usage.OutputTokens, diff,
		e.ReceivedLate, e.IntegrityErrors))
}

// GetExecutionForUpdate implements store.Tx.
func (t *tx) GetExecutionForUpdate(ctx context.Context, id string) (execution.Execution, error) {
	return t.lockExecution(ctx, id)
}

func (t *tx) lockExecution(ctx context.Context, id string) (execution.Execution, error) {
	return one(scanExecution, "lock execution")(t.Query(ctx, `SELECT `+execCols+` FROM executions WHERE id = $1 FOR UPDATE`, id))
}

// checkConnection refuses a report that did not come on the worker's open
// session: a superseded connection's messages are never applied. FOR SHARE
// holds off a newer hello ending the session until this transaction ends.
func (t *tx) checkConnection(ctx context.Context, executionID string, rep store.Reporter) error {
	var found int
	err := t.QueryRow(ctx, `SELECT 1 FROM worker_sessions
		WHERE id = $1 AND worker_id = $2 AND ended_at IS NULL FOR SHARE`, rep.SessionID, rep.WorkerID).Scan(&found)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: execution %s: session %s is not worker %s's open connection",
			execution.ErrReportRefused, executionID, rep.SessionID, rep.WorkerID)
	}
	if err != nil {
		return fmt.Errorf("check connection: %w", err)
	}
	return nil
}

func (t *tx) ReportExecution(ctx context.Context, id string, rep store.Reporter, r execution.Report, at time.Time) (execution.Execution, error) {
	// The session before the execution (lock order, store.Tx).
	if err := t.checkConnection(ctx, id, rep); err != nil {
		return execution.Execution{}, err
	}
	e, err := t.lockExecution(ctx, id)
	if err != nil {
		return e, err
	}
	next, err := e.Apply(rep.WorkerID, rep.InstanceID, r, at)
	if err != nil {
		return e, err
	}
	if err := t.writeExecution(ctx, next); err != nil {
		return e, err
	}
	return t.lockExecution(ctx, id) // as stored
}

func (t *tx) MarkExecutionLost(ctx context.Context, id string, at time.Time) (execution.Execution, error) {
	e, err := t.lockExecution(ctx, id)
	if err != nil {
		return e, err
	}
	next, err := e.MarkLost(at)
	if err != nil {
		return e, err
	}
	if err := t.writeExecution(ctx, next); err != nil {
		return e, err
	}
	return t.lockExecution(ctx, id)
}

func (t *tx) AppendExecutionEvents(ctx context.Context, id string, rep store.Reporter, evts ...store.ExecutionEvent) (store.EventIngest, error) {
	if err := t.checkConnection(ctx, id, rep); err != nil {
		return store.EventIngest{}, err
	}
	e, err := t.lockExecution(ctx, id)
	if err != nil {
		return store.EventIngest{}, err
	}
	if err := e.CheckEventSender(rep.WorkerID, rep.InstanceID); err != nil {
		return store.EventIngest{}, err
	}
	stored := func(seq uint64) (events.Event, bool, error) {
		rows, err := t.Query(ctx, `SELECT `+eventCols+` FROM events
			WHERE subject_kind = $1 AND subject_id = $2 AND subject_seq = $3`,
			string(events.SubjectExecution), id, int64(seq))
		if err != nil {
			return events.Event{}, false, fmt.Errorf("find event %d of %s: %w", seq, id, err)
		}
		ev, err := pgx.CollectExactlyOneRow(rows, scanEvent)
		if errors.Is(err, pgx.ErrNoRows) {
			return events.Event{}, false, nil
		}
		return ev, err == nil, err
	}
	next, res, err := store.IngestExecutionEvents(e, evts, stored, func(ev events.Event) error { return t.insertEvent(ctx, ev) })
	if err != nil {
		return store.EventIngest{}, err
	}
	if err := t.writeExecution(ctx, next); err != nil {
		return store.EventIngest{}, err
	}
	return res, nil
}

// fencedExecution locks an execution for a write its worker caused that is
// not a state report, and applies the event fence to it.
func (t *tx) fencedExecution(ctx context.Context, id string, rep store.Reporter) error {
	if err := t.checkConnection(ctx, id, rep); err != nil {
		return err
	}
	e, err := t.lockExecution(ctx, id)
	if err != nil {
		return err
	}
	return e.CheckEventSender(rep.WorkerID, rep.InstanceID)
}

func (t *tx) InsertApprovalRequest(ctx context.Context, rep store.Reporter, r approval.Request) error {
	if !r.Pending() || r.DecidedBy != (approval.Decider{}) || r.DecidedAt != nil {
		return fmt.Errorf("%w: %s is stored as asked; an answer is recorded by deciding it", approval.ErrInvalidRequest, r.ID)
	}
	if err := t.fencedExecution(ctx, r.ExecutionID, rep); err != nil {
		return err
	}
	// The answer columns are left null: a request is always stored pending.
	// A repeat does nothing rather than fail, so it does not abort the
	// transaction it is part of (an event's).
	tag, err := t.Exec(ctx, `
		INSERT INTO approval_requests (id, execution_id, tool_title, tool_kind, paths, asked_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (id) DO NOTHING`,
		r.ID, r.ExecutionID, r.Call.Title, string(r.Call.Kind), texts(r.Call.Paths), r.AskedAt, r.ExpiresAt)
	if err != nil {
		return insertErr("insert approval request", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("insert approval request %s: %w", r.ID, store.ErrConflict)
	}
	return nil
}

func (t *tx) DecideApprovalRequest(ctx context.Context, rep store.Reporter, id string, o approval.Outcome, by approval.Decider, at time.Time) (approval.Request, error) {
	// The execution is locked before the request (lock order, store.Tx).
	// A request never moves to another execution, so reading which one it
	// belongs to needs no lock.
	var executionID, owner string
	err := t.QueryRow(ctx, `SELECT a.execution_id, r.account_id FROM approval_requests a
		JOIN executions e ON e.id = a.execution_id JOIN agent_runs r ON r.id = e.run_id
		WHERE a.id = $1`, id).Scan(&executionID, &owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return approval.Request{}, fmt.Errorf("decide approval request %s: %w", id, store.ErrNotFound)
	}
	if err != nil {
		return approval.Request{}, fmt.Errorf("decide approval request %s: %w", id, err)
	}
	if err := t.fencedExecution(ctx, executionID, rep); err != nil {
		return approval.Request{}, err
	}
	r, err := one(scanApproval, "get approval request")(t.Query(ctx, `SELECT `+approvalCols+` FROM approval_requests WHERE id = $1 FOR UPDATE`, id))
	if err != nil {
		return r, err
	}
	if by.Kind == approval.DecidedByAccount && by.AccountID != owner {
		return r, fmt.Errorf("decide approval request %s: account %s did not create its run: %w", id, by.AccountID, store.ErrForbidden)
	}
	next, err := r.Decide(o, by, at)
	if err != nil {
		return r, err
	}
	// The statement itself refuses an answer to a request already answered,
	// or one naming an account other than the run's.
	tag, err := t.Exec(ctx, `
		UPDATE approval_requests a SET outcome = $2, decided_by = NULLIF($3, ''),
			decided_by_account_id = NULLIF($4, ''), decided_at = $5
		FROM executions e JOIN agent_runs r ON r.id = e.run_id
		WHERE a.id = $1 AND e.id = a.execution_id AND a.outcome IS NULL
			AND ($4 = '' OR r.account_id = $4)`,
		id, string(next.Outcome), string(next.DecidedBy.Kind), next.DecidedBy.AccountID, next.DecidedAt)
	if err != nil {
		return r, fmt.Errorf("decide approval request %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		// Only the statement's own guards get here; the request was locked
		// pending and the account checked above.
		return r, fmt.Errorf("%w: %s: no pending request matched the update", approval.ErrAlreadyDecided, id)
	}
	return one(scanApproval, "get approval request")(t.Query(ctx, `SELECT `+approvalCols+` FROM approval_requests WHERE id = $1`, id))
}

func (t *tx) ListSubjectEvents(ctx context.Context, kind events.SubjectKind, subjectID string) ([]events.Event, error) {
	rows, err := t.Query(ctx, `
		SELECT `+eventCols+` FROM events WHERE subject_kind = $1 AND subject_id = $2 ORDER BY seq`, kind, subjectID)
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}
	return pgx.CollectRows(rows, scanEvent)
}

func (t *tx) CloseApprovalRequests(ctx context.Context, executionID string, at time.Time) ([]approval.Request, error) {
	// The execution before its requests (lock order, store.Tx).
	if _, err := t.lockExecution(ctx, executionID); err != nil {
		return nil, fmt.Errorf("close approval requests of %s: %w", executionID, err)
	}
	rows, err := t.Query(ctx, `UPDATE approval_requests SET outcome = $2, decided_at = $3
		WHERE execution_id = $1 AND outcome IS NULL
		RETURNING `+approvalCols, executionID, string(approval.OutcomeCancelled), at)
	if err != nil {
		return nil, fmt.Errorf("close approval requests of %s: %w", executionID, err)
	}
	closed, err := pgx.CollectRows(rows, scanApproval)
	if err != nil {
		return nil, fmt.Errorf("close approval requests of %s: %w", executionID, err)
	}
	slices.SortFunc(closed, func(a, b approval.Request) int {
		if c := a.AskedAt.Compare(b.AskedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return closed, nil
}

func scanRun(row pgx.CollectableRow) (execution.AgentRun, error) {
	var (
		r               execution.AgentRun
		wallMS          int64
		tokens          *int64
		policy, state   string
		outcome, reason *string
	)
	err := row.Scan(&r.ID, &r.AccountID, &r.WorkerID, &r.AgentType, &r.Workspace.RepoPath, &r.Workspace.BaseRef,
		&r.Task, &wallMS, &tokens, &policy, &state, &r.CreatedAt, &r.CancelRequestedAt, &r.EndedAt, &outcome, &reason)
	if err != nil {
		return r, err
	}
	r.Limits.WallClock = time.Duration(wallMS) * time.Millisecond
	if tokens != nil {
		r.Limits.TokenLimit = *tokens
	}
	r.Limits.Policy, r.State = approval.PolicyName(policy), execution.RunState(state)
	if outcome != nil {
		r.Outcome, r.StopReason = execution.Outcome(*outcome), execution.StopReason(*reason)
	}
	r.CreatedAt, r.CancelRequestedAt, r.EndedAt = r.CreatedAt.UTC(), utcPtr(r.CancelRequestedAt), utcPtr(r.EndedAt)
	return r, nil
}

func scanExecution(row pgx.CollectableRow) (execution.Execution, error) {
	var (
		e                            execution.Execution
		state, outcome, reason, term string
		isolation                    string
		seq                          int64
		leftover                     []int32
		diff                         []byte
	)
	err := row.Scan(&e.ID, &e.RunID, &e.Attempt, &e.WorkerID, &e.InstanceID, &e.RecoveringInstanceID,
		&state, &seq, &e.WorktreePath, &e.Branch, &e.DispatchedAt, &e.AcceptedAt, &e.EndedAt,
		&outcome, &reason, &term, &leftover, &e.Usage.InputTokens, &e.Usage.OutputTokens, &diff,
		&e.ReceivedLate, &e.IntegrityErrors, &isolation)
	if err != nil {
		return e, err
	}
	e.Isolation = execution.Isolation(isolation)
	e.State, e.LastContiguousSeq = execution.State(state), uint64(seq)
	e.Outcome, e.StopReason, e.Termination = execution.Outcome(outcome), execution.StopReason(reason), execution.Termination(term)
	for _, p := range leftover {
		e.LeftoverPIDs = append(e.LeftoverPIDs, int(p))
	}
	if diff != nil {
		var d diffSummaryJSON
		if err := json.Unmarshal(diff, &d); err != nil {
			return e, fmt.Errorf("decode diff summary of %s: %w", e.ID, err)
		}
		ds := execution.DiffSummary(d)
		e.Diff = &ds
	}
	e.DispatchedAt, e.AcceptedAt, e.EndedAt = e.DispatchedAt.UTC(), utcPtr(e.AcceptedAt), utcPtr(e.EndedAt)
	return e, nil
}

func scanApproval(row pgx.CollectableRow) (approval.Request, error) {
	return scanApprovalWith(row)
}

// scanApprovalWith scans approvalCols, then the row's further columns
// into more.
func scanApprovalWith(row pgx.CollectableRow, more ...any) (approval.Request, error) {
	var (
		r                 approval.Request
		kind, outcome, by string
		paths             []string
	)
	err := row.Scan(append([]any{&r.ID, &r.ExecutionID, &r.Call.Title, &kind, &paths, &r.AskedAt, &r.ExpiresAt,
		&outcome, &by, &r.DecidedBy.AccountID, &r.DecidedAt}, more...)...)
	if err != nil {
		return r, err
	}
	r.Call.Kind, r.Outcome, r.DecidedBy.Kind = approval.ToolKind(kind), approval.Outcome(outcome), approval.DeciderKind(by)
	if len(paths) > 0 {
		r.Call.Paths = paths
	}
	r.AskedAt, r.ExpiresAt, r.DecidedAt = r.AskedAt.UTC(), r.ExpiresAt.UTC(), utcPtr(r.DecidedAt)
	return r, nil
}

// diffSummaryJSON is the storage shape of execution.DiffSummary, kept here
// so the domain type carries no persistence concerns.
type diffSummaryJSON struct {
	BaseCommit        string                  `json:"base_commit"`
	HeadCommit        string                  `json:"head_commit"`
	FilesChanged      int                     `json:"files_changed"`
	LinesAdded        int                     `json:"lines_added"`
	LinesDeleted      int                     `json:"lines_deleted"`
	Bytes             int64                   `json:"bytes"`
	SHA256            string                  `json:"sha256"`
	Omitted           []execution.OmittedFile `json:"omitted,omitempty"`
	OmittedIncomplete bool                    `json:"omitted_incomplete,omitempty"`
}

func diffJSON(d *execution.DiffSummary) ([]byte, error) {
	if d == nil {
		return nil, nil
	}
	if len(d.Omitted) > 32 {
		// A repository that lists more cannot happen (the worker sends at
		// most 16); refuse rather than grow a summary row without bound.
		return nil, fmt.Errorf("a diff summary cannot list %d omitted files", len(d.Omitted))
	}
	b, err := json.Marshal(diffSummaryJSON(*d))
	if err != nil {
		return nil, fmt.Errorf("encode diff summary: %w", err)
	}
	return b, nil
}

// pids and texts never send NULL for an empty list: the columns are NOT NULL.
func pids(p []int) []int32 {
	out := make([]int32, len(p))
	for i, v := range p {
		out[i] = int32(v)
	}
	return out
}

func texts(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
