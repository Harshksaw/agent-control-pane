package workers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/auth"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ratelimit"
)

// Joining a worker to an account (design §4.3): a signed-in person creates a
// one-time code, and ro-worker on the new machine exchanges it for the
// worker's long-term secret.

// JoinCodeTTL is how long a join code works.
const JoinCodeTTL = 15 * time.Minute

// The exchange is limited per IP like login: 10 failed attempts in 15 minutes.
const (
	maxFailedJoins = 10
	joinFailWindow = 15 * time.Minute
)

var (
	// ErrInvalidJoinCode means the code is unknown, used or expired. The three
	// are not told apart.
	ErrInvalidJoinCode = errors.New("join code is unknown, used or expired")
	// ErrWorkerOwnedElsewhere means the worker belongs to another account.
	// The code stays unused.
	ErrWorkerOwnedElsewhere = errors.New("worker belongs to another account")
	// ErrJoinRateLimited means the IP has failed too many exchanges lately.
	ErrJoinRateLimited = errors.New("too many failed join attempts; try again later")
	// ErrWorkerUnauthenticated means a connecting worker presented no live
	// credential: none, an unknown one, or a revoked one.
	ErrWorkerUnauthenticated = errors.New("worker credential refused")
)

// JoinCode is a new code, shown to the person once as XXXX-XXXX.
type JoinCode struct {
	Code      string
	ExpiresAt time.Time
}

// CreateJoinCode issues a code that joins one worker to accountID.
func (s *Service) CreateJoinCode(ctx context.Context, accountID string) (JoinCode, error) {
	if accountID == "" {
		return JoinCode{}, errNoAccount
	}
	return s.issueJoinCode(ctx, accountID, nil)
}

// issueJoinCode stores a new code for accountID, with the events withEvents
// returns for it, if any, in the same transaction.
func (s *Service) issueJoinCode(ctx context.Context, accountID string, withEvents func(joinCodeID string, now time.Time) []events.Event) (JoinCode, error) {
	now := s.clock.Now()
	code, hash := auth.NewJoinCode()
	jc := store.JoinCode{ID: ids.NewAt(ids.JoinCode, now), AccountID: accountID, CodeHash: hash, CreatedAt: now, ExpiresAt: now.Add(JoinCodeTTL)}
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		if err := tx.InsertJoinCode(ctx, jc); err != nil {
			return err
		}
		if withEvents == nil {
			return nil
		}
		return tx.AppendEvents(ctx, withEvents(jc.ID, now)...)
	})
	if err != nil {
		return JoinCode{}, fmt.Errorf("create join code: %w", err)
	}
	return JoinCode{Code: code, ExpiresAt: jc.ExpiresAt}, nil
}

// JoinRequest is what ro-worker sends with the code: its own identity.
type JoinRequest struct {
	Code         string
	WorkerID     string
	DisplayName  string
	OS           string
	Architecture string
}

// Joined is the result of a join. Secret goes to the worker once and is never
// stored.
type Joined struct {
	WorkerID  string
	AccountID string
	Secret    string
}

