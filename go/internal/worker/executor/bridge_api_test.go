//go:build unix

package executor_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
)

// What the connection's bridge (runbridge, plan task A4b) needs of the
// executor beyond dispatch, ack and resume: Forget, Replay, Acked and Busy.

// An execution the control plane does not know is stopped, keeps its
// worktree, and once ended is forgotten: its end is never sent, it is not
// held, and a restart does not hold it again.
func TestForgetStopsAndReleasesARunningExecution(t *testing.T) {
	h := newHarness(t)
	d := h.dispatch("scenario:wait file=" + filepath.Join(t.TempDir(), "never"))
	h.ex.Dispatch(d)
	h.waitInTurn(d.ExecutionID)
	if !h.ex.Busy() {
		t.Fatal("not busy while an execution runs")
	}
	if err := h.ex.Forget(d.ExecutionID); err != nil {
		t.Fatal(err)
	}
	_ = h.ex.Forget(d.ExecutionID) // a repeat is harmless
	// Being forgotten, still stopping: a dispatch for it gets no answer,
	// never an acceptance whose end would not be reported (D-063).
	if r := h.ex.Dispatch(d); !r.NoAnswer || r.State != "" || r.Refused != "" {
		t.Fatalf("dispatch while forgetting = %+v", r)
	}
	rec := h.wait(d.ExecutionID)
	if rec.End.StopReason != executor.StopUnknownExecution || rec.End.Outcome != executor.OutcomeCancelled {
		t.Fatalf("end = %+v", rec.End)
	}
	waitFor(t, func() bool { r, _ := h.ex.Record(d.ExecutionID); return r.Forgotten })
	if _, err := os.Stat(rec.Worktree); err != nil {
		t.Fatalf("worktree gone after an unknown answer: %v", err)
	}
	if held := h.ex.Held(); len(held) != 0 {
		t.Fatalf("held after it was forgotten: %+v", held)
	}
	if h.ex.Busy() {
		t.Fatal("busy after the execution ended")
	}
	time.Sleep(200 * time.Millisecond)
	if _, ends := h.sender.snapshot(); len(ends) != 0 {
		t.Fatalf("a forgotten execution's end was sent: %+v", ends)
	}

	h.restart()
	if held := h.ex.Held(); len(held) != 0 {
		t.Fatalf("held again after a restart: %+v", held)
	}
	if r := h.ex.Dispatch(d); !r.NoAnswer || r.State != "" {
		t.Fatalf("repeat dispatch after a restart = %+v", r)
	}
}

// An execution that had ended when the control plane answered unknown is
// forgotten at once: no longer held, released, and not held after a
// restart (#87's follow-up: it used to stay held forever).
func TestForgetReleasesAnEndedExecution(t *testing.T) {
	h := newHarness(t)
	d, _ := h.run("scenario:tool")
	h.sender.waitEnds(t, 1)
	if held := h.ex.Held(); len(held) != 1 {
		t.Fatalf("held = %+v, want the ended execution", held)
	}
	if err := h.ex.Forget(d.ExecutionID); err != nil {
		t.Fatal(err)
	}
	// At once if it had finished; if its end report had only just gone, finish
	// forgets it moments later.
	waitFor(t, func() bool { return len(h.ex.Held()) == 0 })
	// The containment is released in the background.
	waitFor(t, func() bool { r, _ := h.ex.Record(d.ExecutionID); return r.Released })
	rec, _ := h.ex.Record(d.ExecutionID)
	if !rec.Forgotten || !rec.Released {
		t.Fatalf("record = forgotten %v released %v", rec.Forgotten, rec.Released)
	}
	if r := h.ex.Dispatch(d); !r.NoAnswer {
		t.Fatalf("repeat dispatch of a forgotten execution = %+v", r)
	}
	h.restart()
	if held := h.ex.Held(); len(held) != 0 {
		t.Fatalf("held again after a restart: %+v", held)
	}
	if err := h.ex.Forget("exec_00000000000000000000000000"); err == nil {
		t.Fatal("forgot an execution the worker does not have")
	}
}

