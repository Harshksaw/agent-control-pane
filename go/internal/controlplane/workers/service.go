// Package workers is the control-plane module that owns worker registration,
// sessions and liveness. It is transport-agnostic: the WebSocket gateway (see
// workers/gateway) and tests both drive it through Service.
package workers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/clock"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ratelimit"
)

// ErrSessionEnded means the session no longer exists as a live session. The
// worker must reconnect and open a new one; it must not assume anything it
// owned through the old session is still its own.
var ErrSessionEnded = errors.New("worker session has ended")

// errNoAccount means a read that must be scoped to an account was given none.
var errNoAccount = errors.New("workers: no account to scope the read to")

// SupportedProtocols lists protocol versions in server preference order.
var SupportedProtocols = []string{worker.ProtocolV1}

// Config tunes liveness detection.
type Config struct {
	// HeartbeatInterval is how often workers are told to heartbeat.
	HeartbeatInterval time.Duration
	// SessionTimeout is how long a session may go without a heartbeat before
	// it is considered lost. Should be a few heartbeat intervals.
	SessionTimeout time.Duration
}

// Service implements worker lifecycle rules.
type Service struct {
	store store.Store
	clock clock.Clock
	cfg   Config
	log   *slog.Logger

	joinFails *ratelimit.Limiter // failed join-code exchanges per IP (join.go)
	connects  *connects          // pending connect requests (connect.go)
}

// NewService returns a Service.
func NewService(st store.Store, clk clock.Clock, cfg Config, log *slog.Logger) (*Service, error) {
	if cfg.HeartbeatInterval <= 0 || cfg.SessionTimeout <= cfg.HeartbeatInterval {
		return nil, fmt.Errorf("session timeout (%v) must exceed heartbeat interval (%v)", cfg.SessionTimeout, cfg.HeartbeatInterval)
	}
	return &Service{
		store: st, clock: clk, cfg: cfg, log: log,
		joinFails: ratelimit.New(maxFailedJoins, joinFailWindow),
		connects:  newConnects(),
	}, nil
}

// Welcome is the result of a successful Open.
type Welcome struct {
	SessionID         string
	ProtocolVersion   string
	HeartbeatInterval time.Duration
}

// Open validates a hello and opens a new session for the worker, ending any
// session it still had open (a reconnect supersedes the old connection).
func (s *Service) Open(ctx context.Context, h worker.Hello) (Welcome, error) {
	protocol, err := h.Validate(SupportedProtocols)
	if err != nil {
		return Welcome{}, err
	}
	now := s.clock.Now()
	sess := worker.Session{
		ID: ids.NewAt(ids.WorkerSession, now), WorkerID: h.WorkerID, ProtocolVersion: protocol,
		WorkerVersion: h.WorkerVersion, StartedAt: now, LastHeartbeatAt: now,
	}
	w := worker.Worker{
		ID: h.WorkerID, DisplayName: h.DisplayName, OS: h.OS, Architecture: h.Architecture,
		WorkerVersion: h.WorkerVersion, Capabilities: h.Capabilities,
		FirstSeenAt: now, LastConnectedAt: now,
	}

	var superseded []worker.Session
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		created, err := tx.UpsertWorker(ctx, w)
		if err != nil {
			return err
		}
		// The upsert holds the row lock, so a removal either committed
		// before it, and is seen here, or waits and sees this session
		// (D-060).
		if !created {
			r, err := tx.GetWorkerForUpdate(ctx, w.ID)
			if err != nil {
				return err
			}
			if r.RemovedAt != nil {
				return worker.ErrRemoved
			}
		}
		superseded, err = tx.EndOpenSessions(ctx, w.ID, worker.EndSuperseded, now)
		if err != nil {
			return err
		}
		if err := tx.InsertSession(ctx, sess); err != nil {
			return err
		}
		var evts []events.Event
		if created {
			evts = append(evts, events.New(events.WorkerRegistered, events.SubjectWorker, w.ID, now, map[string]any{
				"os": w.OS, "architecture": w.Architecture, "worker_version": w.WorkerVersion,
			}))
		}
		for _, old := range superseded {
			evts = append(evts, sessionEnded(old, worker.EndSuperseded, now))
		}
		evts = append(evts, events.New(events.WorkerSessionOpened, events.SubjectWorker, w.ID, now, map[string]any{
			"worker_session_id": sess.ID, "protocol_version": protocol, "worker_version": w.WorkerVersion,
		}))
		return tx.AppendEvents(ctx, evts...)
	})
	if err != nil {
		return Welcome{}, fmt.Errorf("open worker session: %w", err)
	}

	log := s.log.With(slog.String(logging.WorkerID, w.ID), slog.String(logging.WorkerSessionID, sess.ID))
	for _, old := range superseded {
		log.Info("worker session superseded", slog.String("superseded_session_id", old.ID))
	}
	log.Info("worker session opened", slog.String("protocol_version", protocol))
	return Welcome{SessionID: sess.ID, ProtocolVersion: protocol, HeartbeatInterval: s.cfg.HeartbeatInterval}, nil
}

