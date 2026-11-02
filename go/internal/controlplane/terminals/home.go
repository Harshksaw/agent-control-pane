package terminals

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
)

// The Home agent's requests (D-046, spec §4.6). The worker sends each
// open_agent, end_agent and request_status as a HomeCommand, and the
// control plane answers each with one HomeCommandResult. An open is checked
// and sent exactly as the owner's own start. An end waits, in memory, for
// the owner's Allow or Deny, for confirmFor. What became of each request is
// kept for outcomeFor, for request_status; a control plane restart forgets
// it, and request_status then answers that it has no record.

const (
	// confirmFor is how long an end waits for the owner's answer.
	confirmFor = 5 * time.Minute
	// outcomeFor is how long request_status can tell what became of a
	// request, and maxOutcomes how many it keeps per worker.
	outcomeFor  = time.Hour
	maxOutcomes = 64
	// homeAsksPerMinute bounds a worker's opens and ends.
	homeAsksPerMinute = 10
	// maxEndReason is the most characters of an end's reason the owner is
	// shown; a longer one is cut.
	maxEndReason = 200
)

// Home request states, as HomeCommandResult names them, for a request that
// is over.
const (
	homeDone    = "done"
	homeRefused = "refused"
	homeDenied  = "denied"
	homeExpired = "expired"
)

// outcome is what became of a Home request.
type outcome struct {
	id, state, reason, detail, sessionID string
	at                                   time.Time
}

// homeCommand answers one HomeCommand. Every command gets exactly one
// result, which carries its request id.
func (c *Commands) homeCommand(ctx context.Context, workerID string, cmd *workerv1.HomeCommand) {
	res := c.homeResult(ctx, workerID, cmd)
	res.RequestId = cmd.GetRequestId()
	err := c.reg.Send(workerID, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_HomeCommandResult{HomeCommandResult: res}})
	if err != nil {
		// The worker's tool tells its agent to ask request_status.
		c.log.Warn("could not answer a Home command", slog.String(logging.WorkerID, workerID),
			slog.String("request_id", cmd.GetRequestId()), slog.Any("error", err))
	}
}

func (c *Commands) homeResult(ctx context.Context, workerID string, cmd *workerv1.HomeCommand) *workerv1.HomeCommandResult {
	if !ids.Valid(ids.TerminalRequest, cmd.GetRequestId()) {
		return refusal("invalid", "the request id is not one the worker makes")
	}
	home, err := c.svc.Get(ctx, cmd.GetHomeSessionId())
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		c.log.Error("Home command: find the Home session", slog.String(logging.WorkerID, workerID), slog.Any("error", err))
		return refusal("failed", "Run Control could not check the request; try again")
	}
	if err != nil || home.WorkerID != workerID || home.Role != store.RoleHome || !home.Live() {
		return refusal("stale", "only the running Home tab may ask")
	}
	switch kind := cmd.GetKind().(type) {
	case *workerv1.HomeCommand_StatusOf:
		return c.homeStatus(workerID, kind.StatusOf)
	case *workerv1.HomeCommand_Open:
		return c.homeOpen(ctx, workerID, cmd, kind.Open)
	case *workerv1.HomeCommand_End:
		return c.homeEnd(ctx, workerID, cmd, kind.End)
	}
	return refusal("invalid", "the request is neither an open, an end nor a status")
}

func refusal(reason, detail string) *workerv1.HomeCommandResult {
	return &workerv1.HomeCommandResult{State: workerv1.HomeCommandResult_STATE_REFUSED, Reason: reason, Detail: detail}
}

