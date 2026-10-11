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

// Store is the transactional persistence interface.
type Store interface {
	// InTx runs fn in one transaction. fn's writes commit only if it returns nil.
	InTx(ctx context.Context, fn func(Tx) error) error

	// ListWorkers returns every worker with its most recent session, if any,
	// ordered by worker ID.
	ListWorkers(ctx context.Context) ([]WorkerRecord, error)
	// GetWorker returns one worker with its most recent session.
	GetWorker(ctx context.Context, id string) (WorkerRecord, error)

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

// WorkerRecord is a worker plus its most recent session.
type WorkerRecord struct {
	Worker        worker.Worker
	LatestSession *worker.Session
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

	// AppendEvents adds entries to the event ledger.
	AppendEvents(ctx context.Context, evts ...events.Event) error
}
