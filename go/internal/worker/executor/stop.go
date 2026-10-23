package executor

import (
	"context"
	"errors"
	"fmt"
	"time"

	acp "github.com/caelis-labs/acp-go-sdk"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor"
)

// Stopping (design §5). Cancel, the deadline, a revoke, the worker's own
// shutdown and an execution the control plane does not know all take the
// same escalation:
//
//  1. ACP session/cancel, sent explicitly (and repeated through the grace),
//     and every pending permission request answered cancelled;
//  2. CancelGrace (10 s) for the turn to end;
//  3. the containment's stop: SIGTERM to the scope's cgroup, TermGrace
//     (5 s), SIGKILL;
//  4. verification that the cgroup is empty. Only then is termination
//     verified; otherwise it is unverified, with the leftover PIDs.
//
// If the turn ends within the grace, the agent's stdin is closed so it can
// exit, and the containment is still stopped and verified.

// outcomeFor is the outcome of an execution stopped for reason.
func outcomeFor(reason StopReason) Outcome {
	switch reason {
	case StopWallClock:
		return OutcomeLimitReached
	case StopModeMismatch:
		return OutcomeFailed
	default: // cancelled, revoked, worker_shutdown, unknown_execution
		return OutcomeCancelled
	}
}

func (x *execution) stopped() StopReason {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.stopReason
}

// settle decides the execution's outcome, once its own end is known: a
// stop registered before it decides the outcome, whatever the turn ended
// with, and a stop after it changes nothing. A stop's event is buffered
// only if the stop was registered first, so a succeeded end never follows
// it. keepFailure keeps a failure from before the agent ran (its reason
// and error): the stop asked for an end the failure had already reached,
// and its cancel_requested event stays a request. It is idempotent.
func (x *execution) settle(end *EndReport, keepFailure bool) {
	x.mu.Lock()
	x.settled = true
	r := x.stopReason
	x.mu.Unlock()
	if r == "" || keepFailure {
		return
	}
	end.Outcome, end.StopReason = outcomeFor(r), r
	if r != StopModeMismatch {
		end.Error = ""
	}
}

// stop starts the escalation, once. The first reason wins, and only if
// the outcome is not settled yet. It returns at once; the execution's Done
// closes when it has ended.
//
// The reason, its event and the escalation's place in the wait group are
// taken under the execution's lock, against the run goroutine's settle:
// the stop either decides the end and is in its events, or does nothing.
// The run goroutine holds its own place in the wait group until it has
// settled and finished, so the Add here never follows Shutdown's Wait.
func (e *Executor) stop(x *execution, reason StopReason) {
	x.mu.Lock()
	if x.ended || x.settled || x.recovering || x.stopReason != "" {
		x.mu.Unlock()
		return
	}
	x.stopReason = reason
	close(x.stopCh)
	switch reason {
	case StopWallClock:
		x.emitLocked(Event{Kind: KindLimitReached, Limit: string(StopWallClock)})
	case StopModeMismatch:
		// The mode_changed event already says why.
	default:
		x.emitLocked(Event{Kind: KindCancelRequested, Reason: string(reason)})
	}
	e.wg.Add(1)
	x.mu.Unlock()
	go func() {
		defer e.wg.Done()
		e.escalate(x)
	}()
}

func (e *Executor) escalate(x *execution) {
	// session/cancel is sent explicitly: cancelling the prompt's Go context
	// would lose the turn's stopReason (spike). It is re-sent through the
	// grace: a stop can race the prompt request onto the wire, and an agent
	// ignores a cancel that arrives before the turn it is meant for. It is
	// a notification, so a repeat is harmless.
	deadline := time.Now().Add(e.cfg.CancelGrace)
	for {
		x.mu.Lock()
		conn, sid := x.conn, x.sessionID
		x.mu.Unlock()
		if conn != nil && sid != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			if err := conn.Cancel(ctx, acp.CancelNotification{SessionId: acp.SessionId(sid)}); err != nil {
				e.log.Warn("session/cancel failed", "execution_id", x.id, "err", err)
			}
			cancel()
		}
		wait := min(cancelResend, time.Until(deadline))
		if wait <= 0 {
			break
		}
		select {
		case <-x.promptDone:
			return // the run goroutine stops and verifies the rest
		case <-x.done:
			return
		case <-time.After(wait):
		}
	}
	e.log.Info("agent did not end its turn after session/cancel: stopping its containment", "execution_id", x.id)
	e.terminate(x, true)
}

