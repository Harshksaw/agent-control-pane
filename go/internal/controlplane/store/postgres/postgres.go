// Package postgres is the PostgreSQL implementation of store.Store, using a
// pgx connection pool and plain SQL. Migrations are embedded and applied with
// goose.
package postgres

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Store is a PostgreSQL-backed store.Store.
type Store struct {
	pool *pgxpool.Pool
}

// Open connects to the database at url and verifies the connection.
func Open(ctx context.Context, url string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	return OpenConfig(ctx, cfg)
}

// OpenConfig connects using a prepared pool configuration.
func OpenConfig(ctx context.Context, cfg *pgxpool.Config) (*Store, error) {
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect to database: %w", err)
	}
	return &Store{pool: pool}, nil
}

// Close releases all connections.
func (s *Store) Close() { s.pool.Close() }

func (s *Store) provider() (*goose.Provider, *sql.DB, error) {
	db := stdlib.OpenDBFromPool(s.pool)
	p, err := goose.NewProvider(goose.DialectPostgres, db, mustSub(migrations, "migrations"))
	if err != nil {
		_ = db.Close()
		return nil, nil, fmt.Errorf("init migrations: %w", err)
	}
	return p, db, nil
}

// Migrate applies all pending migrations.
func (s *Store) Migrate(ctx context.Context, log *slog.Logger) error {
	p, db, err := s.provider()
	if err != nil {
		return err
	}
	defer db.Close()
	results, err := p.Up(ctx)
	for _, r := range results {
		log.Info("migration applied", slog.String("source", r.Source.Path), slog.Duration("duration", r.Duration))
	}
	if err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	return nil
}

// MigrationStatus describes one migration.
type MigrationStatus struct {
	Version   int64
	Source    string
	Applied   bool
	AppliedAt time.Time
}

// MigrationStatus lists every known migration and whether it is applied.
func (s *Store) MigrationStatus(ctx context.Context) ([]MigrationStatus, error) {
	p, db, err := s.provider()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	st, err := p.Status(ctx)
	if err != nil {
		return nil, fmt.Errorf("migration status: %w", err)
	}
	out := make([]MigrationStatus, 0, len(st))
	for _, m := range st {
		out = append(out, MigrationStatus{
			Version: m.Source.Version, Source: m.Source.Path,
			Applied: m.State == goose.StateApplied, AppliedAt: m.AppliedAt,
		})
	}
	return out, nil
}

// Ping implements store.Store.
func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// InTx implements store.Store.
func (s *Store) InTx(ctx context.Context, fn func(store.Tx) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(t pgx.Tx) error { return fn(&tx{t}) })
}

const sessionCols = `id, worker_id, protocol_version, worker_version, started_at,
	last_heartbeat_at, last_sequence, ended_at, end_reason`

const workerCols = `w.id, w.display_name, coalesce(w.name, ''), coalesce(w.icon, ''), w.tags, coalesce(w.notes, ''), coalesce(w.view_tab, ''), coalesce(w.view_panel, ''), w.os,
	w.architecture, w.worker_version, w.capabilities, w.first_seen_at, w.last_connected_at, w.account_id, w.removed_at`

// latestSessionJoin attaches each worker's most recent session.
const latestSessionJoin = `
	LEFT JOIN LATERAL (
		SELECT ` + sessionCols + ` FROM worker_sessions ws
		WHERE ws.worker_id = w.id ORDER BY ws.started_at DESC, ws.id DESC LIMIT 1
	) s ON true`

// ownedBy matches every worker when $n is empty, else only that account's
// workers that were not removed.
func ownedBy(n string) string {
	return `($` + n + ` = '' OR (w.account_id = $` + n + ` AND w.removed_at IS NULL))`
}

// ListWorkers implements store.Store.
func (s *Store) ListWorkers(ctx context.Context, accountID string) ([]store.WorkerRecord, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+workerCols+`, s.* FROM workers w`+latestSessionJoin+`
		WHERE `+ownedBy("1")+` ORDER BY w.id`, accountID)
	if err != nil {
		return nil, fmt.Errorf("list workers: %w", err)
	}
	return pgx.CollectRows(rows, scanWorkerRecord)
}