// homeStatus answers status_of: the Home request's state now.
func (c *Commands) homeStatus(workerID, requestID string) *workerv1.HomeCommandResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expireLocked(workerID)
	for _, r := range c.requests[workerID] {
		if r.ID != requestID || r.RequestedBy != RequestedByHome {
			continue
		}
		switch r.State {
		case StatePending:
			return &workerv1.HomeCommandResult{State: workerv1.HomeCommandResult_STATE_PENDING}
		case StateAwaitingOwner:
			return &workerv1.HomeCommandResult{State: workerv1.HomeCommandResult_STATE_AWAITING_OWNER}
		}
	}
	for _, o := range c.outcomes[workerID] {
		if o.id == requestID {
			return &workerv1.HomeCommandResult{State: resultState(o.state), Reason: o.reason, Detail: o.detail, SessionId: o.sessionID}
		}
	}
	return refusal("unknown", "Run Control has no record of that request: it is over an hour old, or Run Control restarted since")
}

func resultState(state string) workerv1.HomeCommandResult_State {
	switch state {
	case homeDone:
		return workerv1.HomeCommandResult_STATE_DONE
	case homeDenied:
		return workerv1.HomeCommandResult_STATE_DENIED
	case homeExpired:
		return workerv1.HomeCommandResult_STATE_EXPIRED
	}
	return workerv1.HomeCommandResult_STATE_REFUSED
}

// homeOpen carries out open_agent as the owner's own start, and answers
// pending, or refused with the check that failed.
func (c *Commands) homeOpen(ctx context.Context, workerID string, cmd *workerv1.HomeCommand, o *workerv1.OpenAgent) *workerv1.HomeCommandResult {
	accountID, res := c.homeAsk(ctx, workerID, cmd.GetRequestId(), StatePending)
	if res != nil {
		return res
	}
	_, err := c.startNew(ctx, accountID, Request{
		ID: cmd.GetRequestId(), Kind: KindStart, WorkerID: workerID, AgentType: o.GetAgentType(), Directory: o.GetDirectory(),
		RequestedBy: RequestedByHome, HomeSessionID: cmd.GetHomeSessionId(),
	})
	if err != nil {
		return c.homeRefused(workerID, cmd.GetRequestId(), err)
	}
	return &workerv1.HomeCommandResult{State: workerv1.HomeCommandResult_STATE_PENDING}
}

// homeEnd holds end_agent for the owner's answer, and answers
// awaiting_owner, or refused.
func (c *Commands) homeEnd(ctx context.Context, workerID string, cmd *workerv1.HomeCommand, e *workerv1.EndAgent) *workerv1.HomeCommandResult {
	accountID, res := c.homeAsk(ctx, workerID, cmd.GetRequestId(), StateAwaitingOwner)
	if res != nil {
		return res
	}
	reason := cutRunes(strings.TrimSpace(e.GetReason()), maxEndReason)
	rec, err := c.svc.Get(ctx, e.GetSessionId())
	switch {
	case errors.Is(err, store.ErrNotFound) || err == nil && rec.WorkerID != workerID:
		err = store.ErrNotFound
	case err == nil && !rec.Live():
		err = ErrNotLive
	case err == nil && reason == "":
		return c.homeRefusal(workerID, cmd.GetRequestId(), "invalid", "an end needs a reason the owner can judge")
	}
	if err != nil {
		return c.homeRefused(workerID, cmd.GetRequestId(), err)
	}
	now := c.svc.clock.Now()
	r := Request{ID: cmd.GetRequestId(), Kind: KindEnd, WorkerID: workerID, SessionID: rec.ID, TmuxName: rec.TmuxName,
		State: StateAwaitingOwner, At: now, RequestedBy: RequestedByHome, HomeSessionID: cmd.GetHomeSessionId(), EndReason: reason}
	c.mu.Lock()
	c.expireLocked(workerID)
	if c.knownLocked(workerID, r.ID) || c.homeInStateLocked(workerID, StateAwaitingOwner) {
		c.mu.Unlock()
		return c.homeRefused(workerID, r.ID, ErrBusy)
	}
	held := r
	c.requests[workerID] = append(c.requests[workerID], &held)
	c.mu.Unlock()

	ev := events.New(events.TerminalSessionEndRequested, events.SubjectTerminalSession, rec.ID, now, map[string]any{
		"account_id": accountID, "request_id": r.ID, "requested_by": RequestedByHome,
		"home_session_id": r.HomeSessionID, "reason": reason,
	})
	if err := c.svc.store.InTx(ctx, func(tx store.Tx) error { return tx.AppendEvents(ctx, ev) }); err != nil {
		c.forget(workerID, r.ID)
		c.log.Error("Home command: record an end request", slog.String(logging.WorkerID, workerID), slog.Any("error", err))
		return c.homeRefusal(workerID, r.ID, "failed", "Run Control could not record the request; try again")
	}
	c.log.Info("the Home agent asks to end an agent", slog.String(logging.WorkerID, workerID),
		slog.String("request_id", r.ID), slog.String(logging.TerminalSessionID, rec.ID))
	return &workerv1.HomeCommandResult{State: workerv1.HomeCommandResult_STATE_AWAITING_OWNER}
}

