//go:build unix

package executor_test

import (
	"errors"
	"os/exec"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor"
)

// The buffer bound degrades into gap events: the stream stays contiguous,
// what must be kept is kept, and the timeline says what is missing.
func TestFloodBeyondTheBoundDegradesIntoGaps(t *testing.T) {
	h := newHarness(t, withBuffer(executor.BufferLimits{MaxEvents: 20}))
	d, rec := h.run("scenario:flood count=200")
	if rec.End.Outcome != executor.OutcomeSucceeded {
		t.Fatalf("end = %+v", rec.End)
	}
	// started, the tool call, 200 updates, completed, the final message.
	const total = 204
	buffered, err := h.ex.Events(d.ExecutionID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(buffered) > 20 {
		t.Fatalf("buffer holds %d events over a bound of 20", len(buffered))
	}
	contiguous(t, buffered)
	covered, gaps := 0, 0
	for _, e := range buffered {
		if e.Kind == executor.KindGap {
			gaps++
			covered += e.Gap.Events
		} else {
			covered++
		}
	}
	if gaps == 0 || covered != total || buffered[len(buffered)-1].Last() != total {
		t.Fatalf("gaps=%d covered=%d last=%d: %v", gaps, covered, buffered[len(buffered)-1].Last(), kinds(buffered))
	}
	if buffered[0].Kind != executor.KindStarted {
		t.Fatalf("the start was dropped: %v", kinds(buffered))
	}
	if m := buffered[len(buffered)-1].Message; m == nil || !m.Final || m.Text != "flood done" {
		t.Fatalf("last = %+v", buffered[len(buffered)-1])
	}

	// What the sender saw never skips a seq: each event starts at or
	// before the next expected seq (a gap may overlap what was sent) and
	// moves past it.
	ends := h.sender.waitEnds(t, 1)
	sent, _ := h.sender.snapshot()
	var last uint64
	for _, e := range sent {
		if e.Seq > last+1 || e.Last() <= last {
			t.Fatalf("sent %d..%d after %d", e.Seq, e.Last(), last)
		}
		last = e.Last()
	}
	if last != total || ends[0].LastSeq != total {
		t.Fatalf("sent up to %d, end says %d", last, ends[0].LastSeq)
	}
}

func TestBufferSurvivesRestartAndReplaysFromTheAck(t *testing.T) {
	h := newHarness(t)
	d, _ := h.run("scenario:tool")
	h.sender.waitEnds(t, 1)
	before, err := h.ex.Events(d.ExecutionID, 0)
	if err != nil {
		t.Fatal(err)
	}

	h.sender.reset()
	h.restart()
	// The ended execution is held until its end is acknowledged.
	held := h.ex.Held()
	if len(held) != 1 || held[0].ExecutionID != d.ExecutionID || held[0].State != executor.StateEnded || held[0].LastSeq != 5 {
		t.Fatalf("held = %+v", held)
	}
	after, err := h.ex.Events(d.ExecutionID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.EqualFunc(before, after, func(a, b executor.Event) bool { return a.Seq == b.Seq && a.Kind == b.Kind && a.Time.Equal(b.Time) }) {
		t.Fatalf("buffer changed across a restart:\n%v\n%v", kinds(before), kinds(after))
	}

	// Reconnect: the control plane holds up to 2, so 3..5 and the end are
	// handed over again.
	h.sender.waitEnds(t, 1) // the restarted pump sends everything once
	h.sender.reset()
	if err := h.ex.Resume(d.ExecutionID, 2); err != nil {
		t.Fatal(err)
	}
	ends := h.sender.waitEnds(t, 1)
	sent, _ := h.sender.snapshot()
	if len(sent) != 3 || sent[0].Seq != 3 || ends[0].LastSeq != 5 {
		t.Fatalf("replay = %v (first %+v)", kinds(sent), sent)
	}
	if got, _ := h.ex.Events(d.ExecutionID, 0); len(got) != 3 {
		t.Fatalf("acked events still buffered: %v", kinds(got))
	}

	if err := h.ex.Ack(d.ExecutionID, 5); err != nil {
		t.Fatal(err)
	}
	if err := h.ex.EndAcked(d.ExecutionID); err != nil {
		t.Fatal(err)
	}
	h.restart()
	if held := h.ex.Held(); len(held) != 0 {
		t.Fatalf("held after the end was acknowledged: %+v", held)
	}
	if r := h.ex.Dispatch(d); r.State != executor.StateEnded || r.End == nil {
		t.Fatalf("repeat dispatch = %+v", r)
	}
}

// staged writes the record an earlier worker process left for an
// execution that was running when it died.
func (h *harness) staged(id string, host executor.HostIDs, proc *supervisor.Handle) executor.Dispatch {
	h.t.Helper()
	d := h.dispatch("scenario:tool")
	if id != "" {
		d.ExecutionID = id
	}
	started := time.Now().UTC()
	rec := &executor.Record{
		Dispatch:   d,
		State:      executor.StateRunning,
		InstanceID: "instance-old",
		MachineID:  host.MachineID,
		BootID:     host.BootID,
		AcceptedAt: started,
		StartedAt:  &started,
		Process:    proc,
	}
	if err := executor.WriteRecord(h.cfg.StateDir, rec); err != nil {
		h.t.Fatal(err)
	}
	return d
}

// A record from another machine is a copied state directory: it is left
// alone, and nothing is reported about it, whatever its state: a running
// one, and an ended one whose end was never acknowledged (failure model
// F4, F12; D-064).
func TestRecordFromAnotherMachineIsLeftAlone(t *testing.T) {
	h := newHarness(t)
	other := executor.HostIDs{MachineID: "machine-b", BootID: "boot-9"}
	running := h.staged("", other, nil)
	ended := h.dispatch("scenario:tool")
	at := time.Now().UTC()
	if err := executor.WriteRecord(h.cfg.StateDir, &executor.Record{
		Dispatch: ended, State: executor.StateEnded, InstanceID: "instance-old",
		MachineID: other.MachineID, BootID: other.BootID, AcceptedAt: at, StartedAt: &at,
		End: &executor.EndReport{
			Outcome: executor.OutcomeSucceeded, StopReason: executor.StopEndTurn,
			Termination: executor.TerminationUnverified, EndedAt: at,
		},
	}); err != nil {
		t.Fatal(err)
	}
	h.restart()
	if held := h.ex.Held(); len(held) != 0 {
		t.Fatalf("held = %+v", held)
	}
	for _, d := range []executor.Dispatch{running, ended} {
		if r := h.ex.Dispatch(d); !r.NoAnswer || r.Refused != "" || r.State != "" {
			t.Fatalf("repeat dispatch = %+v", r)
		}
	}
	time.Sleep(100 * time.Millisecond)
	if _, ends := h.sender.snapshot(); len(ends) != 0 {
		t.Fatalf("reported an execution of another machine: %+v", ends)
	}
	h.restart()
	for _, d := range []executor.Dispatch{running, ended} {
		if r := h.ex.Dispatch(d); !r.NoAnswer || r.Refused != "" || r.State != "" {
			t.Fatalf("after a second restart: %+v", r)
		}
	}
}

// After a reboot every process is gone: the restarted worker sends one
// verified recovery end report.
func TestNewBootIsAVerifiedRecoveryEnd(t *testing.T) {
	h := newHarness(t)
	d := h.staged("", executor.HostIDs{MachineID: "machine-a", BootID: "boot-0"}, &supervisor.Handle{Kind: supervisor.KindProcessGroup, PID: 1 << 22, PGID: 1 << 22})
	h.restart()
	ends := h.sender.waitEnds(t, 1)
	end := ends[0]
	if !end.Recovery || end.StopReason != executor.StopWorkerRestarted || end.Termination != executor.TerminationVerified {
		t.Fatalf("end = %+v", end)
	}
	// The reply names the instance that accepted it, not this one: the
	// control plane makes that instance the writer, and takes only this
	// recovery end report from this one (failure model F12).
	if r := h.ex.Dispatch(d); r.State != executor.StateEnded || r.End == nil || !r.End.Recovery || r.InstanceID != "instance-old" {
		t.Fatalf("repeat dispatch = %+v", r)
	}
}

// On the same boot, the process-group fallback cannot verify anything, so
// the restarted worker reports nothing. It still stops what carries the
// execution's tag, and never signals a reused PGID.
func TestFallbackRecoveryStopsTaggedProcessesAndStaysSilent(t *testing.T) {
	h := newHarness(t)
	same := executor.HostIDs{MachineID: "machine-a", BootID: "boot-1"}

	// An orphaned agent of execution A, in its own group, with the tag.
	a := ids.New(ids.Execution)
	orphan := exec.Command("sleep", "300")
	orphan.Env = supervisor.TagEnv(nil, a)
	orphan.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := orphan.Start(); err != nil {
		t.Fatal(err)
	}
	orphanDone := make(chan struct{})
	go func() { _ = orphan.Wait(); close(orphanDone) }()
	t.Cleanup(func() { _ = orphan.Process.Kill(); <-orphanDone })

	// An unrelated process whose PGID execution B's record names: the PGID
	// was reused.
	bystander := exec.Command("sleep", "300")
	bystander.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := bystander.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bystander.Process.Kill(); _ = bystander.Wait() })

	h.staged(a, same, &supervisor.Handle{Kind: supervisor.KindProcessGroup, PID: orphan.Process.Pid, PGID: orphan.Process.Pid})
	db := h.staged("", same, &supervisor.Handle{Kind: supervisor.KindProcessGroup, PID: bystander.Process.Pid, PGID: bystander.Process.Pid})

	h.restart()
	for _, id := range []string{a, db.ExecutionID} {
		done, err := h.ex.Done(id)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s not recovered", id)
		}
	}
	select {
	case <-orphanDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the tagged orphan survived recovery")
	}
	if err := bystander.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("recovery signalled a reused PGID: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if _, ends := h.sender.snapshot(); len(ends) != 0 {
		t.Fatalf("an unverified recovery was reported: %+v", ends)
	}
	if held := h.ex.Held(); len(held) != 0 {
		t.Fatalf("silent ends are held: %+v", held)
	}
	for _, id := range []string{a, db.ExecutionID} {
		rec, _ := h.ex.Record(id)
		if !rec.Silent || rec.End == nil || rec.End.Termination != executor.TerminationUnverified {
			t.Fatalf("record %s = %+v", id, rec)
		}
	}
	// Its agent may still be alive: a repeat dispatch gets no answer, not
	// a refusal, which would say nothing was started (D-063).
	if r := h.ex.Dispatch(db); !r.NoAnswer || r.Refused != "" || r.State != "" {
		t.Fatalf("repeat dispatch of a silent end = %+v", r)
	}
}

