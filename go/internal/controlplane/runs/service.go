// Package runs is the control plane's runs service (plan task A8; design:
// docs/superpowers/specs/2026-10-15-supervised-runs-design.md §3–§5).
//
// The owner creates a run on a worker they name (v1). The service chooses
// the execution's isolation once, from what the worker's connection offers
// (execution.ChooseIsolation, credential boundary CB4), stores the AgentRun
// and its one Execution with it in one transaction, and dispatches it over
// the worker's connection. Everything the worker then reports arrives
// through FromWorker (the gateway's ExecutionHandler), with the Reporter
// taken from the connection, never from the message, and the store fences
// it (one writer per execution, failure model F8, F12).
//
// "Last heard" lives here, in memory: every heartbeat of a worker renews
// the executions its connection holds. An execution unheard for
// UnreachableAfter shows as unreachable, which is not an outcome. Only once
// it is also past its deadline plus LostGrace plus StopWindow does the
// service record it lost. Its worker's late reports are still accepted,
// marked received_late, and replace lost. A database outage stops ingest,
// never heartbeats, so it cannot make a connected execution unreachable or
// lost (failure model F10).
//
// Intents (a cancel, a person's approval click) are recorded at once and
// sent to the worker; the worker's report is the record. A pending cancel
// is sent again on every reconnect, and so is every dispatch still
// dispatched, including one the worker left unanswered (D-063), which
// stays dispatched until it is judged lost.
//
// The worker forgets an execution only on end_recorded, which is sent only
// once every event up to the end's last_seq is stored (D-039), or, for an
// end from an instance other than the one that accepted it, once the end
// is stored. An end identical to the stored one is acknowledged again and
// changes nothing (D-064).
//
// Approvals (plan task A7): the worker decides every request by the run's
// policy and sends the ones it cannot place to a person. A request it
// sends (on its own, or in its approval_asked event) is stored pending; a
// person's decision is recorded as an intent in the ledger and sent to the
// worker, and sent again after every reconnect (and at the next check if
// the connection's queue refused it) while the request is pending here;
// the worker's approval_answered event records the outcome, a decision it
// got too late included. Requests the worker can no longer answer are
// closed as cancelled: when the execution is recorded lost, when a
// recovery end report ends it, and when its whole timeline is stored with
// a request still pending.
//
// The HTTP routes (plan task A9) are in routes.go; they page lists with
// ListPage and EventsPage (pages.go).
package runs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strings"
	"sync"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/clock"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
)

// Errors the API maps to responses. A run, approval or worker the caller
// does not own is store.ErrNotFound or ErrNoSuchWorker, exactly like one
// that does not exist.
var (
	// ErrInvalid: the request breaks a rule (a missing task, a wall clock
	// over the maximum, an unknown policy or choice).
	ErrInvalid = errors.New("invalid request")
	// ErrNoSuchWorker: the run names a worker the caller does not own, or
	// none at all. The two are not told apart.
	ErrNoSuchWorker = errors.New("no such worker")
	// ErrWorkerOffline: the worker is not connected, so what it can run
	// (managed_runs, the run user) is not known.
	ErrWorkerOffline = errors.New("worker is not connected")
	// ErrNoManagedRuns: the worker's connection does not offer supervised
	// runs (RO_MANAGED_RUNS is off there, or it is too old).
	ErrNoManagedRuns = errors.New("worker does not offer supervised runs")
	// ErrNotPending: the approval request was already answered, or its
	// execution has ended.
	ErrNotPending = errors.New("the approval request is no longer pending")
	// ErrAlreadyDecided: a different decision was already recorded for the
	// request. The first one is what the worker gets.
	ErrAlreadyDecided = errors.New("a different decision was already made for this approval request")
)

// Config tunes the service. Zero fields take the defaults below.
type Config struct {
	// UnreachableAfter: no word for this long shows an execution as
	// unreachable. Default 2 minutes.
	UnreachableAfter time.Duration
	// LostGrace and StopWindow: an unreachable execution is recorded lost
	// only after its wall clock plus these, from its acceptance (or its
	// dispatch, until then). Defaults 5 minutes and 5 seconds.
	LostGrace  time.Duration
	StopWindow time.Duration
	// CheckEvery is how often the service looks for lost executions, re-sends
	// dispatches that could not be queued, asks for events that could not
	// be stored, and retries reconnect answers. Default 5 seconds.
	CheckEvery time.Duration
	// DefaultWallClock and MaxWallClock bound a run's wall clock. Defaults
	// 30 minutes and 24 hours.
	DefaultWallClock time.Duration
	MaxWallClock     time.Duration
}

