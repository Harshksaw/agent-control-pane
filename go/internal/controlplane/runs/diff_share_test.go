package runs_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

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

// sendSlowly has the worker send parts on their own time: the first
// firstAfter after the request, the rest delay apart.
func (f *diffFixture) sendSlowly(parts []*workerv1.DiffReply, firstAfter, delay time.Duration) {
	f.worker.mu.Lock()
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		go func() {
			time.Sleep(firstAfter)
			for i, r := range parts {
				if i > 0 {
					time.Sleep(delay)
				}
				r.RequestId = req.GetRequestId()
				f.worker.mu.Lock()
				deliver, conn, workerID := f.worker.deliver, f.worker.conn, f.fixture.worker
				f.worker.mu.Unlock()
				deliver(conn, workerID, r)
			}
		}()
		return nil
	}
	f.worker.mu.Unlock()
}

// A part arriving inside the window keeps a stream going, however long
// the whole stream takes: this one takes several windows. The margins are
// wide because a loaded CI host pauses a test for 100 ms and more.
func TestDiffSlowStreamWithinTheIdleWindowKeepsGoing(t *testing.T) {
	const window, delay = 300 * time.Millisecond, 100 * time.Millisecond
	f := newDiffFixture(t, runs.DiffConfig{Timeout: 30 * time.Second, IdleRead: window})
	parts := partsOf("x", f.data, max(len(f.data)/10, 1), summaryOf(f.data, "def"), false)
	if time.Duration(len(parts)-1)*delay <= window {
		t.Fatalf("%d parts do not outlast the window", len(parts))
	}
	f.sendSlowly(parts, 0, delay)

	d, err := f.diffs.Diff(context.Background(), f.runID, f.account)
	if err != nil || string(d.Data) != string(f.data) {
		t.Fatalf("a slow but steady stream: %v", err)
	}
	d.Done()
}

// The window runs from the latest part, not from the request: a worker
// that computes for most of a window and then sends its parts well within
// one is not cut off when the request's first window closes (the challenge
// of #161).
func TestDiffWindowRunsFromTheFirstPartNotTheRequest(t *testing.T) {
	const window = 2 * time.Second
	f := newDiffFixture(t, runs.DiffConfig{Timeout: 30 * time.Second, IdleRead: window})
	parts := partsOf("x", f.data, len(f.data)/2+1, summaryOf(f.data, "def"), false)
	// The first part 1.5 s after the request, the second 1 s after that:
	// past the request's first window, well inside the first part's.
	f.sendSlowly(parts, 1500*time.Millisecond, time.Second)

	d, err := f.diffs.Diff(context.Background(), f.runID, f.account)
	if err != nil || string(d.Data) != string(f.data) {
		t.Fatalf("a part within the window of the one before: %v", err)
	}
	d.Done()
}

// A stall ends one window after the latest part, not nearly two (the
// challenge of #161).
func TestDiffStallEndsOneWindowAfterTheLastPart(t *testing.T) {
	const window = 2 * time.Second
	f := newDiffFixture(t, runs.DiffConfig{Timeout: 30 * time.Second, IdleRead: window})
	// Two parts of three, the second 1 s in; the last never comes.
	parts := partsOf("x", f.data, len(f.data)/3+1, summaryOf(f.data, "def"), false)
	f.sendSlowly(parts[:2], 0, time.Second)

	start := time.Now()
	_, err := f.diffs.Diff(context.Background(), f.runID, f.account)
	took := time.Since(start)
	if !errors.Is(err, runs.ErrDiffTimeout) {
		t.Fatalf("err = %v, want timeout", err)
	}
	if took < window || took > 3500*time.Millisecond {
		t.Fatalf("a stall with its latest part 1 s in ended after %s; want about 3 s", took)
	}
}