// GetWorker implements store.Store.
func (s *Store) GetWorker(ctx context.Context, id, accountID string) (store.WorkerRecord, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+workerCols+`, s.* FROM workers w`+latestSessionJoin+`
		WHERE w.id = $1 AND `+ownedBy("2"), id, accountID)
	if err != nil {
		return store.WorkerRecord{}, fmt.Errorf("get worker: %w", err)
	}
	r, err := pgx.CollectExactlyOneRow(rows, scanWorkerRecord)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.WorkerRecord{}, store.ErrNotFound
	}
	return r, err
}

// ListEventsUnscoped implements store.Store.
func (s *Store) ListEventsUnscoped(ctx context.Context, kind events.SubjectKind, subjectID string) ([]events.Event, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+eventCols+` FROM events WHERE subject_kind = $1 AND subject_id = $2 ORDER BY seq`, kind, subjectID)
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}
	return pgx.CollectRows(rows, scanEvent)
}

const eventCols = `id, type, schema_version, subject_kind, subject_id, subject_seq, occurred_at, payload`

func scanEvent(r pgx.CollectableRow) (events.Event, error) {
	var (
		e       events.Event
		seq     *int64
		payload []byte
	)
	if err := r.Scan(&e.ID, &e.Type, &e.SchemaVersion, &e.SubjectKind, &e.SubjectID, &seq, &e.OccurredAt, &payload); err != nil {
		return e, err
	}
	if seq != nil {
		e.SubjectSeq = uint64(*seq)
	}
	e.OccurredAt = e.OccurredAt.UTC()
	return e, json.Unmarshal(payload, &e.Payload)
}

const terminalCols = `id, worker_id, tmux_name, agent_type, workspace_dir, status, start_request_id, role, coalesce(title, ''), started_at, ended_at`

// GetTerminalSession implements store.Store.
func (s *Store) GetTerminalSession(ctx context.Context, id string) (store.TerminalSessionRecord, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+terminalCols+` FROM terminal_sessions WHERE id = $1`, id)
	if err != nil {
		return store.TerminalSessionRecord{}, fmt.Errorf("get terminal session: %w", err)
	}
	r, err := pgx.CollectExactlyOneRow(rows, scanTerminalSession)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.TerminalSessionRecord{}, store.ErrNotFound
	}
	return r, err
}

// ListTerminalSessions implements store.Store.
func (s *Store) ListTerminalSessions(ctx context.Context, workerID string) ([]store.TerminalSessionRecord, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+terminalCols+` FROM terminal_sessions
		WHERE worker_id = $1 ORDER BY started_at DESC, id DESC`, workerID)
	if err != nil {
		return nil, fmt.Errorf("list terminal sessions: %w", err)
	}
	return pgx.CollectRows(rows, scanTerminalSession)
}

func scanTerminalSession(row pgx.CollectableRow) (store.TerminalSessionRecord, error) {
	var r store.TerminalSessionRecord
	err := row.Scan(&r.ID, &r.WorkerID, &r.TmuxName, &r.AgentType, &r.WorkspaceDir, &r.Status, &r.StartRequestID, &r.Role, &r.Title, &r.StartedAt, &r.EndedAt)
	if err != nil {
		return r, err
	}
	r.StartedAt = r.StartedAt.UTC()
	if r.EndedAt != nil {
		t := r.EndedAt.UTC()
		r.EndedAt = &t
	}
	return r, nil
}

// capabilitiesJSON is the storage shape of worker.Capabilities. Kept here so
// the domain type carries no persistence concerns.
type capabilitiesJSON struct {
	Agents      []string `json:"agents"`
	Features    []string `json:"features"`
	CPUCount    uint32   `json:"cpu_count"`
	MemoryBytes uint64   `json:"memory_bytes"`
}