func (c Config) withDefaults() Config {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&c.UnreachableAfter, 2*time.Minute)
	def(&c.LostGrace, 5*time.Minute)
	def(&c.StopWindow, 5*time.Second)
	def(&c.CheckEvery, 5*time.Second)
	def(&c.DefaultWallClock, 30*time.Minute)
	def(&c.MaxWallClock, 24*time.Hour)
	return c
}

// Connections reaches a worker's live connection (gateway.Registry).
type Connections interface {
	Send(workerID string, msg *workerv1.ControlPlaneMessage) error
	// ManagedRuns: connected, and the connection negotiated managed_runs.
	ManagedRuns(workerID string) (connected, supported bool)
	// RunUser: connected, and the worker can run agents as its run user.
	RunUser(workerID string) (connected, supported bool)
}

// Service implements supervised runs on the control plane.
type Service struct {
	store store.Store
	conns Connections
	clock clock.Clock
	cfg   Config
	log   *slog.Logger

	mu    sync.Mutex
	execs map[string]*tracked // unended executions
	// retry holds a HeldExecutions the service could not answer (the
	// database was down), per worker, until it is answered or the
	// connection ends.
	retry map[string]heldRetry
	// ends holds, for an end stored from the accepting instance while some
	// of its events were not, the end's last_seq: end_recorded waits for
	// last_contiguous_seq to reach it (D-039).
	ends map[string]uint64
	// replay holds executions, by id, whose worker is to be asked to send
	// their events again (continueMsg), with the worker's id.
	replay map[string]string
	// redecide holds executions, by id, with a person's decision the
	// worker's queue refused, with the worker's id: sent again at the next
	// check.
	redecide map[string]string

	bg sync.WaitGroup
}

// New returns a Service. Call Recover before workers connect, then Start.
func New(st store.Store, conns Connections, clk clock.Clock, cfg Config, log *slog.Logger) *Service {
	return &Service{
		store: st, conns: conns, clock: clk, cfg: cfg.withDefaults(), log: log,
		execs: map[string]*tracked{}, retry: map[string]heldRetry{}, ends: map[string]uint64{}, replay: map[string]string{},
		redecide: map[string]string{},
	}
}

// Recover watches every execution that has not ended, as after a
// control-plane restart. "Last heard" starts now: a restart never makes
// anything unreachable for long, nor lost (failure model F1).
func (s *Service) Recover(ctx context.Context) error {
	unended, err := s.store.ListUnendedExecutionsUnscoped(ctx)
	if err != nil {
		return fmt.Errorf("recover executions: %w", err)
	}
	now := s.clock.Now()
	for _, e := range unended {
		run, err := s.store.GetAgentRunUnscoped(ctx, e.RunID)
		if err != nil {
			return fmt.Errorf("recover execution %s: %w", e.ID, err)
		}
		s.track(e, run, now)
	}
	if len(unended) > 0 {
		s.log.Info("watching executions that had not ended", slog.Int("count", len(unended)))
	}
	return nil
}

// Start does Check every CheckEvery, in the background, until ctx ends.
// Drain waits for it to stop.
func (s *Service) Start(ctx context.Context) {
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		s.loop(ctx)
	}()
}

func (s *Service) loop(ctx context.Context) {
	t := time.NewTicker(s.cfg.CheckEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Check(ctx)
		}
	}
}

