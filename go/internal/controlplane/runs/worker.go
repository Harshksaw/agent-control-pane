package runs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
)

// The worker side: Service is the gateway's ExecutionHandler and
// ExecutionLiveness. The gateway calls these from the connection's read
// loop, one message at a time per worker, and only for the worker's current
// connection that negotiated managed_runs.

var (
	_ gateway.ExecutionHandler  = (*Service)(nil)
	_ gateway.ExecutionLiveness = (*Service)(nil)
)

var errOffline = gateway.ErrWorkerOffline

// reporter is who sent a message, from the connection the gateway
// authenticated: never from the message (PR #45).
func reporter(from gateway.Sender) store.Reporter {
	return store.Reporter{WorkerID: from.WorkerID, SessionID: from.WorkerSessionID, InstanceID: from.InstanceID}
}

// Heard implements gateway.ExecutionLiveness: a heartbeat renews every
// execution the worker's connection holds. It needs no database.
func (s *Service) Heard(_ context.Context, from gateway.Sender) {
	s.heardWorker(from.WorkerID, s.clock.Now())
}

// Gone implements gateway.ExecutionLiveness.
func (s *Service) Gone(_ context.Context, from gateway.Sender) {
	s.gone(from.WorkerID)
	s.mu.Lock()
	delete(s.retry, from.WorkerID)
	for id, w := range s.replay {
		if w == from.WorkerID {
			delete(s.replay, id) // the next connection's continue replays it
		}
	}
	for id, w := range s.redecide {
		if w == from.WorkerID {
			delete(s.redecide, id) // the next hello sends it again
		}
	}
	s.mu.Unlock()
}

// FromWorker implements gateway.ExecutionHandler.
func (s *Service) FromWorker(ctx context.Context, from gateway.Sender, msg *workerv1.WorkerMessage) {
	log := s.log.With(slog.String(logging.WorkerID, from.WorkerID), slog.String(logging.WorkerSessionID, from.WorkerSessionID),
		slog.String("instance_id", from.InstanceID))
	switch b := msg.GetBody().(type) {
	case *workerv1.WorkerMessage_HeldExecutions:
		if err := s.answerHeld(ctx, from, b.HeldExecutions); err != nil {
			log.Error("answer held executions; retrying", slog.Any("error", err))
			s.mu.Lock()
			s.retry[from.WorkerID] = heldRetry{from: from, msg: b.HeldExecutions}
			s.mu.Unlock()
			return
		}
		s.mu.Lock()
		delete(s.retry, from.WorkerID)
		s.mu.Unlock()
	case *workerv1.WorkerMessage_ExecutionAccepted:
		s.accepted(ctx, from, b.ExecutionAccepted, log)
	case *workerv1.WorkerMessage_ExecutionRefused:
		s.refused(ctx, from, b.ExecutionRefused, log)
	case *workerv1.WorkerMessage_ExecutionEvent:
		s.event(ctx, from, b.ExecutionEvent, log)
	case *workerv1.WorkerMessage_ApprovalAsked:
		s.approvalAsked(ctx, from, b.ApprovalAsked, log)
	case *workerv1.WorkerMessage_ExecutionEnded:
		s.ended(ctx, from, b.ExecutionEnded, log)
	default:
		log.Debug("ignoring an unknown execution message", slog.String("body", fmt.Sprintf("%T", msg.GetBody())))
	}
}

// heldRetry is a HeldExecutions to answer again.
type heldRetry struct {
	from gateway.Sender
	msg  *executionv1.HeldExecutions
}

func (s *Service) retryHeld(ctx context.Context) {
	s.mu.Lock()
	pending := make([]heldRetry, 0, len(s.retry))
	for _, r := range s.retry {
		pending = append(pending, r)
	}
	s.mu.Unlock()
	for _, r := range pending {
		if err := s.answerHeld(ctx, r.from, r.msg); err != nil {
			continue
		}
		s.mu.Lock()
		if cur, ok := s.retry[r.from.WorkerID]; ok && cur.msg == r.msg {
			delete(s.retry, r.from.WorkerID)
		}
		s.mu.Unlock()
	}
}

