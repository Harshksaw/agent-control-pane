package workers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
)

var (
	// ErrWorkerOnline refuses to remove a connected worker: stop ro-worker
	// on the machine, or revoke it, first (D-060).
	ErrWorkerOnline = errors.New("the worker is connected")
	// ErrExecutionsUnended refuses to remove a worker with an execution
	// that has not ended (D-060).
	ErrExecutionsUnended = errors.New("an execution on the worker has not ended")
)

// Remove hides one of accountID's offline workers from every owner-scoped
// read and revokes its credentials, keeping its rows and events (D-060).
// Another account's worker, an unknown one or one already removed is
// store.ErrNotFound. A worker the dashboard would show online is
// ErrWorkerOnline; one whose open session has gone stale is ended first,
// as expiry would. The caller also disconnects any connection and forgets
// what is kept of the worker in memory. Joining the worker again restores
// it.
func (s *Service) Remove(ctx context.Context, workerID, accountID string) error {
	if accountID == "" {
		return errNoAccount
	}
	now := s.clock.Now()
	var stale *worker.Session
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		r, err := tx.GetWorkerForUpdate(ctx, workerID)
		if err != nil {
			return err
		}
		if r.AccountID != accountID || r.RemovedAt != nil {
			return store.ErrNotFound
		}
		if worker.StatusAt(r.LatestSession, now, s.cfg.SessionTimeout) == worker.StatusOnline {
			return ErrWorkerOnline
		}
		if unended, err := tx.HasUnendedExecutions(ctx, workerID); err != nil {
			return err
		} else if unended {
			return ErrExecutionsUnended
		}
		if r.LatestSession != nil && r.LatestSession.Open() {
			if err := s.end(ctx, tx, *r.LatestSession, worker.EndHeartbeatTimeout, now); err != nil {
				return err
			}
			stale = r.LatestSession
		}
		if _, err := tx.SetWorkerRemoved(ctx, workerID, &now); err != nil {
			return err
		}
		if err := tx.RevokeWorkerCredentials(ctx, workerID, now); err != nil {
			return err
		}
		return tx.AppendEvents(ctx, events.New(events.WorkerRemoved, events.SubjectWorker, workerID, now, map[string]any{
			"account_id": accountID,
		}))
	})
	switch {
	case errors.Is(err, store.ErrNotFound), errors.Is(err, ErrWorkerOnline), errors.Is(err, ErrExecutionsUnended):
		return err
	case err != nil:
		return fmt.Errorf("remove worker %s: %w", workerID, err)
	}
	if stale != nil {
		s.logEnded(*stale, worker.EndHeartbeatTimeout)
	}
	s.log.Info("worker removed", slog.String(logging.WorkerID, workerID), slog.String("account_id", accountID))
	return nil
}