// Drain waits for what Start started to stop after its context ended, or
// for ctx.
func (s *Service) Drain(ctx context.Context) error {
	done := make(chan struct{})
	go func() { s.bg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Check does one round of the background work: reconnect answers that failed are
// retried, executions past their deadline and unheard are recorded lost,
// dispatches that could not be queued are sent again, and workers are
// asked again for events that could not be stored.
func (s *Service) Check(ctx context.Context) {
	s.retryHeld(ctx)
	now := s.clock.Now()
	lost, resend := s.due(now)
	for _, id := range lost {
		if err := s.markLost(ctx, id, now); err != nil && ctx.Err() == nil {
			s.log.Error("record execution lost; trying again", slog.String(logging.ExecutionID, id), slog.Any("error", err))
		}
	}
	for _, id := range resend {
		e, err := s.store.GetExecutionUnscoped(ctx, id)
		if err != nil {
			continue // the next round tries again
		}
		run, err := s.store.GetAgentRunUnscoped(ctx, e.RunID)
		if err != nil || e.State != execution.StateDispatched {
			continue
		}
		s.dispatch(run, e)
	}
	s.replayDue(ctx)
	s.redecideDue(ctx)
}

// markLost records an execution lost: nothing was heard from it by its
// deadline plus grace (design §3). Its run ends lost, and a late report
// from its worker still replaces lost.
func (s *Service) markLost(ctx context.Context, id string, now time.Time) error {
	var e execution.Execution
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		var err error
		if e, err = tx.MarkExecutionLost(ctx, id, now); err != nil {
			return err
		}
		run, err := tx.GetAgentRunForUpdate(ctx, e.RunID)
		if err != nil {
			return err
		}
		if run.State != execution.RunEnded {
			if run, err = run.End(execution.OutcomeLost, execution.StopUnreachable, now); err != nil {
				return err
			}
			if err := tx.UpdateAgentRun(ctx, run); err != nil {
				return err
			}
		}
		if err := tx.AppendEvents(ctx, endedEvent(e, now, endExtra{})); err != nil {
			return err
		}
		// Nobody can answer its requests now: a late report from its
		// worker is still stored, but does not reopen them.
		_, err = tx.CloseApprovalRequests(ctx, id, now)
		return err
	})
	if errors.Is(err, execution.ErrIllegalTransition) {
		s.untrack(id) // it ended meanwhile
		return nil
	}
	if err != nil {
		return err
	}
	s.untrack(id)
	s.log.Warn("execution recorded lost: nothing heard from its worker by its deadline plus grace",
		slog.String(logging.ExecutionID, id), slog.String(logging.WorkerID, e.WorkerID))
	return nil
}

// endExtra is what an execution.ended event says besides the stored end.
type endExtra struct {
	recovery bool
	lastSeq  uint64
	detail   string
	refusal  string
}

func endedEvent(e execution.Execution, at time.Time, x endExtra) events.Event {
	p := map[string]any{
		"outcome": string(e.Outcome), "stop_reason": string(e.StopReason), "termination": string(e.Termination),
		"received_late": e.ReceivedLate,
	}
	if x.recovery {
		p["recovery"] = true
	}
	if x.lastSeq > 0 {
		p["last_seq"] = x.lastSeq
	}
	if x.detail != "" {
		p["detail"] = logging.Redact(x.detail)
	}
	if x.refusal != "" {
		p["refusal"] = x.refusal
	}
	return events.New(events.ExecutionEnded, events.SubjectExecution, e.ID, at, p)
}

// send queues msg for the worker and reports whether it was queued. An
// offline worker gets what it needs again on reconnect.
func (s *Service) send(workerID string, msg *workerv1.ControlPlaneMessage) error {
	err := s.conns.Send(workerID, msg)
	if err != nil {
		s.log.Debug("execution message not sent", slog.String(logging.WorkerID, workerID),
			slog.String("body", fmt.Sprintf("%T", msg.GetBody())), slog.Any("error", err))
	}
	return err
}

// dispatch sends an execution's dispatch. One the queue refused is sent
// again at the next check; an offline worker gets it on its next hello.
func (s *Service) dispatch(run execution.AgentRun, e execution.Execution) {
	switch err := s.send(e.WorkerID, dispatchMsg(run, e)); {
	case err == nil:
		s.mu.Lock()
		if t, ok := s.execs[e.ID]; ok {
			t.resend = false
		}
		s.mu.Unlock()
	case errors.Is(err, errOffline):
	default:
		s.resendLater(e.ID)
	}
}

// undecided returns the decisions to send again for an execution: the
// latest decision intent in the ledger for each of its requests still
// pending in the store, oldest request first. The worker applies only the
// first that reaches a pending request, ignores a repeat of it, and
// records any other as too late.
func (s *Service) undecided(ctx context.Context, e execution.Execution, run execution.AgentRun) ([]*workerv1.ControlPlaneMessage, error) {
	reqs, err := s.store.ListApprovalRequests(ctx, e.ID, run.AccountID)
	if err != nil {
		return nil, err
	}
	pending := map[string]bool{}
	for _, r := range reqs {
		if r.Pending() {
			pending[r.ID] = true
		}
	}
	if len(pending) == 0 {
		return nil, nil
	}
	evts, err := s.store.ListEventsUnscoped(ctx, events.SubjectExecution, e.ID)
	if err != nil {
		return nil, err
	}
	var msgs []*workerv1.ControlPlaneMessage
	for _, in := range firstIntents(evts) {
		if pending[in.approvalID] {
			msgs = append(msgs, decisionMsg(e.ID, in.approvalID, in.choice, in.account))
		}
	}
	return msgs, nil
}