// answerHeld is the reconnect sequence (design §4): each execution the
// worker holds is answered continue (from last_contiguous_seq + 1), cancel
// (a pending cancel intent on one that has not ended) or unknown (no such
// execution, or another worker's). Then dispatches still dispatched, and
// pending cancels, are sent again: the worker may not have listed them
// (D-063). It sends nothing until it has read everything, so a database
// failure leaves nothing half answered, and the caller retries.
func (s *Service) answerHeld(ctx context.Context, from gateway.Sender, held *executionv1.HeldExecutions) error {
	type item struct {
		e   execution.Execution
		run execution.AgentRun
	}
	var (
		answers   []*executionv1.HeldExecutionsReply_Answer
		listed    = map[string]bool{}
		decisions []*workerv1.ControlPlaneMessage
	)
	for _, h := range held.GetExecutions() {
		id := h.GetExecutionId()
		a := &executionv1.HeldExecutionsReply_Answer{ExecutionId: id, Action: executionv1.HeldExecutionsReply_ACTION_UNKNOWN}
		answers = append(answers, a)
		e, err := s.store.GetExecutionUnscoped(ctx, id)
		switch {
		case errors.Is(err, store.ErrNotFound):
			continue
		case err != nil:
			return err
		case e.WorkerID != from.WorkerID:
			continue // not this worker's: as unknown to it as a made-up id
		}
		run, err := s.store.GetAgentRunUnscoped(ctx, e.RunID)
		if err != nil {
			return err
		}
		listed[id] = true
		// An ended execution, lost included, is continued too: its events
		// and end are still taken, late if need be (design §3).
		a.Action, a.LastContiguousSeq = executionv1.HeldExecutionsReply_ACTION_CONTINUE, e.LastContiguousSeq
		if run.CancelRequestedAt != nil && e.State != execution.StateEnded {
			a.Action = executionv1.HeldExecutionsReply_ACTION_CANCEL
		}
		if a.Action == executionv1.HeldExecutionsReply_ACTION_CONTINUE && e.State != execution.StateEnded {
			// A person's decision the worker may not have got: sent again
			// while its request is pending here (design §6).
			d, err := s.undecided(ctx, e, run)
			if err != nil {
				return err
			}
			decisions = append(decisions, d...)
		}
	}
	unended, err := s.store.ListUnendedExecutionsUnscoped(ctx)
	if err != nil {
		return err
	}
	var resend []item
	for _, e := range unended {
		if e.WorkerID != from.WorkerID {
			continue
		}
		run, err := s.store.GetAgentRunUnscoped(ctx, e.RunID)
		if err != nil {
			return err
		}
		resend = append(resend, item{e, run})
	}

	_ = s.send(from.WorkerID, heldReplyMsg(answers))
	s.holds(from.WorkerID, listed, s.clock.Now())
	for _, d := range decisions {
		_ = s.send(from.WorkerID, d)
	}
	for _, it := range resend {
		if it.e.State == execution.StateDispatched {
			s.dispatch(it.run, it.e)
		}
		// A listed one with a pending cancel was answered cancel. One still
		// dispatched gets its cancel after its dispatch, so the worker
		// stops what it starts, or what it already had.
		if it.run.CancelRequestedAt != nil && (!listed[it.e.ID] || it.e.State == execution.StateDispatched) {
			_ = s.send(from.WorkerID, cancelMsg(it.e.ID))
		}
	}
	return nil
}