// cancelResend is how often session/cancel is repeated during the grace.
const cancelResend = time.Second

// terminate stops the agent's containment and verifies it, once. Unless
// forced, the agent first gets ExitGrace to exit after its stdin closes.
func (e *Executor) terminate(x *execution, forced bool) supervisor.Termination {
	x.mu.Lock()
	proc := x.proc
	x.mu.Unlock()
	if proc == nil {
		return supervisor.Termination{Verified: true} // nothing was started
	}
	x.termOnce.Do(func() {
		_ = proc.Stdin.Close()
		if !forced {
			select {
			case <-proc.Exited():
			case <-time.After(e.cfg.ExitGrace):
			}
		}
		x.term = e.cfg.Containment.Stop(context.Background(), x.id, proc.Handle)
		if x.term.Detail != "" {
			e.log.Warn("stopping the execution", "execution_id", x.id,
				"verified", x.term.Verified, "leftover_pids", x.term.Leftover, "detail", x.term.Detail)
		}
		// A leftover holding the agent's stdout must not hold the ACP
		// connection open.
		_ = proc.Stdout.Close()
	})
	return x.term
}

// Cancel asks an execution to stop, as Stop does. It is idempotent and
// returns at once; Done closes when the execution has ended.
func (e *Executor) Cancel(executionID string) error {
	return e.Stop(executionID, StopCancelled)
}

// ErrRecovering is Stop's answer for an execution an earlier worker
// process ran, while this process recovers it. The recovery already stops
// whatever is left of it with the containment's stop, so the stop asked
// for adds nothing: no event, and not its reason. The end is recorded as
// worker_restarted (limit_reached if the backstop ended it) and reported
// only if it is verified (failure model F4, F12). Done closes when it has
// ended.
var ErrRecovering = errors.New("the execution is being recovered from an earlier worker process, and the recovery already stops it")

// Stop stops an execution for reason: StopCancelled, StopRevoked,
// StopWorkerShutdown or StopUnknownExecution (the control plane answered
// `unknown` on reconnect). The worktree is kept. Stopping an execution
// that has ended, or is already stopping, does nothing; one being
// recovered returns ErrRecovering.
func (e *Executor) Stop(executionID string, reason StopReason) error {
	x, err := e.get(executionID)
	if err != nil {
		return err
	}
	x.mu.Lock()
	recovering := x.recovering && !x.ended
	x.mu.Unlock()
	if recovering {
		return fmt.Errorf("stop %s: %w", executionID, ErrRecovering)
	}
	e.stop(x, reason)
	return nil
}

// Shutdown stops every running execution for reason (StopWorkerShutdown,
// or StopRevoked on the exit-3 path), waits until each has ended and its
// end is recorded, and releases the buffers. Every step of the escalation
// is bounded, so this is too.
func (e *Executor) Shutdown(reason StopReason) error {
	e.mu.Lock()
	e.closed = true
	running := make([]*execution, 0, len(e.execs))
	for _, x := range e.execs {
		running = append(running, x)
	}
	e.mu.Unlock()
	for _, x := range running {
		e.stop(x, reason)
	}
	e.wg.Wait()
	return e.closeAll()
}

// Close is Shutdown for the worker's own shutdown.
func (e *Executor) Close() error {
	return e.Shutdown(StopWorkerShutdown)
}