// intent is a person's decision as the ledger recorded it.
type intent struct {
	approvalID string
	choice     approval.Choice
	account    string
}

// firstIntents returns the first decision intent recorded for each
// approval request among evts, in ledger order. Only the first counts:
// Decide refuses a different one, and it is the one sent to the worker.
func firstIntents(evts []events.Event) []intent {
	seen := map[string]bool{}
	var out []intent
	for _, ev := range evts {
		if ev.Type != events.ExecutionApprovalDecisionRequested {
			continue
		}
		id, _ := ev.Payload["approval_request_id"].(string)
		choice, _ := ev.Payload["decision"].(string)
		account, _ := ev.Payload["account_id"].(string)
		c, err := approval.ParseChoice(choice)
		if err != nil || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, intent{id, c, account})
	}
	return out
}

// redecideDue sends again the decisions the worker's queue refused, once
// the store can say which requests are still pending.
func (s *Service) redecideDue(ctx context.Context) {
	s.mu.Lock()
	due := make(map[string]string, len(s.redecide))
	for id, w := range s.redecide {
		due[id] = w
	}
	s.mu.Unlock()
	for id, workerID := range due {
		e, err := s.store.GetExecutionUnscoped(ctx, id)
		if err != nil {
			continue
		}
		var msgs []*workerv1.ControlPlaneMessage
		if e.State != execution.StateEnded {
			run, err := s.store.GetAgentRunUnscoped(ctx, e.RunID)
			if err != nil {
				continue
			}
			if msgs, err = s.undecided(ctx, e, run); err != nil {
				continue
			}
		}
		sent := true
		for _, m := range msgs {
			if err := s.send(workerID, m); err != nil {
				// Offline: the next hello sends them again.
				sent = errors.Is(err, errOffline)
				break
			}
		}
		if !sent {
			continue
		}
		s.mu.Lock()
		if s.redecide[id] == workerID {
			delete(s.redecide, id)
		}
		s.mu.Unlock()
	}
}

// askReplay asks for the execution's events again at the next check.
func (s *Service) askReplay(id, workerID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replay[id] = workerID
}

// replayDue asks each worker with events the service could not store to
// send them again from what is stored. It reads what is stored first, so
// it waits out a database outage.
func (s *Service) replayDue(ctx context.Context) {
	s.mu.Lock()
	due := make(map[string]string, len(s.replay))
	for id, w := range s.replay {
		due[id] = w
	}
	s.mu.Unlock()
	for id, workerID := range due {
		e, err := s.store.GetExecutionUnscoped(ctx, id)
		if err != nil {
			continue
		}
		if s.send(workerID, continueMsg(id, e.LastContiguousSeq)) != nil {
			continue
		}
		s.mu.Lock()
		if s.replay[id] == workerID {
			delete(s.replay, id)
		}
		s.mu.Unlock()
	}
}

// CreateRequest is what the owner asks for.
type CreateRequest struct {
	WorkerID   string
	AgentType  string
	RepoPath   string
	BaseRef    string
	Task       string
	WallClock  time.Duration // zero for the default
	TokenLimit int64         // zero for none
	Policy     string        // empty for "ask"
}