// Heartbeat records liveness for a session.
//
// Duplicate or out-of-order sequence numbers are accepted without effect, so
// a retransmitted heartbeat is harmless. A heartbeat for a session that has
// ended, or that arrives after the session already timed out, returns
// ErrSessionEnded: an expired session is never revived, because work it owned
// may already have moved elsewhere.
func (s *Service) Heartbeat(ctx context.Context, sessionID string, seq uint64) error {
	now := s.clock.Now()
	var expired *worker.Session
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		sess, err := tx.GetSessionForUpdate(ctx, sessionID)
		if errors.Is(err, store.ErrNotFound) {
			return ErrSessionEnded
		}
		if err != nil {
			return err
		}
		if !sess.Open() {
			return ErrSessionEnded
		}
		if now.Sub(sess.LastHeartbeatAt) > s.cfg.SessionTimeout {
			if err := s.end(ctx, tx, sess, worker.EndHeartbeatTimeout, now); err != nil {
				return err
			}
			expired = &sess
			return nil
		}
		if seq <= sess.LastSequence {
			return nil
		}
		return tx.RecordHeartbeat(ctx, sessionID, seq, now)
	})
	if err != nil {
		return err
	}
	if expired != nil {
		s.logEnded(*expired, worker.EndHeartbeatTimeout)
		return ErrSessionEnded
	}
	return nil
}

// Close ends a session because its connection went away. Closing a session
// that has already ended is a no-op.
func (s *Service) Close(ctx context.Context, sessionID string, reason worker.EndReason) error {
	now := s.clock.Now()
	var closed *worker.Session
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		sess, err := tx.GetSessionForUpdate(ctx, sessionID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil || !sess.Open() {
			return err
		}
		closed = &sess
		return s.end(ctx, tx, sess, reason, now)
	})
	if err == nil && closed != nil {
		s.logEnded(*closed, reason)
	}
	return err
}

// ExpireStale ends every open session whose last heartbeat is older than the
// session timeout. It returns the number of sessions ended.
func (s *Service) ExpireStale(ctx context.Context) (int, error) {
	now := s.clock.Now()
	return s.endWhere(ctx, now.Add(-s.cfg.SessionTimeout), worker.EndHeartbeatTimeout, now)
}

// RecoverAfterRestart ends every open session. Called once at startup: a
// single control-plane instance holds all worker connections, so after a
// restart none of the recorded sessions can still be connected. Workers
// reconnect and open new sessions.
//
// This assumption must be revisited before running more than one
// control-plane instance (see docs/architecture/failure-model.md).
func (s *Service) RecoverAfterRestart(ctx context.Context) (int, error) {
	now := s.clock.Now()
	return s.endWhere(ctx, endOfTime, worker.EndControlPlaneRestart, now)
}

// endOfTime is later than any heartbeat, so a cutoff at it selects every open session.
var endOfTime = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)

func (s *Service) endWhere(ctx context.Context, cutoff time.Time, reason worker.EndReason, now time.Time) (int, error) {
	var ended []worker.Session
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		stale, err := tx.OpenSessionsHeartbeatBefore(ctx, cutoff)
		if err != nil {
			return err
		}
		for _, sess := range stale {
			if err := s.end(ctx, tx, sess, reason, now); err != nil {
				return err
			}
		}
		ended = stale
		return nil
	})
	if err != nil {
		return 0, err
	}
	for _, sess := range ended {
		s.logEnded(sess, reason)
	}
	return len(ended), nil
}