// homeAsk checks what every open and end must pass before its own checks:
// the worker has an owner, and its Home agent is within its limits, at
// most homeAsksPerMinute asks a minute and one request at a time in state.
// It counts the ask, and returns the owner, or the answer to give.
func (c *Commands) homeAsk(ctx context.Context, workerID, requestID, state string) (string, *workerv1.HomeCommandResult) {
	w, err := c.svc.store.GetWorker(ctx, workerID, "")
	switch {
	case err != nil:
		c.log.Error("Home command: find the worker", slog.String(logging.WorkerID, workerID), slog.Any("error", err))
		return "", refusal("failed", "Run Control could not check the request; try again")
	case w.AccountID == "":
		return "", refusal("not_found", "this worker belongs to no account")
	}
	now := c.svc.clock.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expireLocked(workerID)
	asks := slices.DeleteFunc(c.homeAsks[workerID], func(t time.Time) bool { return now.Sub(t) >= time.Minute })
	c.homeAsks[workerID] = asks
	if len(asks) == 0 {
		delete(c.homeAsks, workerID)
	}
	switch {
	case len(asks) >= homeAsksPerMinute:
		return "", c.homeRefusalLocked(workerID, requestID, "busy",
			"the Home agent has asked for 10 agents to be opened or ended in the last minute; wait a minute")
	case c.homeInStateLocked(workerID, state):
		detail := "another open is still being carried out; ask again once it is done"
		if state == StateAwaitingOwner {
			detail = "another end is waiting for the owner's answer; ask again once they have answered"
		}
		return "", c.homeRefusalLocked(workerID, requestID, "busy", detail)
	}
	c.homeAsks[workerID] = append(asks, now)
	return w.AccountID, nil
}

// homeInStateLocked reports a Home request of the worker's in state.
func (c *Commands) homeInStateLocked(workerID, state string) bool {
	return slices.ContainsFunc(c.requests[workerID], func(r *Request) bool {
		return r.RequestedBy == RequestedByHome && r.State == state
	})
}

// homeRefused answers a Home request refused by a check, in the D-035
// codes the worker's own refusals use.
func (c *Commands) homeRefused(workerID, requestID string, err error) *workerv1.HomeCommandResult {
	for _, m := range []struct {
		err    error
		reason string
	}{
		{store.ErrNotFound, "not_found"},
		{ErrWorkerOffline, "offline"},
		{ErrNotSupported, "not_supported"},
		{ErrBusy, "busy"},
		{ErrLimitReached, "limit"},
		{ErrFolderInUse, "folder_in_use"},
		{ErrNotLive, "stale"},
		{ErrAgentNotInstalled, "not_installed"},
		{ErrInvalidDirectory, "bad_directory"},
	} {
		if errors.Is(err, m.err) {
			detail := err.Error()
			if m.reason == "not_found" {
				detail = "there is no such agent on this worker"
			}
			return c.homeRefusal(workerID, requestID, m.reason, detail)
		}
	}
	c.log.Error("Home command", slog.String(logging.WorkerID, workerID), slog.String("request_id", requestID), slog.Any("error", err))
	return c.homeRefusal(workerID, requestID, "failed", "Run Control could not carry out the request; try again")
}

