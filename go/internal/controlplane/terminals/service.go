// Package terminals is the control-plane module that owns terminal sessions:
// one long-lived interactive terminal per worker and tmux name (see
// docs/architecture/state-model.md). It answers a worker's SessionAnnounce
// with the session's id, and records exits and input byte counts. Terminal
// output is never stored; tmux owns the scrollback.
//
// The browser side lives here too: the viewer hub (hub.go), the bridge that
// carries worker messages to viewers and viewer input to workers (bridge.go),
// the binary frames a tab speaks (wire.go), the stream endpoint (stream.go)
// and the discovery endpoint (routes.go).
package terminals

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"unicode/utf8"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/clock"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
)

// ErrAgentMismatch means a live session already exists under the tmux name
// and runs a different agent. A session's agent is fixed when it is created:
// changing RO_AGENT under a running session must not relabel it.
var ErrAgentMismatch = errors.New("terminal session runs a different agent")

// ErrRoleMismatch means a live session already exists under the tmux name
// with another role: an extra slot an older worker named ro-home is not the
// Home slot, nor the other way round (D-046).
var ErrRoleMismatch = errors.New("terminal session has a different role")

// HomeTmuxName is the Home slot's tmux session (D-046). A session with role
// home has this name and no other.
const HomeTmuxName = "ro-home"

// statusRunning is the status of a newly created session.
const statusRunning = "running"

// Service implements terminal session rules.
type Service struct {
	store store.Store
	clock clock.Clock
	log   *slog.Logger
}

// New returns a Service.
func New(st store.Store, clk clock.Clock, log *slog.Logger) *Service {
	return &Service{store: st, clock: clk, log: log}
}

// Ensure returns the live session for the worker's tmux name, creating it if
// there is none. The row and its terminal_session.started event commit
// together. It returns an error wrapping ErrAgentMismatch when the live
// session runs a different agent.
func (s *Service) Ensure(ctx context.Context, workerID, tmuxName, agentType, workspaceDir string) (store.TerminalSessionRecord, error) {
	rec, _, err := s.ensure(ctx, Announced{WorkerID: workerID, TmuxName: tmuxName, AgentType: agentType, WorkspaceDir: workspaceDir})
	return rec, err
}

// Announced is a worker's announce of the session in one of its tmux
// sessions.
type Announced struct {
	WorkerID, TmuxName, AgentType, WorkspaceDir string
	// ReplacesSessionID is the session a SessionStart ended in this tmux
	// session (D-035). If it is still live it ends in the same transaction
	// that creates the new one, so the order in which the worker's exit
	// report arrives does not matter.
	ReplacesSessionID string
	// StartRequestID is the SessionStart that started it, if any. A new row
	// records it (D-051) when it is a well-formed treq_ id; an existing row
	// keeps the one it was created with.
	StartRequestID string
	// Role is store.RoleHome for the Home slot (D-046), else "".
	Role string
}