// RunExpiry calls ExpireStale every heartbeat interval until ctx ends.
func (s *Service) RunExpiry(ctx context.Context) {
	t := time.NewTicker(s.cfg.HeartbeatInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := s.ExpireStale(ctx); err != nil && ctx.Err() == nil {
				s.log.Error("expire stale worker sessions", slog.Any("error", err))
			}
		}
	}
}

func (s *Service) end(ctx context.Context, tx store.Tx, sess worker.Session, reason worker.EndReason, now time.Time) error {
	if err := tx.EndSession(ctx, sess.ID, reason, now); err != nil {
		return err
	}
	return tx.AppendEvents(ctx, sessionEnded(sess, reason, now))
}

func (s *Service) logEnded(sess worker.Session, reason worker.EndReason) {
	s.log.Info("worker session ended",
		slog.String(logging.WorkerID, sess.WorkerID),
		slog.String(logging.WorkerSessionID, sess.ID),
		slog.String("reason", string(reason)))
}

func sessionEnded(sess worker.Session, reason worker.EndReason, at time.Time) events.Event {
	return events.New(events.WorkerSessionEnded, events.SubjectWorker, sess.WorkerID, at, map[string]any{
		"worker_session_id": sess.ID, "reason": string(reason),
	})
}

// View is a worker as reported to API clients.
type View struct {
	Worker  worker.Worker
	Status  worker.Status
	Session *worker.Session // most recent session, open or not
}

// List returns the account's workers with derived status. An empty
// accountID is an error rather than every worker: the API always knows the
// caller, so a missing one is a bug that must not widen the answer.
func (s *Service) List(ctx context.Context, accountID string) ([]View, error) {
	if accountID == "" {
		return nil, errNoAccount
	}
	recs, err := s.store.ListWorkers(ctx, accountID)
	if err != nil {
		return nil, err
	}
	now := s.clock.Now()
	out := make([]View, len(recs))
	for i, r := range recs {
		out[i] = s.view(r, now)
	}
	return out, nil
}

// Get returns one of the account's workers with derived status. Another
// account's worker, an unclaimed one, and one asked for with no account are
// all store.ErrNotFound, so a worker's existence is never revealed.
func (s *Service) Get(ctx context.Context, id, accountID string) (View, error) {
	if accountID == "" {
		return View{}, store.ErrNotFound
	}
	r, err := s.store.GetWorker(ctx, id, accountID)
	if err != nil {
		return View{}, err
	}
	return s.view(r, s.clock.Now()), nil
}

// Update is a change to what the owner keeps on a worker: its name and
// icon (D-032), tags and notes (D-034). A nil field is left as it is; a
// pointer to the zero value ("", the zero Icon, an empty slice) clears it.
type Update struct {
	Name  *string
	Icon  *worker.Icon
	Tags  *[]string
	Notes *string
}

