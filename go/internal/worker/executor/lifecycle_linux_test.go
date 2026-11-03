//go:build linux

package executor_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor"
)

// releaseRecorder wraps a containment and records every Release attempt.
// While err is set it fails instead; while block is set it waits for its
// context to end.
type releaseRecorder struct {
	supervisor.Containment
	mu       sync.Mutex
	released []string
	err      error
	block    bool
}

func (r *releaseRecorder) Release(ctx context.Context, executionID string, h *supervisor.Handle) error {
	r.mu.Lock()
	r.released = append(r.released, executionID)
	err, block := r.err, r.block
	r.mu.Unlock()
	if block {
		<-ctx.Done()
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	return r.Containment.Release(ctx, executionID, h)
}

func (r *releaseRecorder) set(err error, block bool) {
	r.mu.Lock()
	r.err, r.block = err, block
	r.mu.Unlock()
}

func (r *releaseRecorder) count(id string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, x := range r.released {
		if x == id {
			n++
		}
	}
	return n
}

// withReleaseRecorder wraps the harness's containment in r.
func withReleaseRecorder(r *releaseRecorder) option {
	return func(h *harness) {
		r.Containment = h.cfg.Containment
		h.cfg.Containment = r
	}
}

// openFiles counts this process's descriptors open on path.
func openFiles(t *testing.T, path string) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Skipf("cannot list open files: %v", err)
	}
	n := 0
	for _, e := range entries {
		if target, err := os.Readlink(filepath.Join("/proc/self/fd", e.Name())); err == nil && target == path {
			n++
		}
	}
	return n
}

// pumps counts the executor's sender pump goroutines in this process. The
// executor tests run one at a time, and each closes its executors when it
// ends.
func pumps() int {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			return strings.Count(string(buf[:n]), "executor.(*execution).pump(")
		}
		buf = make([]byte, 2*len(buf))
	}
}

func (h *harness) eventsFile(id string) string {
	return filepath.Join(h.cfg.StateDir, "executions", id, "events.jsonl")
}

// Once the control plane holds the end report, the execution's buffer file
// is closed, its pump goroutine ends and its containment is released, and a
// restarted worker opens none of them again. The record still answers.
func TestAcknowledgedEndReleasesTheExecution(t *testing.T) {
	rr := &releaseRecorder{}
	h := newHarness(t, withReleaseRecorder(rr))
	d, rec := h.run("scenario:tool")
	h.sender.waitEnds(t, 1)
	path := h.eventsFile(d.ExecutionID)
	if n, p := openFiles(t, path), pumps(); n != 1 || p != 1 {
		t.Fatalf("before the ack: %d open buffer files, %d pumps; want 1 and 1", n, p)
	}

	if err := h.ex.Ack(d.ExecutionID, rec.End.LastSeq); err != nil {
		t.Fatal(err)
	}
	if err := h.ex.EndAcked(d.ExecutionID); err != nil {
		t.Fatal(err)
	}
	if n := openFiles(t, path); n != 0 {
		t.Fatalf("%d buffer files still open after the end was acknowledged", n)
	}
	waitFor(t, func() bool { return pumps() == 0 })
	waitFor(t, func() bool { return rr.count(d.ExecutionID) >= 1 })
	if n := rr.count(d.ExecutionID); n != 1 {
		t.Fatalf("containment released %d times", n)
	}

	// Late or repeated messages about it are harmless.
	if err := h.ex.EndAcked(d.ExecutionID); err != nil {
		t.Fatal(err)
	}
	if err := h.ex.Ack(d.ExecutionID, rec.End.LastSeq); err != nil {
		t.Fatal(err)
	}
	if err := h.ex.Resume(d.ExecutionID, rec.End.LastSeq); err != nil {
		t.Fatal(err)
	}
	if evs, err := h.ex.Events(d.ExecutionID, 0); err != nil || len(evs) != 0 {
		t.Fatalf("events after release = %v, %v", kinds(evs), err)
	}
	if n := rr.count(d.ExecutionID); n != 1 {
		t.Fatalf("containment released %d times", n)
	}
	if held := h.ex.Held(); len(held) != 0 {
		t.Fatalf("held = %+v", held)
	}
	if r := h.ex.Dispatch(d); r.State != executor.StateEnded || r.End == nil {
		t.Fatalf("repeat dispatch = %+v", r)
	}

	h.restart()
	if n := openFiles(t, path); n != 0 {
		t.Fatalf("a restarted worker opened the buffer of an acknowledged end (%d)", n)
	}
	if p := pumps(); p != 0 {
		t.Fatalf("a restarted worker runs %d pumps for an acknowledged end", p)
	}
	if n := rr.count(d.ExecutionID); n != 1 {
		t.Fatalf("containment released %d times after a restart", n)
	}
	if r := h.ex.Dispatch(d); r.State != executor.StateEnded || r.End == nil {
		t.Fatalf("repeat dispatch after a restart = %+v", r)
	}
	if done, err := h.ex.Done(d.ExecutionID); err != nil {
		t.Fatal(err)
	} else {
		<-done
	}
}