func scanWorkerRecord(row pgx.CollectableRow) (store.WorkerRecord, error) {
	var (
		r       store.WorkerRecord
		caps    []byte
		account *string
		ns      nullableSession
	)
	w := &r.Worker
	err := row.Scan(&w.ID, &w.DisplayName, &w.Name, &w.Icon, &w.Tags, &w.Notes, &w.ViewTab, &w.ViewPanel, &w.OS, &w.Architecture, &w.WorkerVersion,
		&caps, &w.FirstSeenAt, &w.LastConnectedAt, &account, &r.RemovedAt,
		&ns.ID, &ns.WorkerID, &ns.ProtocolVersion, &ns.WorkerVersion, &ns.StartedAt,
		&ns.LastHeartbeatAt, &ns.LastSequence, &ns.EndedAt, &ns.EndReason)
	if err != nil {
		return r, err
	}
	w.FirstSeenAt, w.LastConnectedAt = w.FirstSeenAt.UTC(), w.LastConnectedAt.UTC()
	if account != nil {
		r.AccountID = *account
	}
	if r.RemovedAt != nil {
		at := r.RemovedAt.UTC()
		r.RemovedAt = &at
	}
	var c capabilitiesJSON
	if err := json.Unmarshal(caps, &c); err != nil {
		return r, fmt.Errorf("decode capabilities of %s: %w", w.ID, err)
	}
	w.Capabilities = worker.Capabilities(c)
	r.LatestSession = ns.session()
	return r, nil
}

type nullableSession struct {
	ID, WorkerID, ProtocolVersion, WorkerVersion *string
	StartedAt, LastHeartbeatAt, EndedAt          *time.Time
	LastSequence                                 *int64
	EndReason                                    *string
}

func (n nullableSession) session() *worker.Session {
	if n.ID == nil {
		return nil
	}
	s := &worker.Session{
		ID: *n.ID, WorkerID: *n.WorkerID, ProtocolVersion: *n.ProtocolVersion,
		WorkerVersion: *n.WorkerVersion, StartedAt: n.StartedAt.UTC(),
		LastHeartbeatAt: n.LastHeartbeatAt.UTC(), LastSequence: uint64(*n.LastSequence),
	}
	if n.EndedAt != nil {
		t := n.EndedAt.UTC()
		s.EndedAt = &t
		s.EndReason = worker.EndReason(*n.EndReason)
	}
	return s
}

func scanSession(row pgx.CollectableRow) (worker.Session, error) {
	var (
		s      worker.Session
		seq    int64
		reason *string
	)
	err := row.Scan(&s.ID, &s.WorkerID, &s.ProtocolVersion, &s.WorkerVersion, &s.StartedAt,
		&s.LastHeartbeatAt, &seq, &s.EndedAt, &reason)
	if err != nil {
		return s, err
	}
	s.StartedAt, s.LastHeartbeatAt = s.StartedAt.UTC(), s.LastHeartbeatAt.UTC()
	s.LastSequence = uint64(seq)
	if s.EndedAt != nil {
		t := s.EndedAt.UTC()
		s.EndedAt = &t
	}
	if reason != nil {
		s.EndReason = worker.EndReason(*reason)
	}
	return s, nil
}

type tx struct{ pgx.Tx }

func (t *tx) UpsertWorker(ctx context.Context, w worker.Worker) (bool, error) {
	caps, err := json.Marshal(capabilitiesJSON(w.Capabilities))
	if err != nil {
		return false, err
	}
	var created bool
	// ON CONFLICT DO UPDATE row-locks the worker, serialising concurrent
	// hellos from the same worker until this transaction ends. name and icon
	// are written on insert only.
	err = t.QueryRow(ctx, `
		INSERT INTO workers (id, display_name, os, architecture, worker_version, capabilities, first_seen_at, last_connected_at, name, icon)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULLIF($9, ''), NULLIF($10, ''))
		ON CONFLICT (id) DO UPDATE SET
			display_name = EXCLUDED.display_name,
			os = EXCLUDED.os,
			architecture = EXCLUDED.architecture,
			worker_version = EXCLUDED.worker_version,
			capabilities = EXCLUDED.capabilities,
			last_connected_at = EXCLUDED.last_connected_at
		RETURNING (xmax = 0)`,
		w.ID, w.DisplayName, w.OS, w.Architecture, w.WorkerVersion, caps, w.FirstSeenAt, w.LastConnectedAt, w.Name, w.Icon,
	).Scan(&created)
	if err != nil {
		return false, fmt.Errorf("upsert worker: %w", err)
	}
	return created, nil
}