// A stop for an execution an earlier worker process ran, while this one
// recovers it, says so: the recovery is already stopping what is left, and
// its end will not say the stop's reason. Once it has ended, a stop is a
// no-op.
func TestStopDuringRecoverySaysSo(t *testing.T) {
	h := newHarness(t)
	same := executor.HostIDs{MachineID: "machine-a", BootID: "boot-1"}
	id := ids.New(ids.Execution)
	// The orphan ignores SIGTERM, so the recovery takes the TERM grace.
	orphan := exec.Command("sh", "-c", "trap '' TERM; sleep 300")
	orphan.Env = supervisor.TagEnv(nil, id)
	orphan.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := orphan.Start(); err != nil {
		t.Fatal(err)
	}
	orphanDone := make(chan struct{})
	go func() { _ = orphan.Wait(); close(orphanDone) }()
	t.Cleanup(func() {
		for _, pid := range supervisor.Tagged(id) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		<-orphanDone
	})
	waitFor(t, func() bool { return len(supervisor.Tagged(id)) == 2 })
	h.staged(id, same, &supervisor.Handle{Kind: supervisor.KindProcessGroup, PID: orphan.Process.Pid, PGID: orphan.Process.Pid})

	h.restart()
	if err := h.ex.Stop(id, executor.StopUnknownExecution); !errors.Is(err, executor.ErrRecovering) {
		t.Fatalf("stop during recovery = %v, want ErrRecovering", err)
	}
	rec := h.wait(id)
	if rec.End.StopReason != executor.StopWorkerRestarted {
		t.Fatalf("end = %+v", rec.End)
	}
	if err := h.ex.Cancel(id); err != nil {
		t.Fatalf("cancel after the recovery ended = %v", err)
	}
	select {
	case <-orphanDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the orphan survived recovery")
	}
}
