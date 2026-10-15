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
	// recent session, if any, ordered by worker ID. An empty accountID lists
	// every worker; only internal callers, such as expiry, pass it.
	ListWorkers(ctx context.Context, accountID string) ([]WorkerRecord, error)
	// GetWorker returns one worker with its most recent session. A worker
	// that accountID does not own is ErrNotFound, so its existence is not
	// revealed. An empty accountID matches any worker.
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

	// ListEvents returns the ledger entries about one subject, oldest first.
	ListEvents(ctx context.Context, kind events.SubjectKind, subjectID string) ([]events.Event, error)

	// Ping checks that the store is reachable.
	Ping(ctx context.Context) error
}

// WorkerRecord is a worker plus its owner and most recent session.
type WorkerRecord struct {
	Worker        worker.Worker
	AccountID     string // owning account; empty for a worker that never joined
	LatestSession *worker.Session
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
	StartedAt    time.Time
	EndedAt      *time.Time
}

// Live reports whether the session has not ended.
func (r TerminalSessionRecord) Live() bool { return r.EndedAt == nil }

// Tx is the set of writes (and reads that must be consistent with them)
// available inside a transaction.
type Tx interface {
	// UpsertWorker inserts the worker or updates its descriptive fields and
	// LastConnectedAt. FirstSeenAt is never changed by an update. It reports
	// whether the worker was newly created. Implementations must serialise
	// concurrent calls for the same worker ID until the transaction ends.
	UpsertWorker(ctx context.Context, w worker.Worker) (created bool, err error)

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
	// row was created. The worker must exist. Implementations must serialise
	// concurrent calls for the same (worker, tmux name) until the transaction
	// ends.
	EnsureTerminalSession(ctx context.Context, cs TerminalSessionRecord) (TerminalSessionRecord, bool, error)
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

	// RevokeWorkerCredentials revokes every live credential of the worker.
	RevokeWorkerCredentials(ctx context.Context, workerID string, at time.Time) error
	// InsertWorkerCredential stores a new credential. At most one live
	// credential per worker may exist; violating that is ErrConflict.
	InsertWorkerCredential(ctx context.Context, c WorkerCredential) error
	// TouchWorkerCredential sets LastUsedAt on a live credential.
	TouchWorkerCredential(ctx context.Context, id string, at time.Time) error

	// AppendEvents adds entries to the event ledger.
	AppendEvents(ctx context.Context, evts ...events.Event) error
}