// A silent end is never reported, so no acknowledgement will come for it:
// it is released as soon as it is recorded, and only once.
func TestSilentEndIsReleasedAtOnce(t *testing.T) {
	rr := &releaseRecorder{}
	h := newHarness(t, withReleaseRecorder(rr))
	// Gone on an unchanged boot: recovery cannot say how it ended.
	d := h.staged("", h.cfg.Host, &supervisor.Handle{Kind: supervisor.KindProcessGroup, PID: 1 << 22, PGID: 1 << 22})
	h.restart()
	rec := h.wait(d.ExecutionID)
	if !rec.Silent {
		t.Fatalf("record = %+v", rec)
	}
	waitFor(t, func() bool { return rr.count(d.ExecutionID) == 1 })
	if n := openFiles(t, h.eventsFile(d.ExecutionID)); n != 0 {
		t.Fatalf("%d buffer files still open after a silent end", n)
	}
	waitFor(t, func() bool { return pumps() == 0 })

	h.restart()
	if n, p := openFiles(t, h.eventsFile(d.ExecutionID)), pumps(); n != 0 || p != 0 {
		t.Fatalf("after a restart: %d open buffer files, %d pumps", n, p)
	}
	if n := rr.count(d.ExecutionID); n != 1 {
		t.Fatalf("containment released %d times", n)
	}
	if r := h.ex.Dispatch(d); !r.NoAnswer || r.Refused != "" || r.State != "" {
		t.Fatalf("repeat dispatch of a silent end = %+v", r)
	}
	if _, ends := h.sender.snapshot(); slices.ContainsFunc(ends, func(e executor.EndReport) bool { return e.Recovery }) {
		t.Fatalf("a silent end was reported: %+v", ends)
	}
}