// Create stores a run and its execution and dispatches it to the worker the
// owner named. The worker must be accountID's and connected with
// managed_runs, so the isolation can be chosen from what it offers: the run
// user whenever it has one; without it only the mock agent runs, on the
// host (D-049). The choice is stored on the execution and never made again.
func (s *Service) Create(ctx context.Context, accountID string, req CreateRequest) (RunView, error) {
	if accountID == "" {
		return RunView{}, ErrNoSuchWorker
	}
	if req.WallClock == 0 {
		req.WallClock = s.cfg.DefaultWallClock
	}
	if req.WallClock > s.cfg.MaxWallClock {
		return RunView{}, fmt.Errorf("%w: wall clock %s is over the maximum %s", ErrInvalid, req.WallClock, s.cfg.MaxWallClock)
	}
	if req.Policy == "" {
		req.Policy = string(approval.PolicyAsk)
	}
	// What the worker would refuse anyway (executor validate), refused
	// here so the owner hears it at once.
	switch {
	case strings.TrimSpace(req.Task) == "":
		return RunView{}, fmt.Errorf("%w: task is required", ErrInvalid)
	case req.BaseRef == "":
		return RunView{}, fmt.Errorf("%w: base ref is required", ErrInvalid)
	case req.RepoPath != "" && !path.IsAbs(req.RepoPath):
		return RunView{}, fmt.Errorf("%w: repository path %q is not absolute", ErrInvalid, req.RepoPath)
	}
	now := s.clock.Now()
	run, err := execution.NewAgentRun(execution.RunSpec{
		AccountID: accountID, WorkerID: req.WorkerID, AgentType: req.AgentType,
		Workspace: execution.Workspace{RepoPath: req.RepoPath, BaseRef: req.BaseRef}, Task: req.Task,
		Limits: execution.Limits{WallClock: req.WallClock, TokenLimit: req.TokenLimit, Policy: approval.PolicyName(req.Policy)},
	}, now)
	if err != nil {
		return RunView{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	rec, err := s.store.GetWorker(ctx, req.WorkerID, accountID)
	if errors.Is(err, store.ErrNotFound) {
		return RunView{}, ErrNoSuchWorker
	} else if err != nil {
		return RunView{}, err
	}
	switch connected, managed := s.conns.ManagedRuns(req.WorkerID); {
	case !connected:
		return RunView{}, ErrWorkerOffline
	case !managed:
		return RunView{}, ErrNoManagedRuns
	}
	connected, runUser := s.conns.RunUser(req.WorkerID)
	if !connected {
		return RunView{}, ErrWorkerOffline
	}
	iso, err := execution.ChooseIsolation(run.AgentType, runUser)
	if err != nil {
		return RunView{}, err
	}
	e, err := execution.NewExecution(run, 1, now)
	if err != nil {
		return RunView{}, err
	}
	e.Isolation = iso
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		if err := tx.InsertAgentRun(ctx, run); err != nil {
			return err
		}
		return tx.InsertExecution(ctx, e)
	})
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrForbidden) {
		return RunView{}, ErrNoSuchWorker // claimed by someone else meanwhile
	}
	if err != nil {
		return RunView{}, fmt.Errorf("create run: %w", err)
	}
	s.track(e, run, now)
	s.dispatch(run, e)
	s.log.Info("run created", slog.String(logging.AgentRunID, run.ID), slog.String(logging.ExecutionID, e.ID),
		slog.String(logging.WorkerID, run.WorkerID), slog.String("isolation", string(iso)))
	// The answer is built from what was just stored, not read back: the run
	// exists and is dispatched now, and a failed read must not invite the
	// owner to create it again.
	v := RunView{Run: run, Execution: e, Approvals: []approval.Request{}, WorkerName: rec.Worker.ShownName()}
	if r, ok := s.reachability(e.ID, s.clock.Now()); ok {
		v.Reachability = &r
	}
	return v, nil
}

// Cancel records the cancel intent (idempotently: the first time is kept)
// and sends it to the worker. The run shows stopping until the worker
// reports the end; an ended run is unchanged. The intent stays pending, and
// is sent again on every hello, until the execution ends, whatever the end
// says: a restarted worker that was stopping it reports worker_restarted.
func (s *Service) Cancel(ctx context.Context, runID, accountID string) (RunView, error) {
	if _, err := s.store.GetAgentRun(ctx, runID, accountID); err != nil {
		return RunView{}, err
	}
	execs, err := s.store.ListExecutions(ctx, runID, accountID)
	if err != nil {
		return RunView{}, err
	}
	now := s.clock.Now()
	var unended []execution.Execution
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		// Each unended execution's lock first, then the run's (store.Tx's
		// order), so the intent's event is written under the execution's
		// lock like every event about it, and a timeline reader never sees
		// it appear behind its cursor.
		unended = unended[:0]
		for _, e := range execs {
			if e.State == execution.StateEnded {
				continue
			}
			locked, err := tx.GetExecutionForUpdate(ctx, e.ID)
			if err != nil {
				return err
			}
			if locked.State != execution.StateEnded {
				unended = append(unended, locked)
			}
		}
		run, err := tx.GetAgentRunForUpdate(ctx, runID)
		if err != nil {
			return err
		}
		if run.State == execution.RunEnded || run.CancelRequestedAt != nil {
			return nil
		}
		if err := tx.UpdateAgentRun(ctx, run.RequestCancel(now)); err != nil {
			return err
		}
		var evts []events.Event
		for _, e := range unended {
			evts = append(evts, events.New(events.ExecutionCancelRequested, events.SubjectExecution, e.ID, now,
				map[string]any{"account_id": accountID}))
		}
		return tx.AppendEvents(ctx, evts...)
	})
	if err != nil {
		return RunView{}, fmt.Errorf("cancel run: %w", err)
	}
	for _, e := range unended {
		_ = s.send(e.WorkerID, cancelMsg(e.ID))
	}
	return s.Get(ctx, runID, accountID)
}