// Update applies u for the worker's owner and returns the worker as it is
// now. Any other account, or none, gets store.ErrNotFound. A field that
// fails validation is the domain's error for it (worker.ErrInvalidName,
// ErrInvalidIcon, ErrInvalidTag, ErrTooManyTags or ErrInvalidNotes), and
// nothing is changed. Each field that changes appends a ledger event; one
// set to the value it already had appends nothing.
func (s *Service) Update(ctx context.Context, workerID, accountID string, u Update) (View, error) {
	var name, icon, notes string
	var tags []string
	if u.Name != nil && *u.Name != "" {
		n, err := worker.NormalizeName(*u.Name)
		if err != nil {
			return View{}, err
		}
		name = n
	}
	if u.Icon != nil && *u.Icon != (worker.Icon{}) {
		if err := u.Icon.Validate(); err != nil {
			return View{}, err
		}
		icon = u.Icon.String()
	}
	if u.Tags != nil {
		t, err := worker.NormalizeTags(*u.Tags)
		if err != nil {
			return View{}, err
		}
		tags = t
	}
	if u.Notes != nil {
		n, err := worker.NormalizeNotes(*u.Notes)
		if err != nil {
			return View{}, err
		}
		notes = n
	}
	if _, err := s.Get(ctx, workerID, accountID); err != nil {
		return View{}, err
	}
	now := s.clock.Now()
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		var evts []events.Event
		if u.Name != nil {
			prev, err := tx.SetWorkerName(ctx, workerID, name)
			if err != nil {
				return err
			}
			if prev != name {
				evts = append(evts, events.New(events.WorkerRenamed, events.SubjectWorker, workerID, now, map[string]any{
					"account_id": accountID, "name": name,
				}))
			}
		}
		if u.Icon != nil {
			prev, err := tx.SetWorkerIcon(ctx, workerID, icon)
			if err != nil {
				return err
			}
			if prev != icon {
				evts = append(evts, events.New(events.WorkerIconChanged, events.SubjectWorker, workerID, now, map[string]any{
					"account_id": accountID, "icon": icon,
				}))
			}
		}
		if u.Tags != nil {
			prev, err := tx.SetWorkerTags(ctx, workerID, tags)
			if err != nil {
				return err
			}
			if !slices.Equal(prev, tags) {
				evts = append(evts, events.New(events.WorkerTagsChanged, events.SubjectWorker, workerID, now, map[string]any{
					"account_id": accountID, "tags": tags,
				}))
			}
		}
		if u.Notes != nil {
			prev, err := tx.SetWorkerNotes(ctx, workerID, notes)
			if err != nil {
				return err
			}
			// The text stays out of the ledger; its length says enough.
			if prev != notes {
				evts = append(evts, events.New(events.WorkerNotesChanged, events.SubjectWorker, workerID, now, map[string]any{
					"account_id": accountID, "length": utf8.RuneCountInString(notes),
				}))
			}
		}
		if len(evts) == 0 {
			return nil
		}
		return tx.AppendEvents(ctx, evts...)
	})
	if err != nil {
		return View{}, fmt.Errorf("update worker %s: %w", workerID, err)
	}
	return s.Get(ctx, workerID, accountID)
}

// SetView stores the owner's last selected tab and panel on the worker's
// page (D-078); empty clears each. It is a preference written often, so it
// is not recorded in the ledger. A worker the account does not own, or that
// was removed, is store.ErrNotFound.
func (s *Service) SetView(ctx context.Context, workerID, accountID, tab, panel string) error {
	if err := worker.CheckView(tab, panel); err != nil {
		return err
	}
	if _, err := s.Get(ctx, workerID, accountID); err != nil {
		return err
	}
	err := s.store.InTx(ctx, func(tx store.Tx) error { return tx.SetWorkerView(ctx, workerID, tab, panel) })
	if err != nil {
		return fmt.Errorf("set worker view %s: %w", workerID, err)
	}
	return nil
}

// RecordWorkerControl appends the ledger event typ for a command the owner
// gave a worker from the dashboard (D-056, D-057), such as
// worker.update_requested, with the account, the request id and extra in
// its payload; never a binary, a URL or the worker's reply.
func (s *Service) RecordWorkerControl(ctx context.Context, workerID, accountID, requestID string, typ events.Type, extra map[string]any) error {
	payload := map[string]any{"account_id": accountID, "request_id": requestID}
	for k, v := range extra {
		payload[k] = v
	}
	return s.RecordWorkerEvent(ctx, workerID, typ, payload)
}

// RecordWorkerEvent appends the ledger event typ about a worker with exactly
// this payload, for an event that records no more than that it happened, such
// as context.file_added (D-069).
func (s *Service) RecordWorkerEvent(ctx context.Context, workerID string, typ events.Type, payload map[string]any) error {
	now := s.clock.Now()
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		return tx.AppendEvents(ctx, events.New(typ, events.SubjectWorker, workerID, now, payload))
	})
	if err != nil {
		return fmt.Errorf("record %s for worker %s: %w", typ, workerID, err)
	}
	return nil
}

func (s *Service) view(r store.WorkerRecord, now time.Time) View {
	return View{Worker: r.Worker, Session: r.LatestSession, Status: worker.StatusAt(r.LatestSession, now, s.cfg.SessionTimeout)}
}