// homeRefusal answers refused, and keeps the answer for request_status.
func (c *Commands) homeRefusal(workerID, requestID, reason, detail string) *workerv1.HomeCommandResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.homeRefusalLocked(workerID, requestID, reason, detail)
}

func (c *Commands) homeRefusalLocked(workerID, requestID, reason, detail string) *workerv1.HomeCommandResult {
	if !c.knownLocked(workerID, requestID) {
		c.outcomes[workerID] = append(c.outcomes[workerID], outcome{
			id: requestID, state: homeRefused, reason: reason, detail: detail, at: c.svc.clock.Now(),
		})
		c.pruneOutcomesLocked(workerID)
	}
	return refusal(reason, detail)
}

// knownLocked reports a request id the control plane holds, or remembers
// the outcome of.
func (c *Commands) knownLocked(workerID, requestID string) bool {
	return slices.ContainsFunc(c.requests[workerID], func(r *Request) bool { return r.ID == requestID }) ||
		slices.ContainsFunc(c.outcomes[workerID], func(o outcome) bool { return o.id == requestID })
}

// finishedLocked keeps what became of r, if the Home agent asked for it.
func (c *Commands) finishedLocked(r *Request, state, reason, sessionID string) {
	if r.RequestedBy != RequestedByHome {
		return
	}
	c.outcomes[r.WorkerID] = append(c.outcomes[r.WorkerID], outcome{
		id: r.ID, state: state, reason: reason, detail: r.Detail, sessionID: sessionID, at: c.svc.clock.Now(),
	})
	c.pruneOutcomesLocked(r.WorkerID)
}

// pruneOutcomesLocked drops outcomes older than outcomeFor, and the oldest
// beyond maxOutcomes.
func (c *Commands) pruneOutcomesLocked(workerID string) {
	now := c.svc.clock.Now()
	kept := slices.DeleteFunc(c.outcomes[workerID], func(o outcome) bool { return now.Sub(o.at) > outcomeFor })
	if len(kept) > maxOutcomes {
		kept = slices.Delete(kept, 0, len(kept)-maxOutcomes)
	}
	if len(kept) == 0 {
		delete(c.outcomes, workerID)
		return
	}
	c.outcomes[workerID] = kept
}

// Answer is the owner's answer to the Home agent's end request (D-046):
// allow sends the end, as the owner's own End does; deny keeps the agent.
// A request that is not the account's, or that the control plane neither
// holds nor remembers, is store.ErrNotFound; one that is not waiting for an
// answer is ErrNotAwaiting. It returns the request as it is now.
func (c *Commands) Answer(ctx context.Context, accountID, requestID string, allow bool) (Request, error) {
	c.mu.Lock()
	for workerID := range c.requests {
		c.expireLocked(workerID)
	}
	var held *Request
	for _, rs := range c.requests {
		for _, r := range rs {
			if r.ID == requestID {
				held = r
			}
		}
	}
	var r Request
	if held != nil {
		r = *held
	} else {
		// One that is over: answered, expired, or the agent ended first.
		for workerID, os := range c.outcomes {
			if slices.ContainsFunc(os, func(o outcome) bool { return o.id == requestID }) {
				r = Request{ID: requestID, WorkerID: workerID}
			}
		}
	}
	c.mu.Unlock()
	if r.WorkerID == "" {
		return Request{}, store.ErrNotFound
	}
	if err := c.svc.checkOwner(ctx, r.WorkerID, accountID); err != nil {
		return Request{}, err
	}
	if r.State != StateAwaitingOwner {
		return Request{}, ErrNotAwaiting
	}
	if !allow {
		return c.deny(ctx, accountID, r)
	}
	return c.allow(ctx, accountID, r)
}