// ensure is Ensure, ending a replaced session first. ended is the session
// this transaction ended, or "": one whose exit was recorded first, or that
// the worker may not replace, is not ended here.
func (s *Service) ensure(ctx context.Context, a Announced) (rec store.TerminalSessionRecord, ended string, err error) {
	workerID, tmuxName, agentType, workspaceDir := a.WorkerID, a.TmuxName, a.AgentType, a.WorkspaceDir
	replaced := s.replaceable(ctx, a)
	now := s.clock.Now()
	candidate := store.TerminalSessionRecord{
		ID: ids.NewAt(ids.TerminalSession, now), WorkerID: workerID, TmuxName: tmuxName,
		AgentType: agentType, WorkspaceDir: workspaceDir, Status: statusRunning,
		StartRequestID: storedRequestID(a.StartRequestID), Role: a.Role,
		Title: s.carriedTitle(ctx, a), StartedAt: now,
	}
	var (
		got     store.TerminalSessionRecord
		created bool
	)
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		ended = ""
		if replaced != "" {
			switch err := tx.EndTerminalSession(ctx, replaced, now); {
			case errors.Is(err, store.ErrNotFound):
				// Its exit was recorded first.
			case err != nil:
				return err
			default:
				ended = replaced
				if err := tx.AppendEvents(ctx, events.New(events.TerminalSessionExited, events.SubjectTerminalSession, replaced, now,
					map[string]any{"reason": "replaced", "start_request_id": a.StartRequestID})); err != nil {
					return err
				}
			}
		}
		var err error
		got, created, err = tx.EnsureTerminalSession(ctx, candidate)
		if err != nil {
			return err
		}
		if !created {
			if got.AgentType != agentType {
				return fmt.Errorf("%w: tmux session %q runs %q, not %q",
					ErrAgentMismatch, tmuxName, got.AgentType, agentType)
			}
			if got.Role != a.Role {
				return fmt.Errorf("%w: tmux session %q has role %q, not %q", ErrRoleMismatch, tmuxName, got.Role, a.Role)
			}
			return nil
		}
		payload := map[string]any{
			"worker_id": workerID, "tmux_name": tmuxName, "agent_type": agentType, "workspace_dir": workspaceDir,
		}
		if a.StartRequestID != "" {
			payload["start_request_id"] = a.StartRequestID
		}
		if a.Role != "" {
			payload["role"] = a.Role
		}
		return tx.AppendEvents(ctx, events.New(events.TerminalSessionStarted, events.SubjectTerminalSession, got.ID, now, payload))
	})
	if err != nil {
		return store.TerminalSessionRecord{}, "", err
	}
	if created {
		s.log.Info("terminal session started",
			slog.String(logging.WorkerID, workerID), slog.String(logging.TerminalSessionID, got.ID),
			slog.String("tmux_name", tmuxName), slog.String("agent_type", agentType), slog.String("role", a.Role))
	}
	return got, ended, nil
}

// storedRequestID is the start request id a new row records: id if it is
// a well-formed treq_ id, else "". The control plane names every request
// itself, so anything else is not one of its requests, and the API promises
// an empty or well-formed value.
func storedRequestID(id string) string {
	if ids.Valid(ids.TerminalRequest, id) {
		return id
	}
	return ""
}

// replaceable returns a.ReplacesSessionID if it names a live session of
// the same worker and tmux name, else "": a worker may end only its own
// session in the slot it announces.
func (s *Service) replaceable(ctx context.Context, a Announced) string {
	if a.ReplacesSessionID == "" {
		return ""
	}
	rec, err := s.store.GetTerminalSession(ctx, a.ReplacesSessionID)
	if err != nil || !rec.Live() || rec.WorkerID != a.WorkerID || rec.TmuxName != a.TmuxName {
		return ""
	}
	return rec.ID
}

// carriedTitle is the owner's name for the tab (D-078) that a new row in
// a's slot takes over: the title of the session a.ReplacesSessionID names,
// if it is the same worker's and tmux name's, live or already ended (a
// restart's exit report may arrive first). A new start in a slot names no
// session it replaces, so it starts with none.
func (s *Service) carriedTitle(ctx context.Context, a Announced) string {
	if a.ReplacesSessionID == "" {
		return ""
	}
	rec, err := s.store.GetTerminalSession(ctx, a.ReplacesSessionID)
	if err != nil || rec.WorkerID != a.WorkerID || rec.TmuxName != a.TmuxName {
		return ""
	}
	return rec.Title
}

// Announce answers a worker's SessionAnnounce. It returns no error because
// the reply is what goes back to the worker: a refusal says why, and internal
// errors are logged and reported with a generic detail.
func (s *Service) Announce(ctx context.Context, workerID string, a *workerv1.SessionAnnounce) *workerv1.SessionAssigned {
	reply, _ := s.announce(ctx, workerID, a)
	return reply
}