// apply applies reports from the worker to an execution, and the matching
// run transition, in one transaction (the store's execution methods leave
// the run alone). before is the execution as last read, which tells what
// the reports changed. A new end is recorded in the ledger.
func (s *Service) apply(ctx context.Context, from gateway.Sender, before execution.Execution, rs []execution.Report, x endExtra) (execution.Execution, error) {
	now := s.clock.Now()
	rep := reporter(from)
	var after execution.Execution
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		e := before
		for _, r := range rs {
			var err error
			if e, err = tx.ReportExecution(ctx, before.ID, rep, r, now); err != nil {
				return err
			}
		}
		after = e
		if err := s.followRun(ctx, tx, e, now); err != nil {
			return err
		}
		if !newEnd(before, e) {
			return nil
		}
		x.recovery = e.RecoveringInstanceID != "" && before.RecoveringInstanceID == ""
		if err := tx.AppendEvents(ctx, endedEvent(e, now, x)); err != nil {
			return err
		}
		// The worker answers every request before its end, in the events
		// up to the end's last_seq. Those all stored, or never coming (a
		// recovery end: the accepting instance is gone), whatever is still
		// pending will not be answered.
		if x.recovery || e.LastContiguousSeq >= x.lastSeq {
			return s.closeApprovals(ctx, tx, e.ID, now)
		}
		return nil
	})
	if err != nil {
		return before, err
	}
	s.observe(after, now)
	return after, nil
}

// newEnd reports whether after records an end before did not: the first
// end, or a true one replacing lost.
func newEnd(before, after execution.Execution) bool {
	return after.State == execution.StateEnded &&
		(before.State != execution.StateEnded || (before.Outcome == execution.OutcomeLost && after.Outcome != execution.OutcomeLost))
}

// followRun moves the run after its execution, under the run's lock (after
// the execution's, as store.Tx orders them).
func (s *Service) followRun(ctx context.Context, tx store.Tx, e execution.Execution, at time.Time) error {
	run, err := tx.GetAgentRunForUpdate(ctx, e.RunID)
	if err != nil {
		return err
	}
	next, err := runAfter(run, e, at)
	if err != nil {
		return err
	}
	if next.State == run.State && next.Outcome == run.Outcome && next.StopReason == run.StopReason {
		return nil
	}
	return tx.UpdateAgentRun(ctx, next)
}

// runAfter is the run transition that follows its execution's state.
func runAfter(run execution.AgentRun, e execution.Execution, at time.Time) (execution.AgentRun, error) {
	switch {
	case e.State == execution.StateEnded && run.State != execution.RunEnded:
		return run.End(e.Outcome, e.StopReason, at)
	case e.State == execution.StateEnded && run.Outcome == execution.OutcomeLost && e.Outcome != execution.OutcomeLost:
		return run.ReplaceLost(e.Outcome, e.StopReason, at) // a late report (design §3)
	case e.State != execution.StateDispatched && e.State != execution.StateEnded && run.State == execution.RunQueued:
		return run.Start()
	}
	return run, nil
}

// lookup reads the execution a message is about. ok is false if there is
// nothing to do: it is unknown (the worker learns that from its next
// HeldExecutionsReply), or the read failed, and then retry arranges for
// the worker to send it again.
func (s *Service) lookup(ctx context.Context, id string, log *slog.Logger, retry func()) (execution.Execution, bool) {
	e, err := s.store.GetExecutionUnscoped(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		log.Warn("report about an unknown execution ignored", slog.String(logging.ExecutionID, id))
		return e, false
	case err != nil:
		log.Error("read execution", slog.String(logging.ExecutionID, id), slog.Any("error", err))
		retry()
		return e, false
	}
	return e, true
}

// refusedLog logs a report the store or the domain would not apply. A
// fenced sender is a warning (a second copy of the worker, F12); anything
// else from the worker is an error in what it sent, or the store's.
func refusedLog(log *slog.Logger, what, id string, err error) {
	if errors.Is(err, execution.ErrReportRefused) {
		log.Warn(what+" refused", slog.String(logging.ExecutionID, id), slog.Any("error", err))
		return
	}
	log.Error(what+" not applied", slog.String(logging.ExecutionID, id), slog.Any("error", err))
}