// Decide records a person's answer to a pending approval request as an
// intent in the ledger and sends it to the worker, which applies it only if
// the request is still pending there; the worker's answer is the record
// (design §6). Only the first decision counts: a different one afterwards
// is ErrAlreadyDecided and records nothing, and the same one again records
// nothing and sends the first again. It reports whether the decision
// reached the worker's queue. One that did not is sent again: at the
// worker's next hello if it is offline, at the next check if its queue was
// full. A decision the worker gets after the request's expiry is recorded
// as too late.
func (s *Service) Decide(ctx context.Context, approvalID, accountID, choice string) (sent bool, err error) {
	c, err := approval.ParseChoice(choice)
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	req, err := s.store.GetApprovalRequest(ctx, approvalID, accountID)
	if err != nil {
		return false, err
	}
	e, err := s.store.GetExecution(ctx, req.ExecutionID, accountID)
	if err != nil {
		return false, err
	}
	now := s.clock.Now()
	if !req.Pending() || e.State == execution.StateEnded || req.TooLate(now) {
		return false, ErrNotPending
	}
	first := intent{req.ID, c, accountID}
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		// Under the execution's lock, like every event about it (see
		// Cancel), and checked again there: it may have ended meanwhile.
		// The lock also orders two clicks: the second sees the first.
		locked, err := tx.GetExecutionForUpdate(ctx, e.ID)
		if err != nil {
			return err
		}
		if locked.State == execution.StateEnded {
			return ErrNotPending
		}
		evts, err := tx.ListSubjectEvents(ctx, events.SubjectExecution, e.ID)
		if err != nil {
			return err
		}
		for _, in := range firstIntents(evts) {
			if in.approvalID != req.ID {
				continue
			}
			if in.choice != c {
				return ErrAlreadyDecided
			}
			first = in // the same decision again: nothing new to record
			return nil
		}
		return tx.AppendEvents(ctx, events.New(events.ExecutionApprovalDecisionRequested, events.SubjectExecution, e.ID, now,
			map[string]any{"approval_request_id": req.ID, "decision": string(c), "account_id": accountID}))
	})
	if errors.Is(err, ErrNotPending) || errors.Is(err, ErrAlreadyDecided) {
		return false, err
	}
	if err != nil {
		return false, fmt.Errorf("record approval decision: %w", err)
	}
	switch err := s.send(e.WorkerID, decisionMsg(e.ID, req.ID, first.choice, first.account)); {
	case err == nil:
		return true, nil
	case !errors.Is(err, errOffline):
		s.mu.Lock()
		s.redecide[e.ID] = e.WorkerID
		s.mu.Unlock()
	}
	return false, nil
}

// MaxPendingApprovals caps the owner's inbox (PendingApprovals): the
// oldest this many, then more is true.
const MaxPendingApprovals = 200

// PendingApprovals returns the account's approval requests that still wait
// for an answer, across all its runs, oldest first: no outcome yet, before
// their expiry, of an execution that has not ended, each with its run's id
// and task. At most MaxPendingApprovals; more reports that there are
// others after them. Another account's are never listed.
func (s *Service) PendingApprovals(ctx context.Context, accountID string) (list []store.PendingApproval, more bool, err error) {
	list, err = s.store.ListPendingApprovalRequests(ctx, accountID, s.clock.Now(), MaxPendingApprovals+1)
	if err != nil {
		return nil, false, fmt.Errorf("list pending approvals: %w", err)
	}
	if len(list) > MaxPendingApprovals {
		return list[:MaxPendingApprovals], true, nil
	}
	return list, false, nil
}

