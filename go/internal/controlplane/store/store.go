// Package store defines the control plane's persistence boundary.
//
// Control-plane modules (workers, and later objectives, leases, ...) express
// their writes as operations on a Tx, so that a state change and the ledger
// event describing it commit atomically. Implementations live in
// store/postgres (production) and store/memory (tests); both must pass the
// shared contract suite in store/storetest.
//
// Only the control plane holds a Store. Workers and the context engine never
// write to PostgreSQL (Invariant 6, ADR 0002).
package store

import (
	"context"
	"errors"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
)

// ErrNotFound is returned when a requested entity does not exist.
var ErrNotFound = errors.New("not found")

// ErrConflict is returned when a write would break a uniqueness rule, such as
// a second account with the same email.
var ErrConflict = errors.New("conflict")

// ErrForbidden is returned when a write would act on another account's
// entity, such as claiming a worker someone else owns. Reads hide such an
// entity as a 404 (D-009); the one 403 is a join exchange naming a worker
// another account owns, whose caller holds a valid code and the worker's own
// id (plan Task 7).
var ErrForbidden = errors.New("forbidden")

// Store is the transactional persistence interface.
type Store interface {
	// InTx runs fn in one transaction. fn's writes commit only if it returns nil.
	InTx(ctx context.Context, fn func(Tx) error) error

	// ListWorkers returns the workers owned by accountID, each with its most
	// recent session, if any, ordered by worker ID. A removed worker is not
	// listed. An empty accountID lists every worker, removed ones included;
	// only internal callers, such as expiry, pass it.
	ListWorkers(ctx context.Context, accountID string) ([]WorkerRecord, error)
	// GetWorker returns one worker with its most recent session. A worker
	// that accountID does not own, or that was removed, is ErrNotFound, so
	// its existence is not revealed. An empty accountID matches any worker,
	// removed ones included.
	GetWorker(ctx context.Context, id, accountID string) (WorkerRecord, error)

	// GetAccount returns one account by id.
	GetAccount(ctx context.Context, id string) (Account, error)
	// GetAccountByEmail returns the account whose email matches, ignoring case.
	GetAccountByEmail(ctx context.Context, email string) (Account, error)
	// CountAccounts returns how many accounts exist. Zero means first-run
	// setup is still open.
	CountAccounts(ctx context.Context) (int, error)
	// GetLiveLoginSessionByHash returns the login session whose token hashes
	// to hash, if it is neither revoked nor expired at now.
	GetLiveLoginSessionByHash(ctx context.Context, hash []byte, now time.Time) (LoginSession, error)
	// GetLiveWorkerCredentialByHash returns the unrevoked worker credential
	// whose secret hashes to hash.
	GetLiveWorkerCredentialByHash(ctx context.Context, hash []byte) (WorkerCredential, error)

	// GetTerminalSession returns one terminal session by id.
	GetTerminalSession(ctx context.Context, id string) (TerminalSessionRecord, error)
	// ListTerminalSessions returns a worker's terminal sessions, live and
	// ended, newest first. An unknown worker has none.
	ListTerminalSessions(ctx context.Context, workerID string) ([]TerminalSessionRecord, error)

	// ListEventsUnscoped returns the ledger entries about one subject,
	// oldest first, whoever owns the subject. Only the control plane's own
	// paths call it; a person's view of an execution's events goes through
	// ListExecutionEvents.
	ListEventsUnscoped(ctx context.Context, kind events.SubjectKind, subjectID string) ([]events.Event, error)

	// Runs, executions, approval requests and execution events belong to
	// the account that created the run. Their reads take that account and
	// hide everyone else's: another account's row is ErrNotFound, and a
	// list under another account's parent is empty, the same as for an
	// unknown id, so its existence is not revealed. An empty accountID
	// matches nothing. The control plane's own paths, which act on a
	// worker's report or a deadline rather than a person's request, use the
	// Unscoped reads, and never with an id a person sent. (ListWorkers and
	// GetWorker still treat an empty accountID as any account.)

	// GetAgentRun returns one of accountID's runs.
	GetAgentRun(ctx context.Context, id, accountID string) (execution.AgentRun, error)
	// GetAgentRunUnscoped returns one run, whoever created it. Only the
	// control plane's own paths call it.
	GetAgentRunUnscoped(ctx context.Context, id string) (execution.AgentRun, error)
	// ListAgentRuns returns accountID's runs, newest first.
	ListAgentRuns(ctx context.Context, accountID string) ([]execution.AgentRun, error)
	// GetExecution returns one execution of accountID's runs.
	GetExecution(ctx context.Context, id, accountID string) (execution.Execution, error)
	// GetExecutionUnscoped returns one execution, whoever's run it is. Only
	// the control plane's own paths call it.
	GetExecutionUnscoped(ctx context.Context, id string) (execution.Execution, error)
	// ListExecutions returns the executions of one of accountID's runs, in
	// attempt order.
	ListExecutions(ctx context.Context, runID, accountID string) ([]execution.Execution, error)
	// ListUnendedExecutionsUnscoped returns every execution that has not
	// ended, on any worker and whoever's run it is, oldest dispatch first:
	// what the control plane watches after a restart, and what a
	// reconnecting worker may still hold. Only the control plane's own
	// paths call it.
	ListUnendedExecutionsUnscoped(ctx context.Context) ([]execution.Execution, error)
	// GetApprovalRequest returns one approval request of accountID's runs.
	GetApprovalRequest(ctx context.Context, id, accountID string) (approval.Request, error)
	// ListApprovalRequests returns the approval requests of one execution of
	// accountID's runs, oldest first.
	ListApprovalRequests(ctx context.Context, executionID, accountID string) ([]approval.Request, error)
	// ListPendingApprovalRequests returns accountID's approval requests
	// that still wait for an answer at now, across all its runs: no
	// outcome, an expiry after now, and an execution that has not ended.
	// Oldest first (asked_at, then id), at most limit (limit < 1 is none),
	// each with its run's id and task.
	ListPendingApprovalRequests(ctx context.Context, accountID string, now time.Time, limit int) ([]PendingApproval, error)
	// ListExecutionEvents returns the ledger entries about one execution of
	// accountID's runs, oldest first.
	ListExecutionEvents(ctx context.Context, executionID, accountID string) ([]events.Event, error)

	// Ping checks that the store is reachable.
	Ping(ctx context.Context) error
}