// permanent reports whether err is the worker's fault or the domain's verdict
// (the report will not be applied however often it is sent), rather than
// the store failing to apply it.
func permanent(err error) bool {
	return errors.Is(err, execution.ErrReportRefused) || errors.Is(err, execution.ErrIllegalTransition) ||
		errors.Is(err, execution.ErrInvalidEnd) || errors.Is(err, execution.ErrInvalidSeq)
}

func (s *Service) accepted(ctx context.Context, from gateway.Sender, m *executionv1.ExecutionAccepted, log *slog.Logger) {
	id := m.GetExecutionId()
	before, ok := s.lookup(ctx, id, log, func() { s.resendLater(id) })
	if !ok {
		return
	}
	// The answer to every dispatch, repeats included: apply only what is
	// new, so a repeat is harmless. An ended one's end follows it as an
	// ExecutionEnded, after its events.
	var rs []execution.Report
	if before.InstanceID == "" {
		rs = append(rs, execution.Accepted{InstanceID: m.GetInstanceId()})
		// Only the accepting instance says it runs; a restarted one relaying
		// the acceptance may send nothing but the end.
		if m.GetState() == executionv1.ExecutionAccepted_STATE_RUNNING && before.State == execution.StateDispatched &&
			from.InstanceID == m.GetInstanceId() {
			rs = append(rs, execution.Running{})
		}
	} else if before.InstanceID != m.GetInstanceId() {
		log.Warn("acceptance names another instance than the one recorded; ignored", slog.String(logging.ExecutionID, id),
			slog.String("recorded_instance_id", before.InstanceID), slog.String("named_instance_id", m.GetInstanceId()))
	} else if m.GetState() == executionv1.ExecutionAccepted_STATE_RUNNING && before.State == execution.StateAccepted &&
		from.InstanceID == before.InstanceID {
		rs = append(rs, execution.Running{})
	}
	after := before
	if len(rs) > 0 {
		var err error
		if after, err = s.apply(ctx, from, before, rs, endExtra{}); err != nil {
			refusedLog(log, "execution acceptance", id, err)
			if !permanent(err) {
				s.resendLater(id) // its answer comes again with the dispatch
			}
			return
		}
		if before.InstanceID == "" {
			log.Info("execution accepted", slog.String(logging.ExecutionID, id), slog.String("accepted_by", after.InstanceID),
				slog.Bool("received_late", after.ReceivedLate))
		}
	} else {
		s.heardAbout(id, from.WorkerID, s.clock.Now())
	}
	if after.State == execution.StateEnded {
		return
	}
	if run, err := s.store.GetAgentRunUnscoped(ctx, after.RunID); err == nil && run.CancelRequestedAt != nil {
		_ = s.send(from.WorkerID, cancelMsg(id)) // asked for before it was accepted
	}
}

func (s *Service) refused(ctx context.Context, from gateway.Sender, m *executionv1.ExecutionRefused, log *slog.Logger) {
	id := m.GetExecutionId()
	before, ok := s.lookup(ctx, id, log, func() { s.resendLater(id) })
	if !ok {
		return
	}
	if before.State == execution.StateEnded && before.StopReason == execution.StopRefused {
		return // a repeat
	}
	x := endExtra{refusal: refusalName(m.GetReason()), detail: m.GetDetail()}
	if _, err := s.apply(ctx, from, before, []execution.Report{execution.Refused{}}, x); err != nil {
		refusedLog(log, "execution refusal", id, err)
		if !permanent(err) {
			s.resendLater(id)
		}
		return
	}
	log.Info("worker refused the execution", slog.String(logging.ExecutionID, id),
		slog.String("reason", x.refusal), slog.String("detail", logging.Redact(m.GetDetail())))
}