// RunView is a run as the API shows it.
type RunView struct {
	Run execution.AgentRun
	// Execution is the run's one execution in v1.
	Execution execution.Execution
	// Reachability is set while the execution has not ended.
	Reachability *Reachability
	// Approvals are the execution's approval requests, oldest first.
	Approvals []approval.Request
	// Waiting counts the approvals a person can still answer: not
	// answered, not expired, and the execution not ended (as in the
	// pending-approvals list).
	Waiting int
	// WorkerName is the run's worker's name as shown (the owner's, else
	// the machine's); empty when the worker is not found.
	WorkerName string
}

// workerNames caches worker names for the runs of one answer.
type workerNames map[string]string

// Get returns one of the account's runs. Another account's run is
// store.ErrNotFound.
func (s *Service) Get(ctx context.Context, runID, accountID string) (RunView, error) {
	run, err := s.store.GetAgentRun(ctx, runID, accountID)
	if err != nil {
		return RunView{}, err
	}
	return s.view(ctx, run, workerNames{})
}

// List returns the account's runs, newest first.
func (s *Service) List(ctx context.Context, accountID string) ([]RunView, error) {
	runs, err := s.store.ListAgentRuns(ctx, accountID)
	if err != nil {
		return nil, err
	}
	out := make([]RunView, len(runs))
	names := workerNames{}
	for i, r := range runs {
		if out[i], err = s.view(ctx, r, names); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Reachability reports, from memory alone, what is known of an unended
// execution's worker; ok is false for one the service does not watch (it
// has ended, or does not exist). It needs no database, so it answers
// during an outage too. It takes an id the control plane already holds:
// it does not check who may see the execution.
func (s *Service) Reachability(executionID string) (Reachability, bool) {
	return s.reachability(executionID, s.clock.Now())
}

func (s *Service) view(ctx context.Context, run execution.AgentRun, names workerNames) (RunView, error) {
	name, err := s.workerName(ctx, run, names)
	if err != nil {
		return RunView{}, err
	}
	execs, err := s.store.ListExecutions(ctx, run.ID, run.AccountID)
	if err != nil {
		return RunView{}, err
	}
	v := RunView{Run: run, WorkerName: name}
	if len(execs) == 0 {
		return v, nil
	}
	now := s.clock.Now()
	v.Execution = execs[len(execs)-1]
	if r, ok := s.reachability(v.Execution.ID, now); ok && v.Execution.State != execution.StateEnded {
		v.Reachability = &r
	}
	if v.Approvals, err = s.store.ListApprovalRequests(ctx, v.Execution.ID, run.AccountID); err != nil {
		return RunView{}, err
	}
	if v.Execution.EndedAt == nil {
		for _, a := range v.Approvals {
			if a.Pending() && a.ExpiresAt.After(now) {
				v.Waiting++
			}
		}
	}
	return v, nil
}

// workerName is the run's worker's shown name, read once per worker for
// the runs of one answer. A worker no longer found has no name.
func (s *Service) workerName(ctx context.Context, run execution.AgentRun, names workerNames) (string, error) {
	if name, ok := names[run.WorkerID]; ok {
		return name, nil
	}
	rec, err := s.store.GetWorker(ctx, run.WorkerID, run.AccountID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		rec = store.WorkerRecord{}
	case err != nil:
		return "", err
	}
	name := rec.Worker.ShownName()
	names[run.WorkerID] = name
	return name, nil
}

// Events returns a run's timeline from the ledger, oldest first: what the
// worker reported, in seq order, and what the control plane recorded.
func (s *Service) Events(ctx context.Context, runID, accountID string) ([]events.Event, error) {
	if _, err := s.store.GetAgentRun(ctx, runID, accountID); err != nil {
		return nil, err
	}
	execs, err := s.store.ListExecutions(ctx, runID, accountID)
	if err != nil {
		return nil, err
	}
	var out []events.Event
	for _, e := range execs {
		evts, err := s.store.ListExecutionEvents(ctx, e.ID, accountID)
		if err != nil {
			return nil, err
		}
		out = append(out, evts...)
	}
	return out, nil
}