func (t *tx) SetWorkerName(ctx context.Context, workerID, name string) (string, error) {
	var previous string
	err := t.QueryRow(ctx, `SELECT coalesce(name, '') FROM workers WHERE id = $1 FOR UPDATE`, workerID).Scan(&previous)
	if err == nil {
		_, err = t.Exec(ctx, `UPDATE workers SET name = NULLIF($2, '') WHERE id = $1`, workerID, name)
	}
	return previous, setWorkerErr("name", workerID, err)
}

func (t *tx) SetWorkerIcon(ctx context.Context, workerID, icon string) (string, error) {
	var previous string
	err := t.QueryRow(ctx, `SELECT coalesce(icon, '') FROM workers WHERE id = $1 FOR UPDATE`, workerID).Scan(&previous)
	if err == nil {
		_, err = t.Exec(ctx, `UPDATE workers SET icon = NULLIF($2, '') WHERE id = $1`, workerID, icon)
	}
	return previous, setWorkerErr("icon", workerID, err)
}

func (t *tx) SetWorkerTags(ctx context.Context, workerID string, tags []string) ([]string, error) {
	var previous []string
	err := t.QueryRow(ctx, `SELECT tags FROM workers WHERE id = $1 FOR UPDATE`, workerID).Scan(&previous)
	if err == nil {
		if tags == nil {
			tags = []string{} // NOT NULL: no tags is the empty array
		}
		_, err = t.Exec(ctx, `UPDATE workers SET tags = $2 WHERE id = $1`, workerID, tags)
	}
	if previous == nil {
		previous = []string{}
	}
	return previous, setWorkerErr("tags", workerID, err)
}

func (t *tx) SetWorkerNotes(ctx context.Context, workerID, notes string) (string, error) {
	var previous string
	err := t.QueryRow(ctx, `SELECT coalesce(notes, '') FROM workers WHERE id = $1 FOR UPDATE`, workerID).Scan(&previous)
	if err == nil {
		_, err = t.Exec(ctx, `UPDATE workers SET notes = NULLIF($2, '') WHERE id = $1`, workerID, notes)
	}
	return previous, setWorkerErr("notes", workerID, err)
}

func (t *tx) SetWorkerView(ctx context.Context, workerID, tab, panel string) error {
	tag, err := t.Exec(ctx, `UPDATE workers SET view_tab = NULLIF($2, ''), view_panel = NULLIF($3, '') WHERE id = $1`,
		workerID, tab, panel)
	if err == nil && tag.RowsAffected() == 0 {
		err = pgx.ErrNoRows
	}
	return setWorkerErr("view", workerID, err)
}

func setWorkerErr(field, workerID string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("set worker %s %s: %w", field, workerID, store.ErrNotFound)
	default:
		return fmt.Errorf("set worker %s %s: %w", field, workerID, err)
	}
}

// GetWorkerForUpdate implements store.Tx.
func (t *tx) GetWorkerForUpdate(ctx context.Context, id string) (store.WorkerRecord, error) {
	rows, err := t.Query(ctx, `SELECT `+workerCols+`, s.* FROM workers w`+latestSessionJoin+`
		WHERE w.id = $1 FOR UPDATE OF w`, id)
	if err != nil {
		return store.WorkerRecord{}, fmt.Errorf("get worker for update: %w", err)
	}
	r, err := pgx.CollectExactlyOneRow(rows, scanWorkerRecord)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.WorkerRecord{}, store.ErrNotFound
	}
	return r, err
}

// SetWorkerRemoved implements store.Tx.
func (t *tx) SetWorkerRemoved(ctx context.Context, id string, at *time.Time) (bool, error) {
	var was bool
	err := t.QueryRow(ctx, `
		UPDATE workers w SET removed_at = $2 FROM workers old
		WHERE w.id = $1 AND old.id = w.id
		RETURNING old.removed_at IS NOT NULL`, id, at).Scan(&was)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("set worker removed %s: %w", id, store.ErrNotFound)
	}
	if err != nil {
		return false, fmt.Errorf("set worker removed %s: %w", id, err)
	}
	return was, nil
}