// One account alone may go past its share, but never so far that another
// account's share would not fit: there is no queue, so a newcomer refused
// for room could be refused for as long as the first keeps asking (the
// challenge of #161).
func TestDiffLoneAccountLeavesAShareFree(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{MaxInFlight: 10, MaxPerAccount: 10,
		Budget: 3 << 20, AccountShare: 1 << 20, Timeout: 10 * time.Second})

	// A run recorded at 700 KiB reserves just under 1 MiB, the share.
	v, id := f.running(time.Hour)
	end := succeeded(id, 1)
	end.GetExecutionEnded().Diff = &executionv1.DiffSummary{BaseCommit: "abc", HeadCommit: "def",
		Branch: "ro/x", Bytes: 700 << 10, Sha256: "00"}
	f.send(instA, end)
	heldRun := v.Run.ID
	otherAccount, otherRun := f.otherAccount(t)

	f.worker.mu.Lock()
	answering := f.worker.reply
	f.worker.reply = nil // held diffs never answer
	f.worker.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	var held sync.WaitGroup
	hold := func() {
		held.Add(1)
		go func() {
			defer held.Done()
			if _, err := f.diffs.Diff(ctx, heldRun, f.account); !errors.Is(err, context.Canceled) {
				t.Errorf("a held diff: %v", err)
			}
		}()
	}
	requests := func() int {
		f.worker.mu.Lock()
		defer f.worker.mu.Unlock()
		return len(f.worker.requests)
	}
	before := requests()
	hold()
	hold()
	waitFor(t, func() bool { return requests() == before+2 })

	// Alone, with room in the budget for a third, but no room then for
	// another account's share.
	if _, err := f.diffs.Diff(context.Background(), heldRun, f.account); !errors.Is(err, runs.ErrDiffBusy) {
		t.Fatalf("a third diff, eating into the share kept free: err = %v, want busy", err)
	}

	f.worker.mu.Lock()
	f.worker.reply = answering
	f.worker.mu.Unlock()
	d, err := f.diffs.Diff(context.Background(), otherRun, otherAccount)
	if err != nil {
		t.Fatalf("another account's first diff: %v", err)
	}
	d.Done()
	cancel()
	held.Wait()
}

// The diff the relay hands back carries the worker's omitted list.
func TestDiffCarriesTheOmittedList(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{})
	f.worker.mu.Lock()
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		summary := summaryOf(f.data, "def")
		summary.Omitted = []*executionv1.OmittedFile{{Path: "big.bin", Bytes: 67108864, Added: true}, {Path: "re.bin", Bytes: 1 << 30, Modified: true}}
		summary.OmittedIncomplete = true
		return partsOf(req.GetRequestId(), f.data, 10, summary, false)
	}
	f.worker.mu.Unlock()
	d, err := f.diffs.Diff(context.Background(), f.runID, f.account)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Done()
	if len(d.Summary.Omitted) != 2 || d.Summary.Omitted[0].Path != "big.bin" ||
		d.Summary.Omitted[0].Bytes != 67108864 || !d.Summary.Omitted[0].Added ||
		!d.Summary.Omitted[1].Modified || !d.Summary.OmittedIncomplete {
		t.Fatalf("the relayed summary's omitted list = %+v", d.Summary.Omitted)
	}
}

