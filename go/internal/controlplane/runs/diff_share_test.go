package runs_test

import (
	"context"
	"errors"
	"testing"
	"time"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/runs"
)

// One account's share of the diff budget: while it holds its share and
// another account holds some too, its next diff waits; once the other
// account's diff is written, the same diff goes through (a lone account
// may use more than its share).
func TestDiffShareLeavesRoomForAnotherAccount(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{MaxInFlight: 10, MaxPerAccount: 10,
		Budget: 3 << 20, AccountShare: 1 << 20, Timeout: 10 * time.Second})

	// The first account's held diff records 700 KiB: its reservation, the
	// recorded size plus the 300-odd KiB of slack, is just under its
	// share. The worker never answers, so the hold lasts.
	v, id := f.running(time.Hour)
	end := succeeded(id, 1)
	end.GetExecutionEnded().Diff = &executionv1.DiffSummary{BaseCommit: "abc", HeadCommit: "def",
		Branch: "ro/x", Bytes: 700 << 10, Sha256: "00"}
	f.send(instA, end)
	heldRun := v.Run.ID

	otherAccount, otherRun := f.otherAccount(t)

	f.worker.mu.Lock()
	answering := f.worker.reply
	f.worker.reply = nil // both held diffs never answer
	f.worker.mu.Unlock()

	firstDone := make(chan struct{})
	ctxA, cancelA := context.WithCancel(context.Background())
	go func() {
		defer close(firstDone)
		if _, err := f.diffs.Diff(ctxA, heldRun, f.account); err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("the first account's held diff: %v", err)
		}
	}()
	otherDone := make(chan struct{})
	ctxB, cancelB := context.WithCancel(context.Background())
	go func() {
		defer close(otherDone)
		d, err := f.diffs.Diff(ctxB, otherRun, otherAccount)
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("the other account's diff: %v", err)
			return
		}
		d.Done()
	}()
	waitFor(t, func() bool {
		f.worker.mu.Lock()
		defer f.worker.mu.Unlock()
		return len(f.worker.requests) == 2
	})

	// Both accounts hold now; the first is at its share, so its next diff
	// waits rather than starving the other account.
	if _, err := f.diffs.Diff(context.Background(), f.runID, f.account); !errors.Is(err, runs.ErrDiffBusy) {
		t.Fatalf("a diff past the account's share while another account holds: err = %v, want busy", err)
	}

	// The other account's diff is written (here: cancelled, which frees
	// its hold the same way); alone again, the first account may hold more
	// than its share.
	cancelB()
	<-otherDone
	f.worker.mu.Lock()
	f.worker.reply = answering
	f.worker.mu.Unlock()
	d, err := f.diffs.Diff(context.Background(), f.runID, f.account)
	if err != nil {
		t.Fatalf("a diff past the share with no one else holding: %v", err)
	}
	d.Done()
	cancelA()
	<-firstDone
}

// The minimum read rate: a stream that stalls past IdleRead is given up
// long before the whole timeout, the worker is told to stop, and the slot
// and budget go back.
func TestDiffStallGivesUpBeforeTheTimeout(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{Timeout: 10 * time.Second, IdleRead: 80 * time.Millisecond})
	f.worker.mu.Lock()
	answer := f.worker.reply
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		// One part, then silence: no last part ever comes.
		return []*workerv1.DiffReply{{RequestId: req.GetRequestId(), Part: 0, Data: f.data[:5]}}
	}
	f.worker.mu.Unlock()

	start := time.Now()
	_, err := f.diffs.Diff(context.Background(), f.runID, f.account)
	took := time.Since(start)
	if !errors.Is(err, runs.ErrDiffTimeout) {
		t.Fatalf("a stalled stream: err = %v, want timeout", err)
	}
	if took > 5*time.Second {
		t.Fatalf("a stalled diff took %s; the stall, not the whole timeout, should end it", took)
	}
	cancelAsked := false
	f.worker.mu.Lock()
	for _, r := range f.worker.requests {
		if r.GetCancel() {
			cancelAsked = true
		}
	}
	f.worker.reply = answer
	f.worker.mu.Unlock()
	if !cancelAsked {
		t.Error("the worker was not asked to stop the stalled diff")
	}
	if d, err := f.diff(); err != nil {
		t.Fatalf("the budget leaked after a stall: %v", err)
	} else {
		d.Done()
	}
}

// A part arriving inside the window keeps a slow stream going.
func TestDiffSlowStreamWithinTheIdleWindowKeepsGoing(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{Timeout: 10 * time.Second, IdleRead: 300 * time.Millisecond})
	parts := partsOf("x", f.data, 5, summaryOf(f.data, "def"), false)
	f.worker.mu.Lock()
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		// The parts go out one every 50 ms: slower than a machine, faster
		// than the minimum rate. The margin over IdleRead is 250 ms per
		// part, so a loaded machine (ro-ci builds everything else with
		// -race on the same box) cannot turn scheduler noise into a
		// would-be stall.
		go func() {
			for _, r := range parts {
				r.RequestId = req.GetRequestId()
				f.worker.mu.Lock()
				deliver, conn, workerID := f.worker.deliver, f.worker.conn, f.fixture.worker
				f.worker.mu.Unlock()
				deliver(conn, workerID, r)
				time.Sleep(50 * time.Millisecond)
			}
		}()
		return nil
	}
	f.worker.mu.Unlock()

	d, err := f.diffs.Diff(context.Background(), f.runID, f.account)
	if err != nil || string(d.Data) != string(f.data) {
		t.Fatalf("a slow but steady stream: %v", err)
	}
	d.Done()
}

// The diff the relay hands back carries the worker's omitted list.
func TestDiffCarriesTheOmittedList(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{})
	f.worker.mu.Lock()
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		summary := summaryOf(f.data, "def")
		summary.Omitted = []*executionv1.OmittedFile{{Path: "big.bin", Bytes: 67108864, Added: true}}
		return partsOf(req.GetRequestId(), f.data, 10, summary, false)
	}
	f.worker.mu.Unlock()
	d, err := f.diffs.Diff(context.Background(), f.runID, f.account)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Done()
	if len(d.Summary.Omitted) != 1 || d.Summary.Omitted[0].Path != "big.bin" ||
		d.Summary.Omitted[0].Bytes != 67108864 || !d.Summary.Omitted[0].Added {
		t.Fatalf("the relayed summary's omitted list = %+v", d.Summary.Omitted)
	}
}