// announce is Announce, also returning the session it ended, if any.
func (s *Service) announce(ctx context.Context, workerID string, a *workerv1.SessionAnnounce) (*workerv1.SessionAssigned, string) {
	if a.GetTmuxName() == "" || a.GetAgentType() == "" {
		return &workerv1.SessionAssigned{
			Refusal:  workerv1.SessionAssigned_REFUSAL_INVALID,
			Detail:   "session announce needs tmux_name and agent_type",
			TmuxName: a.GetTmuxName(),
		}, ""
	}
	// The gateway clears the role on a connection without home_agent.
	role := ""
	if a.GetRole() == workerv1.SessionRole_SESSION_ROLE_HOME {
		if a.GetTmuxName() != HomeTmuxName {
			return &workerv1.SessionAssigned{
				Refusal:  workerv1.SessionAssigned_REFUSAL_INVALID,
				Detail:   "the Home slot's tmux session is " + HomeTmuxName,
				TmuxName: a.GetTmuxName(),
			}, ""
		}
		role = store.RoleHome
	}
	rec, ended, err := s.ensure(ctx, Announced{
		WorkerID: workerID, TmuxName: a.GetTmuxName(), AgentType: a.GetAgentType(), WorkspaceDir: a.GetWorkspaceDir(),
		ReplacesSessionID: a.GetReplacesSessionId(), StartRequestID: a.GetStartRequestId(), Role: role,
	})
	switch {
	case errors.Is(err, ErrAgentMismatch):
		return &workerv1.SessionAssigned{Refusal: workerv1.SessionAssigned_REFUSAL_AGENT_MISMATCH, Detail: err.Error(), TmuxName: a.GetTmuxName()}, ""
	case errors.Is(err, ErrRoleMismatch):
		return &workerv1.SessionAssigned{Refusal: workerv1.SessionAssigned_REFUSAL_INVALID, Detail: err.Error(), TmuxName: a.GetTmuxName()}, ""
	case err != nil:
		s.log.Error("session announce failed", slog.String(logging.WorkerID, workerID),
			slog.String("tmux_name", a.GetTmuxName()), slog.Any("error", err))
		return &workerv1.SessionAssigned{
			Refusal:  workerv1.SessionAssigned_REFUSAL_INVALID,
			Detail:   "the control plane could not record the session",
			TmuxName: a.GetTmuxName(),
		}, ""
	}
	return &workerv1.SessionAssigned{SessionId: rec.ID, TmuxName: a.GetTmuxName()}, ended
}

// RecordExit ends a live session and appends terminal_session.exited in the
// same transaction. Reporting the exit of an already ended session is not an
// error and writes nothing, since a worker may report it again after a
// reconnect. An unknown session returns an error wrapping store.ErrNotFound.
func (s *Service) RecordExit(ctx context.Context, sessionID string) error {
	now := s.clock.Now()
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		if err := tx.EndTerminalSession(ctx, sessionID, now); err != nil {
			return err
		}
		return tx.AppendEvents(ctx, events.New(events.TerminalSessionExited, events.SubjectTerminalSession, sessionID, now, nil))
	})
	if errors.Is(err, store.ErrNotFound) {
		rec, getErr := s.store.GetTerminalSession(ctx, sessionID)
		if getErr == nil && !rec.Live() {
			return nil
		}
	}
	if err != nil {
		return fmt.Errorf("record terminal session exit: %w", err)
	}
	s.log.Info("terminal session exited", slog.String(logging.TerminalSessionID, sessionID))
	return nil
}

// RecordInput appends terminal_session.input_sent carrying only the number
// of bytes. Input bytes are never persisted: they can hold secrets typed at a
// prompt. A negative count is a caller bug and is rejected.
func (s *Service) RecordInput(ctx context.Context, sessionID string, n int) error {
	if n < 0 {
		return fmt.Errorf("record terminal input: negative byte count %d", n)
	}
	now := s.clock.Now()
	return s.store.InTx(ctx, func(tx store.Tx) error {
		return tx.AppendEvents(ctx, events.New(events.TerminalSessionInputSent, events.SubjectTerminalSession, sessionID, now,
			map[string]any{"bytes": n}))
	})
}