// An end report acknowledged before every event is stored does not release
// the execution: it stays held, and a reconnect still resends the missing
// events. The ack that catches up releases it, before or after a restart.
func TestEndAckedBeforeItsEventsKeepsThemHeld(t *testing.T) {
	for _, restart := range []bool{false, true} {
		rr := &releaseRecorder{}
		h := newHarness(t, withReleaseRecorder(rr))
		d, rec := h.run("scenario:tool")
		h.sender.waitEnds(t, 1)
		last := rec.End.LastSeq
		if err := h.ex.Ack(d.ExecutionID, 2); err != nil {
			t.Fatal(err)
		}
		if err := h.ex.EndAcked(d.ExecutionID); err != nil {
			t.Fatal(err)
		}
		sentThrough := func() bool {
			sent, _ := h.sender.snapshot()
			return len(sent) > 0 && sent[len(sent)-1].Last() == last
		}
		if restart {
			// The restarted pump first hands over everything after the
			// ack once; the end report is acknowledged, so it is not sent.
			h.sender.reset()
			h.restart()
			waitFor(t, sentThrough)
		}
		if n := rr.count(d.ExecutionID); n != 0 {
			t.Fatalf("restart=%v: released with events 3..%d unacknowledged", restart, last)
		}
		if held := h.ex.Held(); len(held) != 1 || held[0].ExecutionID != d.ExecutionID || held[0].LastSeq != last {
			t.Fatalf("restart=%v: held = %+v", restart, held)
		}

		// Reconnect: the control plane holds up to 2.
		h.sender.reset()
		if err := h.ex.Resume(d.ExecutionID, 2); err != nil {
			t.Fatal(err)
		}
		waitFor(t, sentThrough)
		sent, ends := h.sender.snapshot()
		if sent[0].Seq != 3 || len(ends) != 0 {
			t.Fatalf("restart=%v: resent %v and %d end reports", restart, kinds(sent), len(ends))
		}

		if err := h.ex.Ack(d.ExecutionID, last); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { return rr.count(d.ExecutionID) >= 1 })
		if n := rr.count(d.ExecutionID); n != 1 {
			t.Fatalf("restart=%v: released %d times after the full ack", restart, n)
		}
		if n := openFiles(t, h.eventsFile(d.ExecutionID)); n != 0 {
			t.Fatalf("restart=%v: buffer still open after the full ack", restart)
		}
		if held := h.ex.Held(); len(held) != 0 {
			t.Fatalf("restart=%v: held = %+v", restart, held)
		}
		if err := h.ex.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// stagedEnded writes the record of an execution whose end an earlier
// worker process recorded as acknowledged, but did not release.
func (h *harness) stagedEnded() executor.Dispatch {
	h.t.Helper()
	d := h.dispatch("scenario:tool")
	now := time.Now().UTC()
	rec := &executor.Record{
		Dispatch:   d,
		State:      executor.StateEnded,
		InstanceID: "instance-old",
		MachineID:  h.cfg.Host.MachineID,
		BootID:     h.cfg.Host.BootID,
		AcceptedAt: now,
		Process:    &supervisor.Handle{Kind: supervisor.KindProcessGroup, PID: 1 << 22, PGID: 1 << 22},
		End:        &executor.EndReport{Outcome: executor.OutcomeSucceeded, StopReason: executor.StopEndTurn, Termination: executor.TerminationUnverified, EndedAt: now},
		EndAcked:   true,
	}
	if err := executor.WriteRecord(h.cfg.StateDir, rec); err != nil {
		h.t.Fatal(err)
	}
	return d
}

// A process that recorded the acknowledgement but stopped before it
// released the execution leaves the release to the next start, which does
// it once and records it.
func TestRestartFinishesAnInterruptedRelease(t *testing.T) {
	rr := &releaseRecorder{}
	h := newHarness(t, withReleaseRecorder(rr))
	d := h.stagedEnded()
	h.restart()
	if n := rr.count(d.ExecutionID); n != 1 {
		t.Fatalf("released %d times", n)
	}
	if rec, _ := h.ex.Record(d.ExecutionID); !rec.Released {
		t.Fatalf("record = %+v", rec)
	}
	if held := h.ex.Held(); len(held) != 0 {
		t.Fatalf("held = %+v", held)
	}
	h.restart()
	if n := rr.count(d.ExecutionID); n != 1 {
		t.Fatalf("released %d times after a second restart", n)
	}
}

// A release that fails is not recorded, and the next start retries it.
func TestFailedReleaseIsRetriedAtTheNextStart(t *testing.T) {
	rr := &releaseRecorder{}
	h := newHarness(t, withReleaseRecorder(rr))
	d := h.stagedEnded()
	rr.set(errors.New("systemd is away"), false)
	h.restart()
	if rec, _ := h.ex.Record(d.ExecutionID); rec.Released || rr.count(d.ExecutionID) != 1 {
		t.Fatalf("after a failed release: released=%v, attempts=%d", rec.Released, rr.count(d.ExecutionID))
	}
	rr.set(nil, false)
	h.restart()
	if rec, _ := h.ex.Record(d.ExecutionID); !rec.Released || rr.count(d.ExecutionID) != 2 {
		t.Fatalf("after the retry: released=%v, attempts=%d", rec.Released, rr.count(d.ExecutionID))
	}
	h.restart()
	if n := rr.count(d.ExecutionID); n != 2 {
		t.Fatalf("released again after it was recorded: %d attempts", n)
	}
}

// A release that hangs is bounded, so it cannot stall the worker's start,
// and is left for the next start.
func TestStuckReleaseDoesNotStallTheStart(t *testing.T) {
	rr := &releaseRecorder{}
	h := newHarness(t, withReleaseRecorder(rr), func(h *harness) { h.cfg.ReleaseTimeout = 200 * time.Millisecond })
	d := h.stagedEnded()
	rr.set(nil, true)
	start := time.Now()
	h.restart()
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("the start took %s behind a stuck release", took)
	}
	if rec, _ := h.ex.Record(d.ExecutionID); rec.Released || rr.count(d.ExecutionID) != 1 {
		t.Fatalf("released=%v, attempts=%d", rec.Released, rr.count(d.ExecutionID))
	}
}