func (c *Commands) deny(ctx context.Context, accountID string, r Request) (Request, error) {
	if !c.settle(r, func(h *Request) bool {
		c.finishedLocked(h, homeDenied, "", "")
		return true
	}) {
		return Request{}, ErrNotAwaiting
	}
	c.recordAnswer(ctx, events.TerminalSessionEndDeclined, accountID, r)
	r.State = homeDenied
	return r, nil
}

func (c *Commands) allow(ctx context.Context, accountID string, r Request) (Request, error) {
	rec, err := c.svc.Get(ctx, r.SessionID)
	if err != nil {
		return Request{}, err
	}
	if !rec.Live() {
		return Request{}, ErrNotLive
	}
	if err := c.online(r.WorkerID); err != nil {
		return Request{}, err
	}
	now := c.svc.clock.Now()
	busy := false
	switch ran := c.settle(r, func(h *Request) bool {
		// Another end or restart of the slot is on its way.
		if busy = c.busyLocked(r.WorkerID, r.TmuxName); !busy {
			h.State, h.At = StatePending, now
		}
		return false
	}); {
	case !ran:
		return Request{}, ErrNotAwaiting
	case busy:
		return Request{}, ErrBusy
	}
	// The owner's answer is on the record before the end reaches the
	// worker, as the owner's own end is.
	c.recordAnswer(ctx, events.TerminalSessionEndConfirmed, accountID, r)
	err = c.reg.Send(r.WorkerID, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionEnd{SessionEnd: &workerv1.SessionEnd{
		RequestId: r.ID, SessionId: r.SessionID,
	}}})
	if err != nil {
		// Back to waiting: the owner may answer again until it expires.
		c.settle(Request{ID: r.ID, WorkerID: r.WorkerID, State: StatePending}, func(h *Request) bool {
			h.State, h.At = StateAwaitingOwner, r.At
			return false
		})
		switch {
		case errors.Is(err, gateway.ErrWorkerOffline):
			err = ErrWorkerOffline
		case errors.Is(err, gateway.ErrFeatureNotNegotiated):
			err = ErrNotSupported
		}
		return Request{}, err
	}
	c.log.Info("the owner allowed the Home agent's end request", slog.String(logging.WorkerID, r.WorkerID),
		slog.String("request_id", r.ID), slog.String(logging.TerminalSessionID, r.SessionID))
	r.State, r.At = StatePending, now
	return r, nil
}

// settle runs fn on the held request r names, if it is still in r's state;
// fn reports whether to drop it. settle reports whether it ran.
func (c *Commands) settle(r Request, fn func(h *Request) bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expireLocked(r.WorkerID)
	ran := false
	c.requests[r.WorkerID] = slices.DeleteFunc(c.requests[r.WorkerID], func(h *Request) bool {
		if h.ID != r.ID || h.State != r.State || ran {
			return false
		}
		ran = true
		return fn(h)
	})
	return ran
}

// recordAnswer writes the owner's answer to the ledger. The answer has
// taken effect already, so a failure is logged, not returned.
func (c *Commands) recordAnswer(ctx context.Context, t events.Type, accountID string, r Request) {
	ev := events.New(t, events.SubjectTerminalSession, r.SessionID, c.svc.clock.Now(), map[string]any{
		"account_id": accountID, "request_id": r.ID,
	})
	if err := c.svc.store.InTx(ctx, func(tx store.Tx) error { return tx.AppendEvents(ctx, ev) }); err != nil {
		c.log.Error("record the owner's answer", slog.String(logging.WorkerID, r.WorkerID),
			slog.String("request_id", r.ID), slog.Any("error", err))
	}
}

// homeOnline checks that the worker is online and can run a Home tab.
func (c *Commands) homeOnline(workerID string) error {
	if err := c.online(workerID); err != nil {
		return err
	}
	if _, ok := c.reg.Home(workerID); !ok {
		return ErrHomeNotSupported
	}
	return nil
}

// cutRunes returns s cut to at most n runes.
func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