// A branch git could not diff answers 502 with no body of a patch, and the
// problem names the huge files, so the reader knows why (D-068.4).
func TestDiffRouteNamesTheFilesWhenGitFailed(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{})
	f.worker.mu.Lock()
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		return []*workerv1.DiffReply{{
			RequestId: req.GetRequestId(), Last: true,
			Error: &workerv1.DiffError{Code: workerv1.DiffError_CODE_FAILED, Detail: "git diff: Out of memory"},
			Summary: &executionv1.DiffSummary{BaseCommit: "abc", HeadCommit: "def", OmittedIncomplete: true,
				Omitted: []*executionv1.OmittedFile{{Path: "big.bin", Bytes: 1 << 31, Added: true}}},
		}}
	}
	f.worker.mu.Unlock()
	w := f.get(t, f.account, "")
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var p struct {
		Code    string `json:"code"`
		Detail  string `json:"detail"`
		Status  int    `json:"status"`
		Omitted []struct {
			Path  string `json:"path"`
			Bytes int64  `json:"bytes"`
			Added bool   `json:"added"`
		} `json:"omitted"`
		Incomplete bool `json:"omitted_incomplete"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.Code != "worker_error" || p.Status != http.StatusBadGateway || !strings.Contains(p.Detail, "Out of memory") ||
		len(p.Omitted) != 1 || p.Omitted[0].Path != "big.bin" || p.Omitted[0].Bytes != 1<<31 || !p.Omitted[0].Added || !p.Incomplete {
		t.Fatalf("problem = %+v", p)
	}
}

// A refusal with no list stays the plain problem it was.
func TestDiffRouteHasNoListWithoutOne(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{})
	f.worker.mu.Lock()
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		return []*workerv1.DiffReply{{RequestId: req.GetRequestId(), Last: true,
			Error: &workerv1.DiffError{Code: workerv1.DiffError_CODE_FAILED, Detail: "no"}}}
	}
	f.worker.mu.Unlock()
	w := f.get(t, f.account, "")
	if w.Code != http.StatusBadGateway || strings.Contains(w.Body.String(), "omitted") {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
}

// A worker's list enters the API bounded and clean, whatever it sends: jsonb
// refuses a NUL, and a bidirectional control makes a name read as another.
func TestDiffRouteCleansAWorkersList(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{})
	f.worker.mu.Lock()
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		omitted := []*executionv1.OmittedFile{{Path: "a\x00b\x1b\u202ec", Bytes: 1, Modified: true}, {Path: strings.Repeat("é", 1000)}}
		for range 40 {
			omitted = append(omitted, &executionv1.OmittedFile{Path: "x"})
		}
		return []*workerv1.DiffReply{{RequestId: req.GetRequestId(), Last: true,
			Error:   &workerv1.DiffError{Code: workerv1.DiffError_CODE_FAILED},
			Summary: &executionv1.DiffSummary{Omitted: omitted}}}
	}
	f.worker.mu.Unlock()
	w := f.get(t, f.account, "")
	var p struct {
		Omitted []struct {
			Path     string `json:"path"`
			Modified bool   `json:"modified"`
		} `json:"omitted"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Omitted) != 32 || p.Omitted[0].Path != "a\uFFFDb\uFFFD\uFFFDc" || !p.Omitted[0].Modified {
		t.Fatalf("status %d, %d entries, first %+v", w.Code, len(p.Omitted), p.Omitted[0])
	}
	if long := p.Omitted[1].Path; len(long) > 1024 || !utf8.ValidString(long) || long == "" {
		t.Fatalf("a long path: %d bytes, valid %v", len(long), utf8.ValidString(long))
	}
}

// A run that recorded a head and no sha256 still has a head to compare: a branch
// moved after a failed summary is changed, not merely unrecorded (the second
// challenge of #166).
func TestDiffOfAMovedBranchWithNoRecordedSHA256IsChanged(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{})
	_, id := f.running(time.Hour)
	end := succeeded(id, 1)
	end.GetExecutionEnded().Diff = &executionv1.DiffSummary{BaseCommit: "abc", HeadCommit: "old", Branch: "ro/x"}
	f.send(instA, end)
	run := f.exec(id).RunID
	f.worker.mu.Lock()
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		return partsOf(req.GetRequestId(), f.data, 10, summaryOf(f.data, "new"), false)
	}
	f.worker.mu.Unlock()
	d, err := f.diffs.Diff(context.Background(), run, f.account)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Done()
	if d.Check != runs.DiffChanged {
		t.Fatalf("check = %s, want changed", d.Check)
	}

	// The same head is only unrecorded: nothing moved.
	f.worker.mu.Lock()
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		return partsOf(req.GetRequestId(), f.data, 10, summaryOf(f.data, "old"), false)
	}
	f.worker.mu.Unlock()
	same, err := f.diffs.Diff(context.Background(), run, f.account)
	if err != nil {
		t.Fatal(err)
	}
	defer same.Done()
	if same.Check != runs.DiffUnrecorded {
		t.Fatalf("check = %s, want unrecorded", same.Check)
	}
}

// What a worker says of its list reaches the run's record.
func TestEndReportRecordsTheOmittedList(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{})
	_, id := f.running(time.Hour)
	end := succeeded(id, 1)
	end.GetExecutionEnded().Diff = &executionv1.DiffSummary{BaseCommit: "abc", HeadCommit: "def", Branch: "ro/x", OmittedIncomplete: true,
		Omitted: []*executionv1.OmittedFile{{Path: "re.bin", Bytes: 9, Modified: true}}}
	f.send(instA, end)
	d := f.exec(id).Diff
	if d == nil || !d.OmittedIncomplete || len(d.Omitted) != 1 || !d.Omitted[0].Modified || d.Omitted[0].Path != "re.bin" {
		t.Fatalf("recorded %+v", d)
	}
}
