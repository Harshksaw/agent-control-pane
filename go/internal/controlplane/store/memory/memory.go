// Package memory is an in-process Store for tests. It implements the same
// contract as store/postgres (see store/storetest) with a single lock, and
// gives transactions all-or-nothing semantics by working on a copy.
package memory

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
)

// Store is an in-memory store.Store.
type Store struct {
	mu    sync.Mutex
	state state
}

type state struct {
	workers  map[string]worker.Worker
	sessions map[string]worker.Session
	order    []string // session IDs in insertion order
	terms    map[string]store.TerminalSessionRecord
	events   []events.Event

	owners   map[string]string    // worker ID → account ID
	removed  map[string]time.Time // worker ID → when it was removed
	accounts map[string]store.Account
	logins   map[string]store.LoginSession
	codes    map[string]store.JoinCode
	creds    map[string]store.WorkerCredential

	runs      map[string]execution.AgentRun
	execs     map[string]execution.Execution
	approvals map[string]approval.Request
}

// New returns an empty store.
func New() *Store {
	return &Store{state: state{
		workers:  map[string]worker.Worker{},
		removed:  map[string]time.Time{},
		sessions: map[string]worker.Session{},
		terms:    map[string]store.TerminalSessionRecord{},
		owners:   map[string]string{},
		accounts: map[string]store.Account{},
		logins:   map[string]store.LoginSession{},
		codes:    map[string]store.JoinCode{},
		creds:    map[string]store.WorkerCredential{},

		runs:      map[string]execution.AgentRun{},
		execs:     map[string]execution.Execution{},
		approvals: map[string]approval.Request{},
	}}
}

func (s state) clone() state {
	return state{
		workers:  maps.Clone(s.workers),
		sessions: maps.Clone(s.sessions),
		order:    slices.Clone(s.order),
		terms:    maps.Clone(s.terms),
		events:   slices.Clone(s.events),
		owners:   maps.Clone(s.owners),
		removed:  maps.Clone(s.removed),
		accounts: maps.Clone(s.accounts),
		logins:   maps.Clone(s.logins),
		codes:    maps.Clone(s.codes),
		creds:    maps.Clone(s.creds),

		runs:      maps.Clone(s.runs),
		execs:     maps.Clone(s.execs),
		approvals: maps.Clone(s.approvals),
	}
}

// InTx implements store.Store.
func (m *Store) InTx(ctx context.Context, fn func(store.Tx) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	tx := &tx{state: m.state.clone()}
	if err := fn(tx); err != nil {
		return err
	}
	m.state = tx.state
	return nil
}

// ListWorkers implements store.Store.
func (m *Store) ListWorkers(_ context.Context, accountID string) ([]store.WorkerRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]store.WorkerRecord, 0, len(m.state.workers))
	for _, id := range slices.Sorted(maps.Keys(m.state.workers)) {
		if m.ownedBy(id, accountID) {
			out = append(out, m.record(id))
		}
	}
	return out, nil
}

// GetWorker implements store.Store.
func (m *Store) GetWorker(_ context.Context, id, accountID string) (store.WorkerRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.state.workers[id]; !ok || !m.ownedBy(id, accountID) {
		return store.WorkerRecord{}, store.ErrNotFound
	}
	return m.record(id), nil
}

// ownedBy matches every worker when accountID is empty, else only that
// account's workers that were not removed, as store/postgres does.
func (m *Store) ownedBy(workerID, accountID string) bool {
	return m.state.ownedBy(workerID, accountID)
}

func (s state) ownedBy(workerID, accountID string) bool {
	if accountID == "" {
		return true
	}
	_, removed := s.removed[workerID]
	return s.owners[workerID] == accountID && !removed
}

func (m *Store) record(id string) store.WorkerRecord { return m.state.record(id) }