// ended applies an end report and acknowledges it per D-039: end_recorded
// only once every event up to its last_seq is stored, except for an end
// from an instance other than the accepting one, whose missing events can
// never arrive. An end identical to the stored one changes nothing and is
// acknowledged the same way (D-064).
func (s *Service) ended(ctx context.Context, from gateway.Sender, m *executionv1.ExecutionEnded, log *slog.Logger) {
	id := m.GetExecutionId()
	r, err := endReport(m)
	if err != nil {
		log.Error("invalid end report", slog.String(logging.ExecutionID, id), slog.Any("error", err))
		return
	}
	before, ok := s.lookup(ctx, id, log, func() { s.askReplay(id, from.WorkerID) })
	if !ok {
		return
	}
	after := before
	repeat := before.RepeatsEnd(from.WorkerID, from.InstanceID, r)
	if repeat {
		s.heardAbout(id, from.WorkerID, s.clock.Now())
	} else {
		if m.GetRecovery() != (before.InstanceID != "" && before.InstanceID != from.InstanceID) {
			log.Warn("end report's recovery flag disagrees with who accepted the execution; the instance decides",
				slog.String(logging.ExecutionID, id), slog.Bool("recovery", m.GetRecovery()))
		}
		x := endExtra{lastSeq: m.GetLastSeq(), detail: m.GetDetail()}
		if after, err = s.apply(ctx, from, before, []execution.Report{r}, x); err != nil {
			if errors.Is(err, execution.ErrReportRefused) && before.InstanceID == "" {
				// Before its acceptance on this connection, like an event.
				log.Debug("end before the execution's acceptance dropped", slog.String(logging.ExecutionID, id))
				return
			}
			refusedLog(log, "end report", id, err)
			if !permanent(err) {
				s.askReplay(id, from.WorkerID) // the end follows the replayed events
			}
			return
		}
		log.Info("execution ended", slog.String(logging.ExecutionID, id), slog.String("outcome", string(after.Outcome)),
			slog.String("stop_reason", string(after.StopReason)), slog.Bool("received_late", after.ReceivedLate),
			slog.Bool("recovery", after.RecoveringInstanceID != "" && before.RecoveringInstanceID == ""))
	}
	recorded := from.InstanceID != after.InstanceID || after.LastContiguousSeq >= m.GetLastSeq()
	s.mu.Lock()
	if recorded {
		delete(s.ends, id)
	} else {
		s.ends[id] = m.GetLastSeq()
	}
	s.mu.Unlock()
	if recorded && repeat {
		// A repeat of an end stored before all its events, whose events
		// may have completed when this service was not waiting for them
		// (it restarted since): close what they left unanswered now. A
		// repeat after the close finds nothing.
		err := s.store.InTx(ctx, func(tx store.Tx) error { return s.closeApprovals(ctx, tx, id, s.clock.Now()) })
		if err != nil {
			log.Error("close the approval requests of an ended execution", slog.String(logging.ExecutionID, id), slog.Any("error", err))
		}
	}
	if !recorded {
		log.Info("end stored before all its events; end_recorded waits for them", slog.String(logging.ExecutionID, id),
			slog.Uint64("last_contiguous_seq", after.LastContiguousSeq), slog.Uint64("last_seq", m.GetLastSeq()))
		s.askReplay(id, from.WorkerID)
	}
	_ = s.send(from.WorkerID, ackMsg(id, after.LastContiguousSeq, recorded))
}

// endRecorded reports whether an ack at lastContiguous completes the
// timeline of an end stored before all its events, and forgets it if so.
func (s *Service) endRecorded(id string, lastContiguous uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	lastSeq, ok := s.ends[id]
	if !ok || lastContiguous < lastSeq {
		return false
	}
	delete(s.ends, id)
	return true
}