// WorkerRecord is a worker plus its owner and most recent session.
type WorkerRecord struct {
	Worker        worker.Worker
	AccountID     string // owning account; empty for a worker that never joined
	LatestSession *worker.Session
	// RemovedAt is when the owner removed the worker; nil if it was not,
	// or joined again since (D-060).
	RemovedAt *time.Time
}

// Account is a person who signs in. See docs/architecture/state-model.md.
type Account struct {
	ID           string
	Email        string // unique regardless of case
	PasswordHash string // argon2id PHC string; empty for an account with no password (design §9)
	CreatedAt    time.Time
	LastLoginAt  *time.Time
}

// LoginSession is one signed-in browser or CLI. The client holds the token;
// only its SHA-256 is stored.
type LoginSession struct {
	ID         string
	AccountID  string
	TokenHash  []byte
	CreatedAt  time.Time
	LastSeenAt time.Time
	ExpiresAt  time.Time
	RevokedAt  *time.Time
}

// JoinCode is a one-time code that lets a machine join an account as a
// worker. Only its SHA-256 is stored.
type JoinCode struct {
	ID             string
	AccountID      string
	CodeHash       []byte
	CreatedAt      time.Time
	ExpiresAt      time.Time
	UsedAt         *time.Time
	UsedByWorkerID string // empty until used
}

// WorkerCredential is the long-term secret a worker presents on every
// connection. Only its SHA-256 is stored.
type WorkerCredential struct {
	ID         string
	WorkerID   string
	SecretHash []byte
	CreatedAt  time.Time
	LastUsedAt *time.Time
	RevokedAt  *time.Time
}

// TerminalSessionRecord is one long-lived interactive terminal on a worker,
// named by its tmux session. See docs/architecture/state-model.md.
type TerminalSessionRecord struct {
	ID           string
	WorkerID     string
	TmuxName     string
	AgentType    string // adapter name, the same value as RO_AGENT, e.g. "claude-code"
	WorkspaceDir string
	Status       string
	// StartRequestID is the start or restart request (treq_...) whose
	// announce created the row, or "" for a main session, one found on
	// reconnect, or a row older than D-051. Fixed when the row is created.
	StartRequestID string
	// Role is RoleHome for the Home slot (D-046), else "": a main or extra
	// slot, which TmuxName tells apart. Fixed when the row is created.
	Role string
	// Title is the owner's name for the tab (D-078), or "" to show the
	// folder's name. Only the owner writes it; a row that replaces another
	// in its slot is created with the old row's title.
	Title     string
	StartedAt time.Time
	EndedAt   *time.Time
}