// HasUnendedExecutions implements store.Tx.
func (t *tx) HasUnendedExecutions(ctx context.Context, workerID string) (bool, error) {
	var unended bool
	err := t.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM executions WHERE worker_id = $1 AND ended_at IS NULL)`, workerID).Scan(&unended)
	if err != nil {
		return false, fmt.Errorf("unended executions of %s: %w", workerID, err)
	}
	return unended, nil
}

func (t *tx) EndOpenSessions(ctx context.Context, workerID string, reason worker.EndReason, at time.Time) ([]worker.Session, error) {
	rows, err := t.Query(ctx, `
		WITH ended AS (
			SELECT `+sessionCols+` FROM worker_sessions
			WHERE worker_id = $1 AND ended_at IS NULL FOR UPDATE
		), upd AS (
			UPDATE worker_sessions ws SET ended_at = $2, end_reason = $3
			FROM ended WHERE ws.id = ended.id
		)
		SELECT `+sessionCols+` FROM ended ORDER BY started_at`, workerID, at, string(reason))
	if err != nil {
		return nil, fmt.Errorf("end open sessions: %w", err)
	}
	return pgx.CollectRows(rows, scanSession)
}

func (t *tx) InsertSession(ctx context.Context, s worker.Session) error {
	_, err := t.Exec(ctx, `
		INSERT INTO worker_sessions (id, worker_id, protocol_version, worker_version, started_at, last_heartbeat_at, last_sequence)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		s.ID, s.WorkerID, s.ProtocolVersion, s.WorkerVersion, s.StartedAt, s.LastHeartbeatAt, int64(s.LastSequence))
	if err != nil {
		return fmt.Errorf("insert session: %w", err)
	}
	return nil
}

func (t *tx) GetSessionForUpdate(ctx context.Context, id string) (worker.Session, error) {
	rows, err := t.Query(ctx, `SELECT `+sessionCols+` FROM worker_sessions WHERE id = $1 FOR UPDATE`, id)
	if err != nil {
		return worker.Session{}, fmt.Errorf("get session: %w", err)
	}
	s, err := pgx.CollectExactlyOneRow(rows, scanSession)
	if errors.Is(err, pgx.ErrNoRows) {
		return worker.Session{}, store.ErrNotFound
	}
	return s, err
}

func (t *tx) RecordHeartbeat(ctx context.Context, id string, seq uint64, at time.Time) error {
	return expectOne(t.Exec(ctx, `
		UPDATE worker_sessions SET last_heartbeat_at = $2, last_sequence = $3
		WHERE id = $1 AND ended_at IS NULL`, id, at, int64(seq)))
}

func (t *tx) EndSession(ctx context.Context, id string, reason worker.EndReason, at time.Time) error {
	return expectOne(t.Exec(ctx, `
		UPDATE worker_sessions SET ended_at = $2, end_reason = $3
		WHERE id = $1 AND ended_at IS NULL`, id, at, string(reason)))
}

func (t *tx) OpenSessionsHeartbeatBefore(ctx context.Context, cutoff time.Time) ([]worker.Session, error) {
	rows, err := t.Query(ctx, `
		SELECT `+sessionCols+` FROM worker_sessions
		WHERE ended_at IS NULL AND last_heartbeat_at < $1
		ORDER BY started_at FOR UPDATE SKIP LOCKED`, cutoff)
	if err != nil {
		return nil, fmt.Errorf("list stale sessions: %w", err)
	}
	return pgx.CollectRows(rows, scanSession)
}