func (s *Service) event(ctx context.Context, from gateway.Sender, m *executionv1.ExecutionEvent, log *slog.Logger) {
	id := m.GetExecutionId()
	before, ok := s.lookup(ctx, id, log, func() { s.askReplay(id, from.WorkerID) })
	if !ok {
		return
	}
	ev := storedEvent(m)
	rep := reporter(from)
	now := s.clock.Now()

	var (
		ing   store.EventIngest
		after = before
	)
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		var err error
		if ing, err = tx.AppendExecutionEvents(ctx, id, rep, ev); err != nil {
			return err
		}
		if len(ing.Accepted) == 0 {
			return nil
		}
		var state execution.Report
		switch k := m.GetKind().(type) {
		case *executionv1.ExecutionEvent_Started:
			state = execution.Running{WorktreePath: k.Started.GetWorktreePath(), Branch: k.Started.GetBranch()}
		case *executionv1.ExecutionEvent_LimitReached:
			state = execution.Stopping{}
		}
		if state != nil {
			// Already there, or past it, is fine: the event is the record.
			e, err := tx.ReportExecution(ctx, id, rep, state, now)
			switch {
			case errors.Is(err, execution.ErrIllegalTransition):
			case err != nil:
				return err
			default:
				after = e
				if err := s.followRun(ctx, tx, e, now); err != nil {
					return err
				}
			}
		}
		// The request or answer the event carries, in the event's own
		// transaction: stored with it or not at all, so a replay of the
		// event redoes it. After the run's lock (store.Tx's order).
		if err := s.approvalEffects(ctx, tx, from, m, now, log); err != nil {
			return err
		}
		if before.State == execution.StateEnded {
			// The events an end stored ahead of them was waiting for: once
			// they are all here, and their answers recorded just above,
			// close what they left unanswered.
			s.mu.Lock()
			lastSeq, waiting := s.ends[id]
			s.mu.Unlock()
			if waiting && ing.LastContiguousSeq >= lastSeq {
				return s.closeApprovals(ctx, tx, id, now)
			}
		}
		return nil
	})
	switch {
	case err == nil:
	case errors.Is(err, execution.ErrReportRefused) && before.InstanceID == "":
		// Before its acceptance on this connection (proto ExecutionEvent):
		// dropped, and sent again after the acceptance.
		log.Debug("event before the execution's acceptance dropped", slog.String(logging.ExecutionID, id), slog.Uint64("seq", m.GetSeq()))
		return
	case permanent(err):
		refusedLog(log, "execution event", id, err)
		return
	default:
		// The store failed: the worker sends nothing again on its own
		// while connected, so ask it to once the store is back.
		refusedLog(log, "execution event", id, err)
		s.askReplay(id, from.WorkerID)
		return
	}
	if after.State != before.State {
		s.observe(after, now)
	} else {
		s.heardAbout(id, from.WorkerID, now)
	}
	if len(ing.IntegrityErrors) > 0 {
		log.Error("integrity error: events reported again with different content; the stored ones are kept",
			slog.String(logging.ExecutionID, id), slog.Any("seqs", ing.IntegrityErrors))
	}
	if len(ing.Early) > 0 {
		// An event before it was lost on the way (its store failed): ask
		// for everything from what is stored.
		s.askReplay(id, from.WorkerID)
	}
	_ = s.send(from.WorkerID, ackMsg(id, ing.LastContiguousSeq, s.endRecorded(id, ing.LastContiguousSeq)))
}