// List returns a worker's terminal sessions, live and ended, newest first.
func (s *Service) List(ctx context.Context, workerID string) ([]store.TerminalSessionRecord, error) {
	return s.store.ListTerminalSessions(ctx, workerID)
}

// Get returns one terminal session. An unknown session returns an error
// wrapping store.ErrNotFound.
func (s *Service) Get(ctx context.Context, sessionID string) (store.TerminalSessionRecord, error) {
	return s.store.GetTerminalSession(ctx, sessionID)
}

// ListOwned is List for a browser: the worker must belong to accountID. An
// unknown worker, another account's, an unclaimed one, or an empty accountID
// returns an error wrapping store.ErrNotFound, so they all look alike.
func (s *Service) ListOwned(ctx context.Context, workerID, accountID string) ([]store.TerminalSessionRecord, error) {
	if err := s.checkOwner(ctx, workerID, accountID); err != nil {
		return nil, err
	}
	return s.List(ctx, workerID)
}

// Rename sets the owner's name for a session's tab (D-078), or clears it
// when title is empty, and returns the session as stored. A live or ended
// session can be renamed. The ledger records the name's length, never its
// text. Errors: ErrInvalidTitle, or store.ErrNotFound for a session the
// account does not own.
func (s *Service) Rename(ctx context.Context, sessionID, accountID, title string) (store.TerminalSessionRecord, error) {
	title, err := NormalizeTitle(title)
	if err != nil {
		return store.TerminalSessionRecord{}, err
	}
	if _, err := s.GetOwned(ctx, sessionID, accountID); err != nil {
		return store.TerminalSessionRecord{}, err
	}
	now := s.clock.Now()
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		prev, err := tx.SetTerminalSessionTitle(ctx, sessionID, title)
		if err != nil || prev == title {
			return err
		}
		return tx.AppendEvents(ctx, events.New(events.TerminalSessionRenamed, events.SubjectTerminalSession, sessionID, now,
			map[string]any{"account_id": accountID, "length": utf8.RuneCountInString(title)}))
	})
	if err != nil {
		return store.TerminalSessionRecord{}, fmt.Errorf("rename terminal session %s: %w", sessionID, err)
	}
	return s.Get(ctx, sessionID)
}

// GetOwned is Get for a browser: the session's worker must belong to
// accountID, with the same errors as ListOwned.
func (s *Service) GetOwned(ctx context.Context, sessionID, accountID string) (store.TerminalSessionRecord, error) {
	rec, err := s.Get(ctx, sessionID)
	if err != nil {
		return store.TerminalSessionRecord{}, err
	}
	if err := s.checkOwner(ctx, rec.WorkerID, accountID); err != nil {
		return store.TerminalSessionRecord{}, err
	}
	return rec, nil
}

// checkOwner returns nil only if accountID owns the worker. The store reads
// an empty accountID as "any account", so it is refused here first.
func (s *Service) checkOwner(ctx context.Context, workerID, accountID string) error {
	if accountID == "" {
		return fmt.Errorf("worker %s: no account: %w", workerID, store.ErrNotFound)
	}
	_, err := s.store.GetWorker(ctx, workerID, accountID)
	return err
}

// WorkerOf returns the id of the worker that owns the session, so a browser
// can be routed to it. An unknown session returns an error wrapping
// store.ErrNotFound.
func (s *Service) WorkerOf(ctx context.Context, sessionID string) (string, error) {
	rec, err := s.store.GetTerminalSession(ctx, sessionID)
	if err != nil {
		return "", err
	}
	return rec.WorkerID, nil
}