func (t *tx) EnsureTerminalSession(ctx context.Context, cs store.TerminalSessionRecord) (store.TerminalSessionRecord, bool, error) {
	// Serialise ensures for one (worker, tmux name) until this transaction
	// ends, so two concurrent announces cannot both insert.
	if _, err := t.Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended($1 || '/' || $2, 0))`,
		cs.WorkerID, cs.TmuxName); err != nil {
		return store.TerminalSessionRecord{}, false, fmt.Errorf("lock terminal session name: %w", err)
	}
	rows, err := t.Query(ctx, `
		SELECT `+terminalCols+` FROM terminal_sessions
		WHERE worker_id = $1 AND tmux_name = $2 AND ended_at IS NULL`, cs.WorkerID, cs.TmuxName)
	if err != nil {
		return store.TerminalSessionRecord{}, false, fmt.Errorf("find live terminal session: %w", err)
	}
	live, err := pgx.CollectExactlyOneRow(rows, scanTerminalSession)
	switch {
	case err == nil:
		return live, false, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return store.TerminalSessionRecord{}, false, fmt.Errorf("find live terminal session: %w", err)
	}
	// Return the row as stored, not cs: timestamps are kept to the
	// microsecond, and scanning normalises them to UTC, so a later Get
	// returns exactly what this returns.
	rows, err = t.Query(ctx, `
		INSERT INTO terminal_sessions (id, worker_id, tmux_name, agent_type, workspace_dir, status, start_request_id, role, title, started_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULLIF($9, ''), $10)
		RETURNING `+terminalCols,
		cs.ID, cs.WorkerID, cs.TmuxName, cs.AgentType, cs.WorkspaceDir, cs.Status, cs.StartRequestID, cs.Role, cs.Title, cs.StartedAt)
	if err != nil {
		return store.TerminalSessionRecord{}, false, fmt.Errorf("insert terminal session: %w", err)
	}
	created, err := pgx.CollectExactlyOneRow(rows, scanTerminalSession)
	if err != nil {
		return store.TerminalSessionRecord{}, false, fmt.Errorf("insert terminal session: %w", err)
	}
	return created, true, nil
}

func (t *tx) SetTerminalSessionTitle(ctx context.Context, id, title string) (string, error) {
	var previous string
	err := t.QueryRow(ctx, `SELECT coalesce(title, '') FROM terminal_sessions WHERE id = $1 FOR UPDATE`, id).Scan(&previous)
	if err == nil {
		_, err = t.Exec(ctx, `UPDATE terminal_sessions SET title = NULLIF($2, '') WHERE id = $1`, id, title)
	}
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return "", fmt.Errorf("set terminal session title %s: %w", id, store.ErrNotFound)
	case err != nil:
		return "", fmt.Errorf("set terminal session title %s: %w", id, err)
	}
	return previous, nil
}

func (t *tx) EndTerminalSession(ctx context.Context, id string, at time.Time) error {
	tag, err := t.Exec(ctx, `UPDATE terminal_sessions SET ended_at = $2 WHERE id = $1 AND ended_at IS NULL`, id, at)
	if err != nil {
		return fmt.Errorf("end terminal session: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("terminal session %s: %w or already ended", id, store.ErrNotFound)
	}
	return nil
}

func (t *tx) AppendEvents(ctx context.Context, evts ...events.Event) error {
	for _, e := range evts {
		if e.SubjectSeq != 0 {
			return fmt.Errorf("append event %s: numbered events go through AppendExecutionEvents", e.ID)
		}
		if err := t.insertEvent(ctx, e); err != nil {
			return err
		}
	}
	return nil
}

func (t *tx) insertEvent(ctx context.Context, e events.Event) error {
	payload, err := json.Marshal(e.Payload)
	if err != nil {
		return fmt.Errorf("encode event %s: %w", e.ID, err)
	}
	var seq *int64
	if e.SubjectSeq != 0 {
		s := int64(e.SubjectSeq)
		seq = &s
	}
	_, err = t.Exec(ctx, `
		INSERT INTO events (id, type, schema_version, subject_kind, subject_id, subject_seq, occurred_at, payload)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		e.ID, string(e.Type), e.SchemaVersion, string(e.SubjectKind), e.SubjectID, seq, e.OccurredAt, payload)
	if err != nil {
		return fmt.Errorf("append event %s: %w", e.ID, insertErr("insert event", err))
	}
	return nil
}

func expectOne(tag pgconn.CommandTag, err error) error {
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("expected 1 row affected, got %d", tag.RowsAffected())
	}
	return nil
}
