// Package workers is the control-plane module that owns worker registration
// and session liveness. Transports (the WebSocket handler) translate wire
// messages into calls on Service; Service turns them into store transactions
// that write state and ledger events together.
package workers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/clock"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
)

// Heartbeat errors. Both mean the connection should be closed.
var (
	// ErrSessionEnded: the session was already ended (superseded, timed out).
	ErrSessionEnded = errors.New("worker session has ended")
	// ErrStaleSequence: the sequence did not increase (duplicate or replay).
	ErrStaleSequence = errors.New("heartbeat sequence did not increase")
)

// HelloError wraps a hello the control plane refuses. Anything else returned
// by Open is an internal failure.
type HelloError struct{ Err error }

func (e *HelloError) Error() string { return "invalid hello: " + e.Err.Error() }
func (e *HelloError) Unwrap() error { return e.Err }

// Service manages workers and their sessions.
type Service struct {
	Store store.Store
	Clock clock.Clock
	Log   *slog.Logger
	// SessionTimeout is how long an open session may go without a heartbeat
	// before Sweep ends it.
	SessionTimeout time.Duration
}

// ServerProtocolVersions lists the protocol versions this control plane
// speaks, in preference order.
var ServerProtocolVersions = []string{worker.ProtocolV1}

// Open registers (or refreshes) the worker and opens a new session for it,
// superseding any session the worker still has open.
func (s *Service) Open(ctx context.Context, h worker.Hello) (worker.Session, error) {
	proto, err := h.Validate(ServerProtocolVersions)
	if err != nil {
		return worker.Session{}, &HelloError{err}
	}
	now := s.Clock.Now()
	sess := worker.Session{
		ID:              ids.NewAt(ids.WorkerSession, now),
		WorkerID:        h.WorkerID,
		ProtocolVersion: proto,
		WorkerVersion:   h.WorkerVersion,
		StartedAt:       now,
		LastHeartbeatAt: now,
	}
	var superseded []worker.Session
	err = s.Store.InTx(ctx, func(tx store.Tx) error {
		created, err := tx.UpsertWorker(ctx, worker.Worker{
			ID: h.WorkerID, DisplayName: h.DisplayName, OS: h.OS, Architecture: h.Architecture,
			WorkerVersion: h.WorkerVersion, Capabilities: h.Capabilities,
			FirstSeenAt: now, LastConnectedAt: now,
		})
		if err != nil {
			return err
		}
		var evts []events.Event
		if created {
			evts = append(evts, events.New(events.WorkerRegistered, events.SubjectWorker, h.WorkerID, now, map[string]any{
				"display_name": h.DisplayName, "os": h.OS, "architecture": h.Architecture,
				"worker_version": h.WorkerVersion,
			}))
		}
		// UpsertWorker holds the worker's row lock, so no concurrent hello can
		// open a session between this and InsertSession.
		superseded, err = tx.EndOpenSessions(ctx, h.WorkerID, worker.EndSuperseded, now)
		if err != nil {
			return err
		}
		for _, old := range superseded {
			evts = append(evts, sessionEnded(old, worker.EndSuperseded, now))
		}
		if err := tx.InsertSession(ctx, sess); err != nil {
			return err
		}
		evts = append(evts, events.New(events.WorkerSessionOpened, events.SubjectWorker, h.WorkerID, now, map[string]any{
			"worker_session_id": sess.ID, "protocol_version": proto, "worker_version": h.WorkerVersion,
		}))
		return tx.AppendEvents(ctx, evts...)
	})
	if err != nil {
		return worker.Session{}, fmt.Errorf("open session: %w", err)
	}
	log := s.Log.With(slog.String(logging.WorkerID, h.WorkerID), slog.String(logging.WorkerSessionID, sess.ID))
	for _, old := range superseded {
		log.Info("worker session superseded", slog.String("superseded_session_id", old.ID))
	}
	log.Info("worker session opened", slog.String("protocol_version", proto), slog.String("worker_version", h.WorkerVersion))
	return sess, nil
}