// RoleHome is TerminalSessionRecord.Role for the Home slot.
const RoleHome = "home"

// Live reports whether the session has not ended.
func (r TerminalSessionRecord) Live() bool { return r.EndedAt == nil }

// Tx is the set of writes (and reads that must be consistent with them)
// available inside a transaction.
//
// Lock order. Implementations that lock rows take them in this order, and a
// caller that combines several methods in one transaction must not lock an
// earlier kind after a later one, or two transactions can deadlock:
//
//	worker, worker session, execution, agent run, approval request
//
// So a worker's report locks its session (to check it is still the open
// connection) before its execution, as a hello or a heartbeat expiry does
// before it touches the worker's executions; and answering an approval
// request locks the execution before the request, as ending an execution
// and closing its pending requests does. A worker's write holds its session
// FOR SHARE (to check it is still the open connection) until the
// transaction ends, so that transaction must not later update the session:
// two holders both upgrading their share lock deadlock.
type Tx interface {
	// UpsertWorker inserts the worker or updates its descriptive fields and
	// LastConnectedAt. FirstSeenAt, Name, Icon, Tags and Notes are never
	// changed by an update: they belong to the owner (D-032, D-034), and an
	// insert writes only Name and Icon. It reports whether
	// the worker was newly created. Implementations must serialise
	// concurrent calls for the same worker ID until the transaction ends.
	UpsertWorker(ctx context.Context, w worker.Worker) (created bool, err error)
	// SetWorkerName sets the owner's name for the worker, or clears it when
	// name is empty, and returns the name it had. An unknown worker is
	// ErrNotFound. The worker is locked until the transaction ends.
	SetWorkerName(ctx context.Context, workerID, name string) (previous string, err error)
	// SetWorkerIcon is SetWorkerName for the icon ("glyph:colour").
	SetWorkerIcon(ctx context.Context, workerID, icon string) (previous string, err error)
	// SetWorkerTags replaces the worker's tags (empty clears them) and
	// returns the ones it had, never nil.
	SetWorkerTags(ctx context.Context, workerID string, tags []string) (previous []string, err error)
	// SetWorkerNotes is SetWorkerName for the notes.
	SetWorkerNotes(ctx context.Context, workerID, notes string) (previous string, err error)
	// SetWorkerView stores the owner's last selected tab and panel on the
	// worker's page (D-078); empty clears each. An unknown worker is
	// ErrNotFound. The worker is locked until the transaction ends.
	SetWorkerView(ctx context.Context, workerID, tab, panel string) error

	// EndOpenSessions ends every open session of the worker and returns them
	// (as they were before ending).
	EndOpenSessions(ctx context.Context, workerID string, reason worker.EndReason, at time.Time) ([]worker.Session, error)
	// InsertSession stores a new open session. At most one open session per
	// worker may exist; violating that is an error.
	InsertSession(ctx context.Context, s worker.Session) error
	// GetSessionForUpdate returns the session and locks it until the
	// transaction ends.
	GetSessionForUpdate(ctx context.Context, id string) (worker.Session, error)
	// RecordHeartbeat sets LastHeartbeatAt and LastSequence on an open session.
	RecordHeartbeat(ctx context.Context, sessionID string, seq uint64, at time.Time) error
	// EndSession ends one open session. Ending an already-ended session is an
	// error (callers check Open first under the row lock).
	EndSession(ctx context.Context, sessionID string, reason worker.EndReason, at time.Time) error
	// OpenSessionsHeartbeatBefore returns open sessions whose last heartbeat is
	// strictly before cutoff, locking them.
	OpenSessionsHeartbeatBefore(ctx context.Context, cutoff time.Time) ([]worker.Session, error)

	// EnsureTerminalSession returns the live session for cs.WorkerID and
	// cs.TmuxName if one exists, otherwise inserts cs. It reports whether a
	// row was created. A live row is returned as stored and cs never changes
	// it, so its StartRequestID (D-051) and Role stay the ones that created
	// it. The worker must exist. Implementations must serialise concurrent
	// calls for the same (worker, tmux name) until the transaction ends.
	EnsureTerminalSession(ctx context.Context, cs TerminalSessionRecord) (TerminalSessionRecord, bool, error)
	// SetTerminalSessionTitle sets the owner's name for a terminal
	// session, live or ended, or clears it when title is empty (D-078), and
	// returns the name it had. An unknown session is ErrNotFound.
	SetTerminalSessionTitle(ctx context.Context, id, title string) (previous string, err error)
	// EndTerminalSession marks a live terminal session ended. Ending an ended
	// or unknown session is an error wrapping ErrNotFound.
	EndTerminalSession(ctx context.Context, id string, at time.Time) error

	// LockAccounts serialises account creation until the transaction ends,
	// across processes, and returns how many accounts exist. First-run
	// setup uses the count to be sure it creates the first account.
	LockAccounts(ctx context.Context) (int, error)
	// CreateAccount stores a new account. An email already in use, in any
	// case, is ErrConflict.
	CreateAccount(ctx context.Context, a Account) error
	// GetAccountForUpdate returns one account and locks it until the
	// transaction ends.
	GetAccountForUpdate(ctx context.Context, id string) (Account, error)
	// SetPasswordHash replaces an account's password hash.
	SetPasswordHash(ctx context.Context, accountID, hash string) error
	// TouchLogin records a successful sign-in.
	TouchLogin(ctx context.Context, accountID string, at time.Time) error

	// InsertLoginSession stores a new login session. The account must exist.
	InsertLoginSession(ctx context.Context, ls LoginSession) error
	// TouchLoginSession sets LastSeenAt on an unrevoked session.
	TouchLoginSession(ctx context.Context, id string, at time.Time) error
	// RevokeLoginSession revokes a session. Revoking an unknown or already
	// revoked session is an error wrapping ErrNotFound.
	RevokeLoginSession(ctx context.Context, id string, at time.Time) error
	// RevokeLoginSessions revokes every unrevoked session of the account,
	// signing it out everywhere, and returns how many it revoked.
	RevokeLoginSessions(ctx context.Context, accountID string, at time.Time) (int, error)

	// InsertJoinCode stores a new join code. The account must exist.
	InsertJoinCode(ctx context.Context, jc JoinCode) error
	// UseJoinCode marks the code that hashes to hash as used at now by
	// workerID, and returns it. The worker must exist. An unknown, used or
	// expired code is ErrNotFound. Of concurrent calls for one code, exactly
	// one succeeds.
	UseJoinCode(ctx context.Context, hash []byte, now time.Time, workerID string) (JoinCode, error)

	// ClaimWorker makes accountID the owner of an unowned worker. Claiming a
	// worker the account already owns succeeds and changes nothing; another
	// account's worker is ErrForbidden, an unknown one ErrNotFound.
	ClaimWorker(ctx context.Context, workerID, accountID string) error

	// GetWorkerForUpdate returns one worker with its most recent session,
	// whoever owns it and removed or not, and locks its row until the
	// transaction ends. An unknown worker is ErrNotFound.
	GetWorkerForUpdate(ctx context.Context, id string) (WorkerRecord, error)
	// SetWorkerRemoved marks a worker removed at *at, or, with nil, no
	// longer removed, and reports whether it was removed before. An unknown
	// worker is ErrNotFound.
	SetWorkerRemoved(ctx context.Context, id string, at *time.Time) (bool, error)
	// HasUnendedExecutions reports whether any execution on the worker has
	// not ended.
	HasUnendedExecutions(ctx context.Context, workerID string) (bool, error)

	// RevokeWorkerCredentials revokes every live credential of the worker.
	RevokeWorkerCredentials(ctx context.Context, workerID string, at time.Time) error
	// InsertWorkerCredential stores a new credential. At most one live
	// credential per worker may exist; violating that is ErrConflict.
	InsertWorkerCredential(ctx context.Context, c WorkerCredential) error
	// TouchWorkerCredential sets LastUsedAt on a live credential.
	TouchWorkerCredential(ctx context.Context, id string, at time.Time) error

	// AppendEvents adds entries to the event ledger. Events numbered within
	// their subject (SubjectSeq set) are refused: they go through
	// AppendExecutionEvents, which applies the seq rules.
	AppendEvents(ctx context.Context, evts ...events.Event) error

	// Supervised runs. Writes a worker causes take a Reporter (see its doc);
	// the others are the control plane's own.

	// InsertAgentRun stores a new run. Its worker must exist (else
	// ErrNotFound) and belong to the run's account (else ErrForbidden).
	InsertAgentRun(ctx context.Context, r execution.AgentRun) error
	// GetAgentRunForUpdate returns one run and locks it until the
	// transaction ends.
	GetAgentRunForUpdate(ctx context.Context, id string) (execution.AgentRun, error)
	// UpdateAgentRun writes a run's state, cancel intent and end, as a
	// transition in domain/execution produced them.
	UpdateAgentRun(ctx context.Context, r execution.AgentRun) error

	// InsertExecution stores a new, dispatched execution. Its run must
	// exist; a second execution with the same (run, attempt) is ErrConflict.
	// Its isolation is required (execution.ErrInvalidExecution without
	// one), and no later write changes it.
	InsertExecution(ctx context.Context, e execution.Execution) error
	// GetExecutionForUpdate returns one execution, whoever's run it is, and
	// locks its row until the transaction ends. Every write of an event
	// about an execution happens under this lock (the worker's events take
	// it in AppendExecutionEvents, the control plane's own take it here
	// first), so the ledger's order of an execution's events is their
	// commit order and a reader paging it never has an event appear behind
	// its cursor. Only the control plane's own paths call it, with an id
	// they already hold. Unknown executions are ErrNotFound.
	GetExecutionForUpdate(ctx context.Context, id string) (execution.Execution, error)
	// ReportExecution applies a worker's report to an execution under its
	// row lock (execution.Execution.Apply) and stores the result. A report
	// from anyone but the execution's writer is refused (see Reporter); one
	// recovery end report from a restarted instance is accepted and records
	// it as the recovering instance. An end report identical to the stored
	// end, from any instance of the execution's worker, changes nothing and
	// returns the execution as stored (D-064). Unknown executions are
	// ErrNotFound.
	ReportExecution(ctx context.Context, id string, rep Reporter, r execution.Report, at time.Time) (execution.Execution, error)
	// MarkExecutionLost records that nothing was heard from the execution by
	// its deadline plus grace (execution.Execution.MarkLost).
	MarkExecutionLost(ctx context.Context, id string, at time.Time) (execution.Execution, error)
	// AppendExecutionEvents stores the events a worker reported about an
	// execution, by the rules of design §3: only last_contiguous_seq + 1 is
	// accepted, a gap advances past its range, an identical repeat is
	// ignored and a different one is an integrity error, counted on the
	// execution. Only the accepting instance may send events. Events that
	// arrive after the execution was recorded lost are stored and mark it
	// received_late. A malformed seq (0, past execution.MaxSeq, or a gap
	// that is not one) refuses the whole batch with
	// execution.ErrInvalidSeq, and nothing of it is stored.
	// Implementations serialise calls for one execution.
	AppendExecutionEvents(ctx context.Context, id string, rep Reporter, evts ...ExecutionEvent) (EventIngest, error)

	// InsertApprovalRequest stores a request the worker sent. It is fenced
	// like events. The request must be pending: one with an outcome, a
	// decider or a decision time is approval.ErrInvalidRequest, since only
	// DecideApprovalRequest records an answer. A request with an id already
	// stored is ErrConflict, and leaves the transaction usable.
	InsertApprovalRequest(ctx context.Context, rep Reporter, r approval.Request) error
	// DecideApprovalRequest records the worker's answer to a request
	// (approval.Request.Decide). It is fenced like events. An answer
	// decided by an account other than the one that created the run is
	// ErrForbidden, and changes nothing.
	DecideApprovalRequest(ctx context.Context, rep Reporter, id string, o approval.Outcome, by approval.Decider, at time.Time) (approval.Request, error)
	// CloseApprovalRequests records every request of the execution still
	// pending as cancelled at at, with no decider, and returns them as
	// stored, oldest first. It is the control plane's own write, for an
	// execution whose worker can no longer answer them: one recorded lost,
	// one ended by a recovery end report, or one whose whole timeline is
	// stored with requests the worker never answered. It locks the
	// execution first (lock order), so the caller may already hold that
	// lock. An unknown execution is ErrNotFound.
	CloseApprovalRequests(ctx context.Context, executionID string, at time.Time) ([]approval.Request, error)
	// ListSubjectEvents returns the ledger entries about one subject as
	// this transaction sees them, its own appends included, oldest first.
	// Only the control plane's own paths call it, with an id they already
	// hold; under the subject's row lock (GetExecutionForUpdate) it sees
	// every committed entry about it.
	ListSubjectEvents(ctx context.Context, kind events.SubjectKind, subjectID string) ([]events.Event, error)
}