// approvalEffects stores, in tx (the event's), the approval request an
// approval_asked event carries and the worker's answer an approval_answered
// event carries. What the worker got wrong, or what is already there (a
// request that also arrived on its own, an answer to a request already
// answered or closed), is logged and leaves the event standing; only the
// store failing fails tx, and with it the event, which the worker then
// sends again. A too-late decision is in the event alone: it answers
// nothing.
func (s *Service) approvalEffects(ctx context.Context, tx store.Tx, from gateway.Sender, m *executionv1.ExecutionEvent, now time.Time, log *slog.Logger) error {
	switch k := m.GetKind().(type) {
	case *executionv1.ExecutionEvent_ApprovalAsked:
		if k.ApprovalAsked.GetExecutionId() != m.GetExecutionId() {
			log.Warn("approval request names another execution than its event; not stored",
				slog.String(logging.ExecutionID, m.GetExecutionId()), slog.String("approval_request_id", k.ApprovalAsked.GetApprovalId()))
			return nil
		}
		return s.insertRequest(ctx, tx, from, k.ApprovalAsked, now, log)
	case *executionv1.ExecutionEvent_ApprovalAnswered:
		a := k.ApprovalAnswered
		if a.GetApprovalId() == "" {
			return nil
		}
		if a.GetOutcome() == executionv1.ApprovalOutcome_APPROVAL_OUTCOME_TOO_LATE {
			log.Info("a person's approval decision reached the worker too late", slog.String(logging.ExecutionID, m.GetExecutionId()),
				slog.String("approval_request_id", a.GetApprovalId()))
			return nil
		}
		o, by, ok := answer(a)
		if !ok {
			log.Warn("approval answer cannot be recorded as reported", slog.String("approval_request_id", a.GetApprovalId()),
				slog.String("outcome", a.GetOutcome().String()))
			return nil
		}
		at := time.UnixMilli(m.GetTimeUnixMs()).UTC()
		_, err := tx.DecideApprovalRequest(ctx, reporter(from), a.GetApprovalId(), o, by, at)
		switch {
		case err == nil, errors.Is(err, approval.ErrAlreadyDecided), errors.Is(err, store.ErrNotFound):
			return nil
		case errors.Is(err, store.ErrForbidden), errors.Is(err, approval.ErrInvalidDecision), permanent(err):
			refusedLog(log, "approval answer", m.GetExecutionId(), err)
			return nil
		}
		return err
	}
	return nil
}

// closeApprovals closes, in tx, the execution's requests still pending:
// its worker can no longer answer them.
func (s *Service) closeApprovals(ctx context.Context, tx store.Tx, id string, at time.Time) error {
	closed, err := tx.CloseApprovalRequests(ctx, id, at)
	if err != nil {
		return err
	}
	if len(closed) > 0 {
		s.log.Info("approval requests left unanswered by the execution's end closed as cancelled",
			slog.String(logging.ExecutionID, id), slog.Int("count", len(closed)))
	}
	return nil
}

func (s *Service) approvalAsked(ctx context.Context, from gateway.Sender, m *executionv1.ApprovalAsked, log *slog.Logger) {
	s.storeRequest(ctx, from, m, log)
	s.heardAbout(m.GetExecutionId(), from.WorkerID, s.clock.Now())
}

// storeRequest stores a pending approval request that arrived on its own,
// once. One the store fails to take comes again with the next take-up, and
// in its event.
func (s *Service) storeRequest(ctx context.Context, from gateway.Sender, m *executionv1.ApprovalAsked, log *slog.Logger) {
	err := s.store.InTx(ctx, func(tx store.Tx) error { return s.insertRequest(ctx, tx, from, m, s.clock.Now(), log) })
	if err != nil {
		refusedLog(log, "approval request", m.GetExecutionId(), err)
	}
}

// insertRequest stores, in tx, a pending request received at now. Only
// the store failing is an error: a request already stored, one the worker
// got wrong, or one refused as not from the execution's writer is logged.
func (s *Service) insertRequest(ctx context.Context, tx store.Tx, from gateway.Sender, m *executionv1.ApprovalAsked, now time.Time, log *slog.Logger) error {
	req, err := request(m, now)
	if err != nil {
		log.Warn("approval request not stored", slog.String(logging.ExecutionID, m.GetExecutionId()), slog.Any("error", err))
		return nil
	}
	err = tx.InsertApprovalRequest(ctx, reporter(from), req)
	switch {
	case err == nil, errors.Is(err, store.ErrConflict):
		return nil
	case errors.Is(err, approval.ErrInvalidRequest), permanent(err), errors.Is(err, store.ErrNotFound):
		refusedLog(log, "approval request", req.ExecutionID, err)
		return nil
	}
	return err
}