func (s state) record(id string) store.WorkerRecord {
	r := store.WorkerRecord{Worker: s.workers[id], AccountID: s.owners[id]}
	for i := len(s.order) - 1; i >= 0; i-- {
		if sess := s.sessions[s.order[i]]; sess.WorkerID == id {
			r.LatestSession = &sess
			break
		}
	}
	if at, ok := s.removed[id]; ok {
		r.RemovedAt = &at
	}
	return r
}

// GetTerminalSession implements store.Store.
func (m *Store) GetTerminalSession(_ context.Context, id string) (store.TerminalSessionRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.state.terms[id]
	if !ok {
		return store.TerminalSessionRecord{}, store.ErrNotFound
	}
	return r, nil
}

// ListTerminalSessions implements store.Store.
func (m *Store) ListTerminalSessions(_ context.Context, workerID string) ([]store.TerminalSessionRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []store.TerminalSessionRecord
	for _, r := range m.state.terms {
		if r.WorkerID == workerID {
			out = append(out, r)
		}
	}
	// Newest first, ties broken by id descending, matching store/postgres.
	slices.SortFunc(out, func(a, b store.TerminalSessionRecord) int {
		if c := b.StartedAt.Compare(a.StartedAt); c != 0 {
			return c
		}
		return strings.Compare(b.ID, a.ID)
	})
	return out, nil
}

// ListEventsUnscoped implements store.Store.
func (m *Store) ListEventsUnscoped(_ context.Context, kind events.SubjectKind, subjectID string) ([]events.Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []events.Event
	for _, e := range m.state.events {
		if e.SubjectKind == kind && e.SubjectID == subjectID {
			out = append(out, e)
		}
	}
	return out, nil
}

// Ping implements store.Store.
func (m *Store) Ping(context.Context) error { return nil }

type tx struct{ state state }

func (t *tx) UpsertWorker(_ context.Context, w worker.Worker) (bool, error) {
	existing, ok := t.state.workers[w.ID]
	if ok {
		w.FirstSeenAt, w.Name, w.Icon = existing.FirstSeenAt, existing.Name, existing.Icon
		w.Tags, w.Notes = existing.Tags, existing.Notes
		w.ViewTab, w.ViewPanel = existing.ViewTab, existing.ViewPanel
	} else {
		w.Tags, w.Notes = []string{}, "" // as the database's defaults: an insert writes neither
		w.ViewTab, w.ViewPanel = "", ""
	}
	t.state.workers[w.ID] = w
	return !ok, nil
}

func (t *tx) GetWorkerForUpdate(_ context.Context, id string) (store.WorkerRecord, error) {
	if _, ok := t.state.workers[id]; !ok {
		return store.WorkerRecord{}, store.ErrNotFound
	}
	return t.state.record(id), nil
}

func (t *tx) SetWorkerRemoved(_ context.Context, id string, at *time.Time) (bool, error) {
	if _, ok := t.state.workers[id]; !ok {
		return false, fmt.Errorf("set worker removed %s: %w", id, store.ErrNotFound)
	}
	_, was := t.state.removed[id]
	if at == nil {
		delete(t.state.removed, id)
	} else {
		t.state.removed[id] = *pgTimePtr(at)
	}
	return was, nil
}

func (t *tx) HasUnendedExecutions(_ context.Context, workerID string) (bool, error) {
	for _, e := range t.state.execs {
		if e.WorkerID == workerID && e.EndedAt == nil {
			return true, nil
		}
	}
	return false, nil
}

func (t *tx) SetWorkerName(_ context.Context, workerID, name string) (string, error) {
	w, ok := t.state.workers[workerID]
	if !ok {
		return "", fmt.Errorf("set worker name %s: %w", workerID, store.ErrNotFound)
	}
	previous := w.Name
	w.Name = name
	t.state.workers[workerID] = w
	return previous, nil
}

func (t *tx) SetWorkerIcon(_ context.Context, workerID, icon string) (string, error) {
	w, ok := t.state.workers[workerID]
	if !ok {
		return "", fmt.Errorf("set worker icon %s: %w", workerID, store.ErrNotFound)
	}
	previous := w.Icon
	w.Icon = icon
	t.state.workers[workerID] = w
	return previous, nil
}

