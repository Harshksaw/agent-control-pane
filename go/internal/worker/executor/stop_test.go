//go:build unix

package executor_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor/acptest"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor"
)

func hasEvent(evs []executor.Event, k executor.Kind, match func(executor.Event) bool) bool {
	return slices.ContainsFunc(evs, func(e executor.Event) bool { return e.Kind == k && (match == nil || match(e)) })
}

// waitRunning waits until the agent is in its session.
func (h *harness) waitRunning(id string) executor.Record {
	h.t.Helper()
	var rec executor.Record
	waitFor(h.t, func() bool {
		rec, _ = h.ex.Record(id)
		return rec.State == executor.StateRunning && rec.SessionID != ""
	})
	return rec
}

// waitInTurn waits until the agent's turn is under way: the wait scenario
// has started its tool call, so the prompt has reached the agent. The
// session being recorded (waitRunning) is not enough: the prompt is sent
// after that, and a stop before it is never sent ends the run without a
// turn, so without the turn's own stopReason.
func (h *harness) waitInTurn(id string) {
	h.t.Helper()
	waitFor(h.t, func() bool {
		evs, _ := h.ex.Events(id, 0)
		return hasEvent(evs, executor.KindToolCall, nil)
	})
}

// A cooperative agent ends its turn on the explicit session/cancel, well
// within the grace, and the turn's own stopReason is kept.
func TestCancelEndsACooperativeTurn(t *testing.T) {
	h := newHarness(t, withTimings(10*time.Second, 0))
	d := h.dispatch("scenario:wait file=" + filepath.Join(t.TempDir(), "never"))
	h.ex.Dispatch(d)
	h.waitInTurn(d.ExecutionID)
	start := time.Now()
	if err := h.ex.Cancel(d.ExecutionID); err != nil {
		t.Fatal(err)
	}
	_ = h.ex.Cancel(d.ExecutionID) // idempotent
	rec := h.wait(d.ExecutionID)
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("cancel took %s: the turn was not ended by session/cancel", took)
	}
	if e := rec.End; e.Outcome != executor.OutcomeCancelled || e.StopReason != executor.StopCancelled || e.AgentStopReason != "cancelled" {
		t.Fatalf("end = %+v", e)
	}
	h.sender.waitEnds(t, 1)
	sent, _ := h.sender.snapshot()
	if !hasEvent(sent, executor.KindCancelRequested, func(e executor.Event) bool { return e.Reason == "cancelled" }) {
		t.Fatalf("no cancel_requested: %v", kinds(sent))
	}
	if _, err := os.Stat(rec.End.Worktree); err != nil {
		t.Fatalf("worktree gone after a cancel: %v", err)
	}
}

func TestDeadlineIsLimitReached(t *testing.T) {
	h := newHarness(t)
	d := h.dispatch("scenario:wait file=" + filepath.Join(t.TempDir(), "never"))
	d.Limits.Duration = 300 * time.Millisecond
	h.ex.Dispatch(d)
	rec := h.wait(d.ExecutionID)
	if e := rec.End; e.Outcome != executor.OutcomeLimitReached || e.StopReason != executor.StopWallClock {
		t.Fatalf("end = %+v", e)
	}
	h.sender.waitEnds(t, 1)
	sent, _ := h.sender.snapshot()
	if !hasEvent(sent, executor.KindLimitReached, func(e executor.Event) bool { return e.Limit == "wall_clock" }) {
		t.Fatalf("no limit_reached: %v", kinds(sent))
	}
}

// blockingApprover never decides on its own.
type blockingApprover struct{ asked chan struct{} }

func (b blockingApprover) Decide(ctx context.Context, _ executor.PermissionRequest) executor.Decision {
	b.asked <- struct{}{}
	<-ctx.Done()
	return executor.Decision{OptionID: "allow", By: "late"}
}