// Replay hands everything after the acknowledged seq to the sender again,
// then the end, and Acked says where it starts.
func TestReplayResendsFromTheAck(t *testing.T) {
	h := newHarness(t)
	d, _ := h.run("scenario:tool")
	h.sender.waitEnds(t, 1)
	if err := h.ex.Ack(d.ExecutionID, 2); err != nil {
		t.Fatal(err)
	}
	if a, err := h.ex.Acked(d.ExecutionID); err != nil || a != 2 {
		t.Fatalf("acked = %d, %v", a, err)
	}
	h.sender.reset()
	if err := h.ex.Replay(d.ExecutionID); err != nil {
		t.Fatal(err)
	}
	ends := h.sender.waitEnds(t, 1)
	sent, _ := h.sender.snapshot()
	if len(sent) != 3 || sent[0].Seq != 3 || ends[0].LastSeq != 5 {
		t.Fatalf("replay = %v (first %+v)", kinds(sent), sent)
	}

	// Once the control plane holds everything, a replay sends nothing.
	if err := h.ex.Ack(d.ExecutionID, 5); err != nil {
		t.Fatal(err)
	}
	if err := h.ex.EndAcked(d.ExecutionID); err != nil {
		t.Fatal(err)
	}
	h.sender.reset()
	if err := h.ex.Replay(d.ExecutionID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if evs, ends := h.sender.snapshot(); len(evs)+len(ends) != 0 {
		t.Fatalf("replayed a released execution: %v %v", kinds(evs), ends)
	}
}

// A record that cannot be read does not keep the executor from starting:
// its directory is moved aside, the execution is not held, and a dispatch
// for it gets no answer. The good records next to it load as usual.
func TestUnreadableRecordIsQuarantined(t *testing.T) {
	h := newHarness(t)
	good, _ := h.run("scenario:tool")
	h.sender.waitEnds(t, 1)
	bad := h.dispatch("scenario:tool")
	dir := filepath.Join(h.cfg.StateDir, "executions", bad.ExecutionID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "record.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.restart()
	held := h.ex.Held()
	if len(held) != 1 || held[0].ExecutionID != good.ExecutionID {
		t.Fatalf("held = %+v, want the good execution alone", held)
	}
	if _, err := os.Stat(dir + ".bad"); err != nil {
		t.Fatalf("the bad record was not moved aside: %v", err)
	}
	if r := h.ex.Dispatch(bad); !r.NoAnswer || r.State != "" || r.Refused != "" {
		t.Fatalf("dispatch of a quarantined execution = %+v", r)
	}
	// The next start finds the moved directory and still leaves it be: a
	// dispatch for it gets no answer, and nothing starts.
	h.restart()
	if held := h.ex.Held(); len(held) != 1 {
		t.Fatalf("held after a second restart = %+v", held)
	}
	if r := h.ex.Dispatch(bad); !r.NoAnswer || r.State != "" || r.Refused != "" {
		t.Fatalf("dispatch of a quarantined execution after a second restart = %+v", r)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Fatal("a dispatch after the second restart made the execution again")
	}
}

// A record that reads with a buffer that does not: the buffer is set
// aside, the execution is still recovered (its containment stopped), and
// its end is recorded silent, never reported, even one a new boot
// verifies, which would otherwise be the recovery end report (D-063).
func TestLostBufferRecoversSilently(t *testing.T) {
	h := newHarness(t)
	running := h.staged("", executor.HostIDs{MachineID: "machine-a", BootID: "boot-0"}, nil)
	ended, _ := h.run("scenario:tool")
	h.sender.waitEnds(t, 1)
	if err := h.ex.Close(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{running.ExecutionID, ended.ExecutionID} {
		if err := os.WriteFile(filepath.Join(h.cfg.StateDir, "executions", id, "acked"), []byte("not a number\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h.sender.reset()
	h.start()
	for _, d := range []executor.Dispatch{running, ended} {
		rec := h.wait(d.ExecutionID)
		if !rec.BufferLost || !rec.Silent || rec.End == nil {
			t.Fatalf("record %s = %+v", d.ExecutionID, rec)
		}
		if _, err := os.Stat(filepath.Join(h.cfg.StateDir, "executions", d.ExecutionID, "acked.bad")); err != nil {
			t.Fatalf("the buffer was not set aside: %v", err)
		}
		if r := h.ex.Dispatch(d); !r.NoAnswer {
			t.Fatalf("dispatch = %+v", r)
		}
	}
	if rec, _ := h.ex.Record(running.ExecutionID); rec.End.Termination != executor.TerminationVerified {
		t.Fatalf("the new boot did not end it verified: %+v", rec.End)
	}
	time.Sleep(100 * time.Millisecond)
	if _, ends := h.sender.snapshot(); len(ends) != 0 {
		t.Fatalf("an end without its buffer was reported: %+v", ends)
	}
	if held := h.ex.Held(); len(held) != 0 {
		t.Fatalf("held = %+v", held)
	}
	h.restart()
	if held := h.ex.Held(); len(held) != 0 {
		t.Fatalf("held after a second restart = %+v", held)
	}
}

// A start that crashed while setting a buffer aside leaves the execution
// without its buffer at the next start, whichever step it reached: with
// BufferLost recorded but the files not yet moved, the files are moved;
// with the files moved but BufferLost not recorded, the moved files say
// so. Either way no fresh buffer is opened and nothing is reported.
func TestBufferSetAsideSurvivesACrashBetweenItsSteps(t *testing.T) {
	for _, step := range []string{"recorded, not moved", "moved, not recorded"} {
		t.Run(step, func(t *testing.T) {
			h := newHarness(t)
			d, _ := h.run("scenario:tool")
			h.sender.waitEnds(t, 1)
			rec, err := h.ex.Record(d.ExecutionID)
			if err != nil {
				t.Fatal(err)
			}
			if err := h.ex.Close(); err != nil {
				t.Fatal(err)
			}
			events := filepath.Join(h.cfg.StateDir, "executions", d.ExecutionID, "events.jsonl")
			if step == "recorded, not moved" {
				rec.BufferLost = true
				if err := executor.WriteRecord(h.cfg.StateDir, &rec); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Rename(events, events+".bad"); err != nil {
				t.Fatal(err)
			}
			h.sender.reset()
			h.start()
			got, _ := h.ex.Record(d.ExecutionID)
			if !got.BufferLost || !got.Silent {
				t.Fatalf("record = buffer lost %v silent %v", got.BufferLost, got.Silent)
			}
			if _, err := os.Stat(events); err == nil {
				t.Fatal("the buffer is back in place")
			}
			if _, err := os.Stat(events + ".bad"); err != nil {
				t.Fatalf("the buffer was not set aside: %v", err)
			}
			time.Sleep(100 * time.Millisecond)
			if _, ends := h.sender.snapshot(); len(ends) != 0 {
				t.Fatalf("an end was reported without its buffer: %+v", ends)
			}
			if held := h.ex.Held(); len(held) != 0 {
				t.Fatalf("held = %+v", held)
			}
		})
	}
}

// A resolver's own error refuses as an unknown agent; a RefusalError
// keeps its reason.
func TestResolverErrorsAreTyped(t *testing.T) {
	h := newHarness(t)
	h.cfg.Agents = func(d executor.Dispatch) (executor.AgentSpec, error) {
		if d.Task == "typed" {
			return executor.AgentSpec{}, &executor.RefusalError{Reason: executor.RefusedInvalid, Err: errors.New("bad policy")}
		}
		return executor.AgentSpec{}, errors.New("no such adapter")
	}
	h.restart()
	if r := h.ex.Dispatch(h.dispatch("untyped")); r.Reason != executor.RefusedUnknownAgent || r.Refused != "no such adapter" {
		t.Fatalf("untyped = %+v", r)
	}
	if r := h.ex.Dispatch(h.dispatch("typed")); r.Reason != executor.RefusedInvalid {
		t.Fatalf("typed = %+v", r)
	}
	if err := h.ex.Shutdown(executor.StopWorkerShutdown); err != nil {
		t.Fatal(err)
	}
	if r := h.ex.Dispatch(h.dispatch("scenario:tool")); r.Reason != executor.RefusedUnavailable {
		t.Fatalf("after shutdown = %+v", r)
	}
}