func (t *tx) SetWorkerTags(_ context.Context, workerID string, tags []string) ([]string, error) {
	w, ok := t.state.workers[workerID]
	if !ok {
		return nil, fmt.Errorf("set worker tags %s: %w", workerID, store.ErrNotFound)
	}
	previous := w.Tags
	// A copy: the state is cloned shallowly per transaction, so a slice
	// shared with the caller or a rolled-back state must never be written.
	w.Tags = append([]string{}, tags...)
	t.state.workers[workerID] = w
	return previous, nil
}

func (t *tx) SetWorkerNotes(_ context.Context, workerID, notes string) (string, error) {
	w, ok := t.state.workers[workerID]
	if !ok {
		return "", fmt.Errorf("set worker notes %s: %w", workerID, store.ErrNotFound)
	}
	previous := w.Notes
	w.Notes = notes
	t.state.workers[workerID] = w
	return previous, nil
}

func (t *tx) SetWorkerView(_ context.Context, workerID, tab, panel string) error {
	w, ok := t.state.workers[workerID]
	if !ok {
		return fmt.Errorf("set worker view %s: %w", workerID, store.ErrNotFound)
	}
	// Mirrors the CHECKs on workers.view_tab and view_panel (00011).
	if err := worker.CheckView(tab, panel); err != nil {
		return fmt.Errorf("set worker view %s: %w", workerID, err)
	}
	w.ViewTab, w.ViewPanel = tab, panel
	t.state.workers[workerID] = w
	return nil
}

func (t *tx) EndOpenSessions(_ context.Context, workerID string, reason worker.EndReason, at time.Time) ([]worker.Session, error) {
	var ended []worker.Session
	for _, id := range t.state.order {
		s := t.state.sessions[id]
		if s.WorkerID == workerID && s.Open() {
			ended = append(ended, s)
			t.end(&s, reason, at)
		}
	}
	return ended, nil
}

func (t *tx) InsertSession(_ context.Context, s worker.Session) error {
	if _, ok := t.state.workers[s.WorkerID]; !ok {
		return fmt.Errorf("insert session %s: unknown worker %s", s.ID, s.WorkerID)
	}
	if _, ok := t.state.sessions[s.ID]; ok {
		return fmt.Errorf("insert session %s: duplicate id", s.ID)
	}
	for _, other := range t.state.sessions {
		if other.WorkerID == s.WorkerID && other.Open() {
			return fmt.Errorf("insert session %s: worker %s already has open session %s", s.ID, s.WorkerID, other.ID)
		}
	}
	t.state.sessions[s.ID] = s
	t.state.order = append(t.state.order, s.ID)
	return nil
}

func (t *tx) GetSessionForUpdate(_ context.Context, id string) (worker.Session, error) {
	s, ok := t.state.sessions[id]
	if !ok {
		return worker.Session{}, store.ErrNotFound
	}
	return s, nil
}

func (t *tx) RecordHeartbeat(_ context.Context, id string, seq uint64, at time.Time) error {
	s, ok := t.state.sessions[id]
	if !ok || !s.Open() {
		return fmt.Errorf("record heartbeat: session %s is not open", id)
	}
	s.LastSequence = seq
	s.LastHeartbeatAt = at
	t.state.sessions[id] = s
	return nil
}

func (t *tx) EndSession(_ context.Context, id string, reason worker.EndReason, at time.Time) error {
	s, ok := t.state.sessions[id]
	if !ok || !s.Open() {
		return fmt.Errorf("end session: session %s is not open", id)
	}
	t.end(&s, reason, at)
	return nil
}

func (t *tx) end(s *worker.Session, reason worker.EndReason, at time.Time) {
	s.EndedAt = &at
	s.EndReason = reason
	t.state.sessions[s.ID] = *s
}