// A restarted worker is a new instance, and the control plane takes events
// only from the instance that accepted the execution. So the new instance
// never sends the earlier one's undelivered events, only its end report,
// and the end's acknowledgement alone releases the execution: the missing
// events can never be stored.
func TestAnotherInstancesExecutionSendsNoEventsAndReleasesOnTheEnd(t *testing.T) {
	for _, ackBeforeRestart := range []bool{false, true} {
		rr := &releaseRecorder{}
		h := newHarness(t, withReleaseRecorder(rr))
		d, rec := h.run("scenario:tool")
		h.sender.waitEnds(t, 1)
		if err := h.ex.Ack(d.ExecutionID, 2); err != nil {
			t.Fatal(err)
		}
		if ackBeforeRestart {
			if err := h.ex.EndAcked(d.ExecutionID); err != nil {
				t.Fatal(err)
			}
		}
		h.sender.reset()
		h.cfg.InstanceID = "instance-b"
		h.restart()

		if !ackBeforeRestart {
			// Only the end report is handed over, also after a reconnect.
			h.sender.waitEnds(t, 1)
			if err := h.ex.Resume(d.ExecutionID, 2); err != nil {
				t.Fatal(err)
			}
			h.sender.waitEnds(t, 2)
			if sent, _ := h.sender.snapshot(); len(sent) != 0 {
				t.Fatalf("sent events of another instance's execution: %v", kinds(sent))
			}
			if err := h.ex.EndAcked(d.ExecutionID); err != nil {
				t.Fatal(err)
			}
		}
		waitFor(t, func() bool { return rr.count(d.ExecutionID) >= 1 })
		if n := rr.count(d.ExecutionID); n != 1 {
			t.Fatalf("ackBeforeRestart=%v: released %d times with events 3..%d undeliverable", ackBeforeRestart, n, rec.End.LastSeq)
		}
		if n := openFiles(t, h.eventsFile(d.ExecutionID)); n != 0 {
			t.Fatalf("ackBeforeRestart=%v: buffer still open", ackBeforeRestart)
		}
		if held := h.ex.Held(); len(held) != 0 {
			t.Fatalf("ackBeforeRestart=%v: held = %+v", ackBeforeRestart, held)
		}
		if sent, _ := h.sender.snapshot(); len(sent) != 0 {
			t.Fatalf("ackBeforeRestart=%v: sent events of another instance's execution: %v", ackBeforeRestart, kinds(sent))
		}
		if err := h.ex.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// A forgotten execution is released for good: a restarted worker opens
// neither its buffer nor a pump for it, even when its containment's
// release failed, so the record does not say released.
func TestForgottenExecutionStaysReleasedAfterARestart(t *testing.T) {
	rr := &releaseRecorder{}
	h := newHarness(t, withReleaseRecorder(rr))
	d, _ := h.run("scenario:tool")
	h.sender.waitEnds(t, 1)
	rr.set(errors.New("systemd is away"), false)
	if err := h.ex.Forget(d.ExecutionID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return pumps() == 0 && rr.count(d.ExecutionID) == 1 })
	if rec, _ := h.ex.Record(d.ExecutionID); rec.Released || !rec.Forgotten {
		t.Fatalf("record = released %v forgotten %v", rec.Released, rec.Forgotten)
	}
	h.restart()
	if n, p := openFiles(t, h.eventsFile(d.ExecutionID)), pumps(); n != 0 || p != 0 {
		t.Fatalf("after a restart: %d open buffer files, %d pumps", n, p)
	}
}