// Heartbeat records a heartbeat on an open session. seq must be greater than
// the last one seen; gaps are allowed (a lost frame is not an error).
func (s *Service) Heartbeat(ctx context.Context, sessionID string, seq uint64) error {
	now := s.Clock.Now()
	return s.Store.InTx(ctx, func(tx store.Tx) error {
		sess, err := tx.GetSessionForUpdate(ctx, sessionID)
		if err != nil {
			return err
		}
		if !sess.Open() {
			return ErrSessionEnded
		}
		if seq <= sess.LastSequence {
			return fmt.Errorf("%w: got %d after %d", ErrStaleSequence, seq, sess.LastSequence)
		}
		return tx.RecordHeartbeat(ctx, sessionID, seq, now)
	})
}

// End ends the session for reason. Ending a session that has already ended
// (for example, one that was superseded) is not an error and changes nothing.
func (s *Service) End(ctx context.Context, sessionID string, reason worker.EndReason) error {
	now := s.Clock.Now()
	var ended *worker.Session
	err := s.Store.InTx(ctx, func(tx store.Tx) error {
		sess, err := tx.GetSessionForUpdate(ctx, sessionID)
		if err != nil {
			return err
		}
		if !sess.Open() {
			return nil
		}
		if err := tx.EndSession(ctx, sessionID, reason, now); err != nil {
			return err
		}
		ended = &sess
		return tx.AppendEvents(ctx, sessionEnded(sess, reason, now))
	})
	if err != nil {
		return fmt.Errorf("end session: %w", err)
	}
	if ended != nil {
		s.Log.Info("worker session ended",
			slog.String(logging.WorkerID, ended.WorkerID), slog.String(logging.WorkerSessionID, sessionID),
			slog.String("reason", string(reason)))
	}
	return nil
}

// Sweep ends every open session that has not heartbeated within
// SessionTimeout and returns how many it ended.
func (s *Service) Sweep(ctx context.Context) (int, error) {
	now := s.Clock.Now()
	return s.endStale(ctx, now.Add(-s.SessionTimeout), worker.EndHeartbeatTimeout, now)
}

// RecoverAfterRestart ends every session still open from before this process
// started: their connections died with the previous process, and nothing can
// tell whether the worker is still there until it reconnects.
//
// It assumes a single control-plane instance. With several, it would end
// sessions that are live on another instance.
func (s *Service) RecoverAfterRestart(ctx context.Context) (int, error) {
	now := s.Clock.Now()
	// Every heartbeat timestamp was written by a control-plane clock before
	// now, so a cutoff just past now selects every open session.
	return s.endStale(ctx, now.Add(time.Second), worker.EndControlPlaneRestart, now)
}

func (s *Service) endStale(ctx context.Context, cutoff time.Time, reason worker.EndReason, now time.Time) (int, error) {
	var stale []worker.Session
	err := s.Store.InTx(ctx, func(tx store.Tx) error {
		var err error
		stale, err = tx.OpenSessionsHeartbeatBefore(ctx, cutoff)
		if err != nil {
			return err
		}
		evts := make([]events.Event, 0, len(stale))
		for _, sess := range stale {
			if err := tx.EndSession(ctx, sess.ID, reason, now); err != nil {
				return err
			}
			evts = append(evts, sessionEnded(sess, reason, now))
		}
		return tx.AppendEvents(ctx, evts...)
	})
	if err != nil {
		return 0, fmt.Errorf("end stale sessions: %w", err)
	}
	for _, sess := range stale {
		s.Log.Info("worker session ended",
			slog.String(logging.WorkerID, sess.WorkerID), slog.String(logging.WorkerSessionID, sess.ID),
			slog.String("reason", string(reason)), slog.Time("last_heartbeat_at", sess.LastHeartbeatAt))
	}
	return len(stale), nil
}

func sessionEnded(s worker.Session, reason worker.EndReason, at time.Time) events.Event {
	return events.New(events.WorkerSessionEnded, events.SubjectWorker, s.WorkerID, at, map[string]any{
		"worker_session_id": s.ID, "reason": string(reason),
	})
}