func (t *tx) OpenSessionsHeartbeatBefore(_ context.Context, cutoff time.Time) ([]worker.Session, error) {
	var out []worker.Session
	for _, id := range t.state.order {
		if s := t.state.sessions[id]; s.Open() && s.LastHeartbeatAt.Before(cutoff) {
			out = append(out, s)
		}
	}
	return out, nil
}

// startRequestID is the pattern migration 00007 checks a start request id
// against.
var startRequestID = regexp.MustCompile(`^treq_[0-9a-z]{26}$`)

func (t *tx) EnsureTerminalSession(_ context.Context, cs store.TerminalSessionRecord) (store.TerminalSessionRecord, bool, error) {
	if _, ok := t.state.workers[cs.WorkerID]; !ok {
		return store.TerminalSessionRecord{}, false, fmt.Errorf("ensure terminal session %s: unknown worker %s", cs.ID, cs.WorkerID)
	}
	for _, r := range t.state.terms {
		if r.WorkerID == cs.WorkerID && r.TmuxName == cs.TmuxName && r.Live() {
			return r, false, nil
		}
	}
	if _, ok := t.state.terms[cs.ID]; ok {
		return store.TerminalSessionRecord{}, false, fmt.Errorf("ensure terminal session %s: duplicate id", cs.ID)
	}
	// Mirrors the CHECK on terminal_sessions.start_request_id (00007).
	if cs.StartRequestID != "" && !startRequestID.MatchString(cs.StartRequestID) {
		return store.TerminalSessionRecord{}, false, fmt.Errorf("ensure terminal session %s: malformed start request id %q", cs.ID, cs.StartRequestID)
	}
	// Mirrors the CHECK on terminal_sessions.role (00008).
	if cs.Role != "" && cs.Role != store.RoleHome {
		return store.TerminalSessionRecord{}, false, fmt.Errorf("ensure terminal session %s: unknown role %q", cs.ID, cs.Role)
	}
	// Mirrors the CHECK on terminal_sessions.title (00011).
	if utf8.RuneCountInString(cs.Title) > MaxTitleRunes {
		return store.TerminalSessionRecord{}, false, fmt.Errorf("ensure terminal session %s: title too long", cs.ID)
	}
	// Keep times as store/postgres does: UTC, truncated to the microsecond.
	cs.StartedAt = pgTime(cs.StartedAt)
	t.state.terms[cs.ID] = cs
	return cs, true, nil
}

// MaxTitleRunes is the longest title migration 00011 allows.
const MaxTitleRunes = 60

func (t *tx) SetTerminalSessionTitle(_ context.Context, id, title string) (string, error) {
	r, ok := t.state.terms[id]
	if !ok {
		return "", fmt.Errorf("set terminal session title %s: %w", id, store.ErrNotFound)
	}
	if utf8.RuneCountInString(title) > MaxTitleRunes {
		return "", fmt.Errorf("set terminal session title %s: too long", id)
	}
	previous := r.Title
	r.Title = title
	t.state.terms[id] = r
	return previous, nil
}

func (t *tx) EndTerminalSession(_ context.Context, id string, at time.Time) error {
	r, ok := t.state.terms[id]
	if !ok || !r.Live() {
		return fmt.Errorf("terminal session %s: %w or already ended", id, store.ErrNotFound)
	}
	at = pgTime(at)
	r.EndedAt = &at
	t.state.terms[id] = r
	return nil
}

// pgTime normalises t the way a timestamptz round trip through pgx does:
// UTC, truncated (not rounded) to the microsecond.
func pgTime(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

func (t *tx) AppendEvents(_ context.Context, evts ...events.Event) error {
	for _, e := range evts {
		if e.SubjectSeq != 0 {
			return fmt.Errorf("append event %s: numbered events go through AppendExecutionEvents", e.ID)
		}
	}
	t.state.events = append(t.state.events, evts...)
	return nil
}