// Join exchanges a code for the worker's secret. In one transaction it
// records the worker, uses the code, makes the code's account the worker's
// owner, revokes any older credential and stores the new one. Rejoining a
// worker the account already owns therefore rotates its secret, which is how
// a worker that lost its credential file is repaired.
//
// A bad request returns the worker package's validation errors. A failed
// exchange (ErrInvalidJoinCode) counts against ip; once ip has too many,
// every exchange from it is ErrJoinRateLimited for a while. Each exchange
// counts before the code is checked and is handed back unless it failed
// that way, so parallel guesses cannot slip past the limit.
func (s *Service) Join(ctx context.Context, req JoinRequest, ip string) (Joined, error) {
	if !ids.Valid(ids.Worker, req.WorkerID) {
		return Joined{}, worker.ErrInvalidWorkerID
	}
	if req.OS == "" || req.Architecture == "" {
		return Joined{}, worker.ErrMissingPlatform
	}
	now := s.clock.Now()
	key := ratelimit.IPKey(ip)
	if !s.joinFails.Reserve(now, key) {
		return Joined{}, ErrJoinRateLimited
	}
	code, err := auth.NormalizeJoinCode(req.Code)
	if err != nil {
		return Joined{}, ErrInvalidJoinCode
	}

	secret, secretHash := auth.NewToken(auth.WorkerSecretPrefix)
	cred := store.WorkerCredential{ID: ids.NewAt(ids.WorkerCredential, now), WorkerID: req.WorkerID, SecretHash: secretHash, CreatedAt: now}
	var accountID string
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		// A new worker gets a random name and icon (D-032); the store
		// applies them only when it creates the row, so a re-join keeps
		// whatever the owner chose.
		w := worker.Worker{
			ID: req.WorkerID, DisplayName: req.DisplayName, OS: req.OS, Architecture: req.Architecture,
			Name: worker.RandomName(), Icon: worker.RandomIcon().String(),
			FirstSeenAt: now, LastConnectedAt: now,
		}
		created, err := tx.UpsertWorker(ctx, w)
		if err != nil {
			return err
		}
		jc, err := tx.UseJoinCode(ctx, auth.HashToken(code), now, w.ID)
		if errors.Is(err, store.ErrNotFound) {
			return ErrInvalidJoinCode
		}
		if err != nil {
			return err
		}
		switch err := tx.ClaimWorker(ctx, w.ID, jc.AccountID); {
		case errors.Is(err, store.ErrForbidden):
			return ErrWorkerOwnedElsewhere
		case err != nil:
			return err
		}
		// Joining is the owner's own act, so it brings back a worker they
		// removed, with its history (D-060).
		wasRemoved, err := tx.SetWorkerRemoved(ctx, w.ID, nil)
		if err != nil {
			return err
		}
		if err := tx.RevokeWorkerCredentials(ctx, w.ID, now); err != nil {
			return err
		}
		if err := tx.InsertWorkerCredential(ctx, cred); err != nil {
			return err
		}
		accountID = jc.AccountID
		var evts []events.Event
		if created {
			evts = append(evts, events.New(events.WorkerRegistered, events.SubjectWorker, w.ID, now, map[string]any{
				"os": w.OS, "architecture": w.Architecture, "worker_version": w.WorkerVersion,
			}))
		}
		joined := map[string]any{"account_id": jc.AccountID, "join_code_id": jc.ID, "worker_credential_id": cred.ID}
		if wasRemoved {
			joined["was_removed"] = true
		}
		evts = append(evts, events.New(events.WorkerJoined, events.SubjectWorker, w.ID, now, joined))
		return tx.AppendEvents(ctx, evts...)
	})
	if !errors.Is(err, ErrInvalidJoinCode) {
		s.joinFails.Refund(now, key)
	}
	switch {
	case errors.Is(err, ErrInvalidJoinCode), errors.Is(err, ErrWorkerOwnedElsewhere):
		return Joined{}, err
	case err != nil:
		return Joined{}, fmt.Errorf("join worker %s: %w", req.WorkerID, err)
	}
	s.log.Info("worker joined", slog.String(logging.WorkerID, req.WorkerID), slog.String("account_id", accountID))
	return Joined{WorkerID: req.WorkerID, AccountID: accountID, Secret: secret}, nil
}

// Revoke revokes the worker's credential, so it can no longer connect until
// it joins again. Only the owner may: any other account, or none, gets
// store.ErrNotFound. The caller also disconnects the worker's live
// connection.
func (s *Service) Revoke(ctx context.Context, workerID, accountID string) error {
	if _, err := s.Get(ctx, workerID, accountID); err != nil {
		return err
	}
	now := s.clock.Now()
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		if err := tx.RevokeWorkerCredentials(ctx, workerID, now); err != nil {
			return err
		}
		return tx.AppendEvents(ctx, events.New(events.WorkerCredentialRevoked, events.SubjectWorker, workerID, now, map[string]any{
			"account_id": accountID,
		}))
	})
	if err != nil {
		return fmt.Errorf("revoke worker %s: %w", workerID, err)
	}
	s.log.Info("worker credential revoked", slog.String(logging.WorkerID, workerID), slog.String("account_id", accountID))
	return nil
}

// AuthenticateWorker returns the worker that secret belongs to, if it is a
// live credential, and records that it was used. The gateway calls it once
// per connection, before the upgrade.
func (s *Service) AuthenticateWorker(ctx context.Context, secret string) (string, error) {
	if !strings.HasPrefix(secret, auth.WorkerSecretPrefix) {
		return "", ErrWorkerUnauthenticated
	}
	c, err := s.store.GetLiveWorkerCredentialByHash(ctx, auth.HashToken(secret))
	if errors.Is(err, store.ErrNotFound) {
		return "", ErrWorkerUnauthenticated
	}
	if err != nil {
		return "", fmt.Errorf("authenticate worker: %w", err)
	}
	now := s.clock.Now()
	err = s.store.InTx(ctx, func(tx store.Tx) error { return tx.TouchWorkerCredential(ctx, c.ID, now) })
	if errors.Is(err, store.ErrNotFound) {
		return "", ErrWorkerUnauthenticated // revoked since the lookup
	}
	if err != nil {
		return "", fmt.Errorf("authenticate worker %s: %w", c.WorkerID, err)
	}
	return c.WorkerID, nil
}

// CheckWorkerCredential reports whether secret is still a live credential,
// as ErrWorkerUnauthenticated if not. Unlike AuthenticateWorker it records
// nothing.
func (s *Service) CheckWorkerCredential(ctx context.Context, secret string) error {
	_, err := s.store.GetLiveWorkerCredentialByHash(ctx, auth.HashToken(secret))
	if errors.Is(err, store.ErrNotFound) {
		return ErrWorkerUnauthenticated
	}
	return err
}