// A stop answers a pending permission request as cancelled, whatever the
// approver would have said.
func TestStopAnswersPendingPermissionsCancelled(t *testing.T) {
	asked := make(chan struct{}, 1)
	h := newHarness(t, func(h *harness) { h.cfg.Approver = blockingApprover{asked: asked} })
	d := h.dispatch("scenario:permission count=1")
	h.ex.Dispatch(d)
	select {
	case <-asked:
	case <-time.After(20 * time.Second):
		t.Fatal("no permission request")
	}
	_ = h.ex.Cancel(d.ExecutionID)
	rec := h.wait(d.ExecutionID)
	if rec.End.Outcome != executor.OutcomeCancelled {
		t.Fatalf("end = %+v", rec.End)
	}
	h.sender.waitEnds(t, 1)
	sent, _ := h.sender.snapshot()
	if !hasEvent(sent, executor.KindApprovalAnswered, func(e executor.Event) bool { return e.Approval.Decision == "cancelled" }) {
		t.Fatalf("pending request not answered cancelled: %v", kinds(sent))
	}
	if last := sent[len(sent)-1]; last.Message == nil || last.Message.Text != "outcomes=cancelled" {
		t.Fatalf("agent saw = %+v", last)
	}
}

// Revoke, the worker's own shutdown and an unknown execution take the same
// escalation, each recorded with its reason, and keep the worktree.
func TestEveryStopReasonTakesTheEscalation(t *testing.T) {
	h := newHarness(t)
	never := filepath.Join(t.TempDir(), "never")
	unknown := h.dispatch("scenario:wait file=" + never)
	h.ex.Dispatch(unknown)
	h.waitRunning(unknown.ExecutionID)
	if err := h.ex.Stop(unknown.ExecutionID, executor.StopUnknownExecution); err != nil {
		t.Fatal(err)
	}
	if rec := h.wait(unknown.ExecutionID); rec.End.Outcome != executor.OutcomeCancelled || rec.End.StopReason != executor.StopUnknownExecution {
		t.Fatalf("unknown: %+v", rec.End)
	}

	for _, reason := range []executor.StopReason{executor.StopRevoked, executor.StopWorkerShutdown} {
		d := h.dispatch("scenario:wait file=" + never)
		h.ex.Dispatch(d)
		h.waitRunning(d.ExecutionID)
		if reason == executor.StopRevoked {
			if err := h.ex.Shutdown(reason); err != nil {
				t.Fatal(err)
			}
		} else if err := h.ex.Close(); err != nil {
			t.Fatal(err)
		}
		rec, _ := h.ex.Record(d.ExecutionID)
		if rec.State != executor.StateEnded || rec.End.StopReason != reason || rec.End.Outcome != executor.OutcomeCancelled {
			t.Fatalf("%s: record = %+v", reason, rec)
		}
		if r := h.ex.Dispatch(h.dispatch("scenario:tool")); r.Refused == "" {
			t.Fatalf("%s: a closed executor accepted a dispatch", reason)
		}
		h.start()
	}
}

// The process-group fallback cannot reach a child that left its session:
// the stop is unverified, and names it.
func TestFallbackStopReportsTheEscapedChild(t *testing.T) {
	h := newHarness(t, withTimings(300*time.Millisecond, 0))
	pidfile := filepath.Join(t.TempDir(), "pids")
	d := h.dispatch("scenario:long-child ignore-cancel=1 setsid=1 pidfile=" + pidfile)
	t.Cleanup(func() {
		for _, pid := range supervisor.Tagged(d.ExecutionID) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	h.ex.Dispatch(d)
	var inherit, detached int
	waitFor(t, func() bool {
		var err error
		inherit, detached, err = acptest.ReadPIDFile(pidfile)
		return err == nil
	})
	_ = h.ex.Cancel(d.ExecutionID)
	rec := h.wait(d.ExecutionID)
	e := rec.End
	if e.Termination != executor.TerminationUnverified || e.Outcome != executor.OutcomeCancelled {
		t.Fatalf("end = %+v", e)
	}
	if !slices.Contains(e.LeftoverPIDs, detached) || slices.Contains(e.LeftoverPIDs, inherit) {
		t.Fatalf("leftover = %v, want the setsid child %d and not the group's %d", e.LeftoverPIDs, detached, inherit)
	}
}

// A stop that arrives after the turn ended on its own, while the agent is
// still exiting, changes nothing: the natural end wins, and the events
// agree with it. A stop that wins is in the events and decides the end.
func TestStopRacingTheNaturalEndIsConsistent(t *testing.T) {
	h := newHarness(t, withAgentEnv("ACPTEST_EXIT_DELAY=1500ms"))
	file := filepath.Join(t.TempDir(), "go")
	d := h.dispatch("scenario:wait file=" + file)
	h.ex.Dispatch(d)
	h.waitInTurn(d.ExecutionID)
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// The final message is buffered once the prompt has returned.
	waitFor(t, func() bool {
		evs, _ := h.ex.Events(d.ExecutionID, 0)
		return hasEvent(evs, executor.KindMessage, func(e executor.Event) bool { return e.Message.Final })
	})
	if err := h.ex.Cancel(d.ExecutionID); err != nil {
		t.Fatal(err)
	}
	rec := h.wait(d.ExecutionID)
	evs, err := h.ex.Events(d.ExecutionID, 0)
	if err != nil {
		t.Fatal(err)
	}
	cancelled := hasEvent(evs, executor.KindCancelRequested, nil)
	switch rec.End.Outcome {
	case executor.OutcomeSucceeded:
		if cancelled {
			t.Fatalf("the end says %s/%s, but the events hold cancel_requested: %v", rec.End.Outcome, rec.End.StopReason, kinds(evs))
		}
	case executor.OutcomeCancelled:
		if !cancelled {
			t.Fatalf("cancelled without cancel_requested: %v", kinds(evs))
		}
	default:
		t.Fatalf("end = %+v", rec.End)
	}
	if last := evs[len(evs)-1].Last(); last != rec.End.LastSeq {
		t.Fatalf("last event %d, end says %d", last, rec.End.LastSeq)
	}
}

// An execution that ended under an earlier worker process is loaded ended:
// a stop, or the worker's own shutdown, adds nothing after its end report
// and starts no escalation.
func TestStopLeavesAnEndedExecutionAloneAfterARestart(t *testing.T) {
	h := newHarness(t, withTimings(5*time.Second, 0))
	d, rec := h.run("scenario:tool")
	h.restart()
	if err := h.ex.Cancel(d.ExecutionID); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := h.ex.Close(); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("closing took %s: an escalation ran for an ended execution", took)
	}
	h.start()
	evs, err := h.ex.Events(d.ExecutionID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if hasEvent(evs, executor.KindCancelRequested, nil) || evs[len(evs)-1].Last() != rec.End.LastSeq {
		t.Fatalf("events after the end (%d): %v", rec.End.LastSeq, kinds(evs))
	}
}

// startBlocks is a containment whose Start waits until release is closed,
// then fails.
type startBlocks struct {
	supervisor.Containment
	entered, release chan struct{}
}

func (s startBlocks) Start(supervisor.Spec) (*supervisor.Process, error) {
	close(s.entered)
	<-s.release
	return nil, &supervisor.StartError{Err: errors.New("no scope"), Termination: supervisor.Termination{Verified: true}}
}

// A failure before the agent ran is kept when a stop arrives meanwhile:
// the end says why it failed, not that it was cancelled.
func TestStopDoesNotHideAFailureBeforeTheAgentRan(t *testing.T) {
	sb := startBlocks{Containment: supervisor.NewProcessGroup(supervisor.StopTimings{}), entered: make(chan struct{}), release: make(chan struct{})}
	h := newHarness(t, withContainment(sb))
	d := h.dispatch("scenario:tool")
	h.ex.Dispatch(d)
	<-sb.entered
	if err := h.ex.Cancel(d.ExecutionID); err != nil {
		t.Fatal(err)
	}
	close(sb.release)
	rec := h.wait(d.ExecutionID)
	if e := rec.End; e.Outcome != executor.OutcomeFailed || e.StopReason != executor.StopAgentFailed || e.Error != "no scope" || e.Termination != executor.TerminationVerified {
		t.Fatalf("end = %+v", e)
	}
}
