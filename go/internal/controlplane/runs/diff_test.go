package runs_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/accounts"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/runs"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

// diffWorker is the gateway's registry for run diffs, with a worker that
// answers each DiffRequest with reply's parts, delivered as the gateway
// would, on the connection the request went on.
type diffWorker struct {
	mu                   sync.Mutex
	connected, supported bool
	conn                 gateway.ConnID
	requests             []*workerv1.DiffRequest
	reply                func(req *workerv1.DiffRequest) []*workerv1.DiffReply
	deliver              func(conn gateway.ConnID, workerID string, r *workerv1.DiffReply)
}

func (w *diffWorker) RunDiffs(string) (bool, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.connected, w.connected && w.supported
}

func (w *diffWorker) SendConn(workerID string, msg *workerv1.ControlPlaneMessage) (gateway.ConnID, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.connected {
		return 0, gateway.ErrWorkerOffline
	}
	if !w.supported {
		return 0, gateway.ErrFeatureNotNegotiated
	}
	req := msg.GetDiffRequest()
	w.requests = append(w.requests, req)
	conn, reply, deliver := w.conn, w.reply, w.deliver
	if reply != nil {
		// The parts arrive later, from the connection's read loop.
		go func() {
			for _, r := range reply(req) {
				deliver(conn, workerID, r)
			}
		}()
	}
	return conn, nil
}

type diffFixture struct {
	*fixture
	worker *diffWorker
	diffs  *runs.Diffs
	runID  string
	execID string
	// data is the diff the run recorded.
	data []byte
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// summaryOf is the worker's summary of data.
func summaryOf(data []byte, head string) *executionv1.DiffSummary {
	return &executionv1.DiffSummary{BaseCommit: "abc", HeadCommit: head, Branch: "ro/x", FilesChanged: 1, LinesAdded: 2,
		Bytes: uint64(len(data)), Sha256: sum(data)}
}

// partsOf splits data into parts of n bytes, the last with summary.
func partsOf(id string, data []byte, n int, summary *executionv1.DiffSummary, truncated bool) []*workerv1.DiffReply {
	var out []*workerv1.DiffReply
	for part := uint32(0); ; part++ {
		k := min(n, len(data))
		r := &workerv1.DiffReply{RequestId: id, Part: part, Data: data[:k]}
		data = data[k:]
		if len(data) == 0 {
			r.Last, r.Summary, r.Truncated = true, summary, truncated
			return append(out, r)
		}
		out = append(out, r)
	}
}

// newDiffFixture has one run ended with a recorded diff, its worker
// connected with run diffs and answering with that diff.
func newDiffFixture(t *testing.T, cfg runs.DiffConfig) *diffFixture {
	t.Helper()
	f := &diffFixture{fixture: newFixture(t), data: []byte("diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1,2 @@\n x\n+y\n+z\n")}
	f.worker = &diffWorker{connected: true, supported: true, conn: 7}
	f.diffs = runs.NewDiffs(f.svc, f.worker, cfg, quiet)
	f.worker.deliver = func(conn gateway.ConnID, workerID string, r *workerv1.DiffReply) {
		f.diffs.FromWorker(context.Background(), conn, workerID, r)
	}
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		return partsOf(req.GetRequestId(), f.data, 10, summaryOf(f.data, "def"), false)
	}
	v, id := f.running(time.Hour)
	f.runID, f.execID = v.Run.ID, id
	end := succeeded(id, 1)
	end.GetExecutionEnded().Diff = summaryOf(f.data, "def")
	f.send(instA, end)
	return f
}

// diff fetches the run's diff and gives its slot back at once, as a
// written response does.
func (f *diffFixture) diff() (runs.Diff, error) {
	d, err := f.diffs.Diff(context.Background(), f.runID, f.account)
	d.Done()
	return d, err
}

func TestDiffRelaysTheRecordedDiff(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{})
	d, err := f.diff()
	if err != nil {
		t.Fatal(err)
	}
	if string(d.Data) != string(f.data) || d.Check != runs.DiffMatches || d.Truncated || d.Summary.HeadCommit != "def" ||
		d.Summary.SHA256 != sum(f.data) || d.Recorded.SHA256 != sum(f.data) {
		t.Fatalf("diff = %+v", d)
	}
	req := f.worker.requests[0]
	if req.GetExecutionId() != f.execID || req.GetMaxBytes() != workerws.MaxDiffBytes || !ids.Valid(ids.DiffRequest, req.GetRequestId()) {
		t.Fatalf("request = %v", req)
	}
}

// The branch moved since the run ended: the worker's diff is consistent
// with its own summary but not the recorded one.
func TestDiffChangedSinceTheRun(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{})
	moved := []byte("diff --git a/x b/x\n+something else\n")
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		return partsOf(req.GetRequestId(), moved, 1000, summaryOf(moved, "fed"), false)
	}
	d, err := f.diff()
	if err != nil || d.Check != runs.DiffChanged || string(d.Data) != string(moved) || d.Recorded.HeadCommit != "def" {
		t.Fatalf("diff = %+v, %v; want it changed", d, err)
	}
}

// Truncated: the bytes cannot be hashed here, so the worker's summary of
// the whole diff is what is compared.
func TestDiffTruncatedComparesTheWholeDiffsSummary(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{})
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		return partsOf(req.GetRequestId(), f.data[:20], 10, summaryOf(f.data, "def"), true)
	}
	d, err := f.diff()
	if err != nil || !d.Truncated || d.Check != runs.DiffMatches || len(d.Data) != 20 || d.Summary.Bytes != int64(len(f.data)) {
		t.Fatalf("diff = %+v, %v", d, err)
	}
}

func TestDiffBadReplies(t *testing.T) {
	for name, reply := range map[string]func(id string, data []byte) []*workerv1.DiffReply{
		"bytes not matching their summary": func(id string, data []byte) []*workerv1.DiffReply {
			return partsOf(id, append([]byte("x"), data...), 10, summaryOf(data, "def"), false)
		},
		"a gap": func(id string, data []byte) []*workerv1.DiffReply {
			p := partsOf(id, data, 10, summaryOf(data, "def"), false)
			return append(p[:1], p[2:]...)
		},
		"no summary": func(id string, data []byte) []*workerv1.DiffReply {
			return partsOf(id, data, 10, nil, false)
		},
		"another base": func(id string, data []byte) []*workerv1.DiffReply {
			s := summaryOf(data, "def")
			s.BaseCommit = "zzz"
			return partsOf(id, data, 10, s, false)
		},
		"more than asked": func(id string, _ []byte) []*workerv1.DiffReply {
			big := []byte(strings.Repeat("x", 100))
			return partsOf(id, big, 10, summaryOf(big, "def"), false)
		},
		"truncated but whole": func(id string, data []byte) []*workerv1.DiffReply {
			return partsOf(id, data, 10, summaryOf(data, "def"), true)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDiffFixture(t, runs.DiffConfig{MaxBytes: 80})
			f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply { return reply(req.GetRequestId(), f.data) }
			if _, err := f.diff(); !errors.Is(err, runs.ErrDiffBadReply) {
				t.Fatalf("err = %v, want a bad reply", err)
			}
		})
	}
}

func TestDiffWorkerErrors(t *testing.T) {
	for code, want := range map[workerv1.DiffError_Code]error{
		workerv1.DiffError_CODE_UNKNOWN_EXECUTION: runs.ErrDiffGone,
		workerv1.DiffError_CODE_NO_BRANCH:         runs.ErrDiffGone,
		workerv1.DiffError_CODE_NOT_ENDED:         runs.ErrNoDiff,
		workerv1.DiffError_CODE_BUSY:              runs.ErrDiffBusy,
		workerv1.DiffError_CODE_FAILED:            runs.ErrDiffFailed,
	} {
		f := newDiffFixture(t, runs.DiffConfig{})
		f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
			return []*workerv1.DiffReply{{RequestId: req.GetRequestId(), Last: true,
				Error: &workerv1.DiffError{Code: code, Detail: "branch gone\x1b[31m"}}}
		}
		_, err := f.diff()
		if !errors.Is(err, want) || strings.ContainsRune(err.Error(), 0x1b) {
			t.Errorf("%v: err = %v, want %v without control characters", code, err, want)
		}
	}
}

// The worker offline, before and during the request: a clear error.
func TestDiffWorkerOffline(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{})
	f.worker.connected = false
	if _, err := f.diff(); !errors.Is(err, runs.ErrWorkerOffline) {
		t.Fatalf("offline: err = %v", err)
	}

	f.worker.connected = true
	f.worker.reply = nil // never answers
	done := make(chan error, 1)
	go func() { _, err := f.diff(); done <- err }()
	waitFor(t, func() bool {
		f.worker.mu.Lock()
		defer f.worker.mu.Unlock()
		return len(f.worker.requests) == 1
	})
	f.diffs.ConnGone(context.Background(), 7)
	if err := <-done; !errors.Is(err, runs.ErrWorkerOffline) {
		t.Fatalf("gone mid-request: err = %v", err)
	}

	f.worker.supported = false
	if _, err := f.diff(); !errors.Is(err, runs.ErrDiffNotSupported) {
		t.Fatalf("an older worker: err = %v", err)
	}
}

func TestDiffTimeoutAndStrayParts(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{Timeout: 200 * time.Millisecond})
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		p := partsOf(req.GetRequestId(), f.data, 10, summaryOf(f.data, "def"), false)
		// Parts on another connection are not this call's.
		f.diffs.FromWorker(context.Background(), 8, f.fixture.worker, p[0])
		return p[:1]
	}
	if _, err := f.diff(); !errors.Is(err, runs.ErrDiffTimeout) {
		t.Fatalf("err = %v, want a timeout", err)
	}
}

func TestDiffNeedsAnEndedRunOfTheCaller(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{})
	if _, err := f.diffs.Diff(context.Background(), f.runID, ids.New(ids.Account)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("another account: err = %v", err)
	}
	v, _ := f.running(time.Hour)
	if _, err := f.diffs.Diff(context.Background(), v.Run.ID, f.account); !errors.Is(err, runs.ErrNoDiff) {
		t.Fatalf("a running run: err = %v", err)
	}
	if len(f.worker.requests) != 0 {
		t.Fatal("a worker was asked for a diff that cannot be")
	}
}

func TestDiffBusy(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{MaxInFlight: 1, Timeout: time.Second})
	f.worker.reply = nil
	go func() { _, _ = f.diff() }()
	waitFor(t, func() bool {
		f.worker.mu.Lock()
		defer f.worker.mu.Unlock()
		return len(f.worker.requests) == 1
	})
	if _, err := f.diff(); !errors.Is(err, runs.ErrDiffBusy) {
		t.Fatalf("err = %v, want busy", err)
	}
}

// A diff holds its slot, and its share of the byte budget, until Done:
// until its response is written, not only until it arrived.
func TestDiffHoldsItsSlotUntilDone(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{MaxInFlight: 1})
	d, err := f.diffs.Diff(context.Background(), f.runID, f.account)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.diff(); !errors.Is(err, runs.ErrDiffBusy) {
		t.Fatalf("a second diff before the first was written: err = %v, want busy", err)
	}
	d.Done()
	d.Done() // harmless
	if _, err := f.diff(); err != nil {
		t.Fatalf("after Done: %v", err)
	}
}

// All diffs in flight share one byte budget, whichever worker they are
// from: over it, a request is busy. These tests of the budget itself give
// the one account the whole of it as its share.
func TestDiffByteBudget(t *testing.T) {
	// A diff reserves its recorded size and some 300 KiB of slack: room
	// for one, not two.
	f := newDiffFixture(t, runs.DiffConfig{MaxInFlight: 10, MaxPerAccount: 10, Budget: 400 << 10, AccountShare: 400 << 10})
	d, err := f.diffs.Diff(context.Background(), f.runID, f.account)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.diff(); !errors.Is(err, runs.ErrDiffBusy) {
		t.Fatalf("over the budget: err = %v, want busy", err)
	}
	d.Done()
	if _, err := f.diff(); err != nil {
		t.Fatalf("within the budget again: %v", err)
	}
}

// A diff reserves what its run recorded, not the cap: many small diffs fit
// a budget that holds only one diff of the cap.
func TestDiffReservesTheRecordedSize(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{MaxInFlight: 10, MaxPerAccount: 10, Budget: 24 << 20, AccountShare: 24 << 20})
	var held []runs.Diff
	defer func() {
		for _, d := range held {
			d.Done()
		}
	}()
	for i := range 10 {
		d, err := f.diffs.Diff(context.Background(), f.runID, f.account)
		if err != nil {
			t.Fatalf("diff %d of a %d-byte run: %v", i, len(f.data), err)
		}
		held = append(held, d)
	}
}

// A diff that outgrows its reservation takes more of the budget, and fails
// cleanly, busy, when there is none; the budget is whole again after.
func TestDiffOutgrowingItsReservation(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{MaxInFlight: 10, MaxPerAccount: 10, Budget: 1 << 20, AccountShare: 1 << 20})
	grown := []byte("diff --git a/x b/x\n" + strings.Repeat("+a line the run did not record\n", (600<<10)/31))
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		return partsOf(req.GetRequestId(), grown, 40<<10, summaryOf(grown, "fed"), false)
	}
	if d, err := f.diff(); err != nil || d.Check != runs.DiffChanged || len(d.Data) != len(grown) {
		t.Fatalf("a larger diff within the budget: %v", err)
	}
	huge := []byte("diff --git a/x b/x\n" + strings.Repeat("+far more than the budget holds\n", (2<<20)/32))
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		return partsOf(req.GetRequestId(), huge, 40<<10, summaryOf(huge, "fed"), false)
	}
	if _, err := f.diff(); !errors.Is(err, runs.ErrDiffBusy) {
		t.Fatalf("a diff larger than the budget: err = %v, want busy", err)
	}
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		return partsOf(req.GetRequestId(), grown, 40<<10, summaryOf(grown, "fed"), false)
	}
	if _, err := f.diff(); err != nil {
		t.Fatalf("the budget leaked: %v", err)
	}
}

// A bad reply gives its whole reservation back.
func TestDiffBadReplyLeaksNoBudget(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{MaxInFlight: 10, MaxPerAccount: 10, Budget: 400 << 10, AccountShare: 400 << 10})
	good := f.worker.reply
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		return partsOf(req.GetRequestId(), f.data, 10, summaryOf([]byte("other"), "def"), false)
	}
	for range 3 {
		if _, err := f.diff(); !errors.Is(err, runs.ErrDiffBadReply) {
			t.Fatalf("err = %v, want a bad reply", err)
		}
	}
	f.worker.reply = good
	if _, err := f.diff(); err != nil {
		t.Fatalf("after bad replies: %v", err)
	}
}

// otherAccount makes a second account with a worker of its own and an
// ended run on it, with the same recorded diff, and returns the account
// and the run.
func (f *diffFixture) otherAccount(t *testing.T) (account, runID string) {
	t.Helper()
	ctx := context.Background()
	account, workerID := ids.New(ids.Account), ids.New(ids.Worker)
	f.tx(func(tx store.Tx) error {
		if err := tx.CreateAccount(ctx, store.Account{ID: account, Email: account + "@example.com", CreatedAt: t0}); err != nil {
			return err
		}
		if _, err := tx.UpsertWorker(ctx, worker.Worker{ID: workerID, DisplayName: "other", OS: "linux", Architecture: "amd64",
			WorkerVersion: "0.1.0", FirstSeenAt: t0, LastConnectedAt: t0}); err != nil {
			return err
		}
		return tx.ClaimWorker(ctx, workerID, account)
	})
	session := ids.New(ids.WorkerSession)
	f.tx(func(tx store.Tx) error {
		return tx.InsertSession(ctx, worker.Session{ID: session, WorkerID: workerID, ProtocolVersion: worker.ProtocolV1,
			WorkerVersion: "0.1.0", StartedAt: f.clock.Now(), LastHeartbeatAt: f.clock.Now()})
	})
	v, err := f.svc.Create(ctx, account, runs.CreateRequest{WorkerID: workerID, AgentType: "claude-code", RepoPath: "/srv/repo",
		BaseRef: "main", Task: "fix it", WallClock: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	from := gateway.Sender{WorkerID: workerID, InstanceID: instA, WorkerSessionID: session}
	id := v.Execution.ID
	f.svc.FromWorker(ctx, from, accepted(id, instA, executionv1.ExecutionAccepted_STATE_ACCEPTED))
	f.svc.FromWorker(ctx, from, event(id, 1, started()))
	end := succeeded(id, 1)
	end.GetExecutionEnded().Diff = summaryOf(f.data, "def")
	f.svc.FromWorker(ctx, from, end)
	return account, v.Run.ID
}

// One account's diffs that never come cannot take another account's: each
// account has MaxPerAccount diffs in flight at most, and the budget keeps
// room beyond them.
func TestDiffOneAccountCannotStarveAnother(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{MaxInFlight: 10, Timeout: 5 * time.Second})
	otherAccount, otherRun := f.otherAccount(t)
	// The first account's worker never answers.
	answering := f.worker.reply
	f.worker.reply = nil
	for range 2 {
		go func() {
			d, _ := f.diffs.Diff(context.Background(), f.runID, f.account)
			d.Done()
		}()
	}
	waitFor(t, func() bool {
		f.worker.mu.Lock()
		defer f.worker.mu.Unlock()
		return len(f.worker.requests) == 2
	})
	if _, err := f.diff(); !errors.Is(err, runs.ErrDiffBusy) {
		t.Fatalf("a third diff of the stuck account: err = %v, want busy", err)
	}
	f.worker.mu.Lock()
	f.worker.reply = answering
	f.worker.mu.Unlock()
	d, err := f.diffs.Diff(context.Background(), otherRun, otherAccount)
	defer d.Done()
	if err != nil || string(d.Data) != string(f.data) {
		t.Fatalf("the other account's diff: %v", err)
	}
}

// A reader that goes away, or a timeout, tells the worker to stop the
// diff, and frees the slot.
func TestDiffCancelsTheWorkersDiffWhenTheReaderGoes(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{MaxInFlight: 1})
	f.worker.reply = nil // never answers
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		d, err := f.diffs.Diff(ctx, f.runID, f.account)
		d.Done()
		done <- err
	}()
	waitFor(t, func() bool {
		f.worker.mu.Lock()
		defer f.worker.mu.Unlock()
		return len(f.worker.requests) == 1
	})
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	f.worker.mu.Lock()
	reqs := slices.Clone(f.worker.requests)
	f.worker.mu.Unlock()
	if len(reqs) != 2 || !reqs[1].GetCancel() || reqs[1].GetRequestId() != reqs[0].GetRequestId() {
		t.Fatalf("requests = %v, want the diff and its cancel", reqs)
	}
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		return partsOf(req.GetRequestId(), f.data, 10, summaryOf(f.data, "def"), false)
	}
	if _, err := f.diff(); err != nil {
		t.Fatalf("the slot was not freed: %v", err)
	}
}

// Busy, by the worker's slots or the byte budget, is 503 with Retry-After.
func TestDiffRouteBusy(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{MaxInFlight: 1})
	d, err := f.diffs.Diff(context.Background(), f.runID, f.account)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Done()
	if w := f.get(t, f.account, ""); w.Code != http.StatusServiceUnavailable || problemCode(t, w) != "busy" || w.Header().Get("Retry-After") == "" {
		t.Fatalf("busy: %d %v %s", w.Code, w.Header(), w.Body.String())
	}
}

// A reader that stops reading cannot hold a diff's slot and memory past
// the write deadline.
func TestDiffRouteWriteDeadline(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{MaxInFlight: 1, WriteTimeout: 100 * time.Millisecond})
	big := []byte("diff --git a/x b/x\n" + strings.Repeat("+a line nobody reads\n", (8<<20)/21))
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		return partsOf(req.GetRequestId(), big, 40<<10, summaryOf(big, "fed"), false)
	}
	e := runs.NewEndpoints(f.svc, quiet).WithDiffs(f.diffs)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.SetPathValue("id", f.runID)
		e.Diff(w, r.WithContext(accounts.WithAccount(r.Context(), accounts.Account{ID: f.account})))
	}))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/?allow_changed=true")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close() // never read
	waitFor(t, func() bool {
		d, err := f.diffs.Diff(context.Background(), f.runID, f.account)
		d.Done()
		return !errors.Is(err, runs.ErrDiffBusy)
	})
}

// Integrity: a byte changed in transit (same length), a part missing from
// a truncated diff, and the same head with another sha256.
func TestDiffIntegrity(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{})
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		bad := slices.Clone(f.data)
		bad[5] ^= 1
		return partsOf(req.GetRequestId(), bad, 10, summaryOf(f.data, "def"), false)
	}
	if _, err := f.diff(); !errors.Is(err, runs.ErrDiffBadReply) {
		t.Fatalf("a changed byte: err = %v, want a bad reply", err)
	}
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		p := partsOf(req.GetRequestId(), f.data[:30], 10, summaryOf(f.data, "def"), true)
		return append(p[:1], p[2:]...)
	}
	if _, err := f.diff(); !errors.Is(err, runs.ErrDiffBadReply) {
		t.Fatalf("a gap in a truncated diff: err = %v, want a bad reply", err)
	}
	other := []byte("diff --git a/x b/x\n+same head, other bytes\n")
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		return partsOf(req.GetRequestId(), other, 1000, summaryOf(other, "def"), false)
	}
	if d, err := f.diff(); err != nil || d.Check != runs.DiffChanged {
		t.Fatalf("same head, other sha256: %+v, %v; want changed", d, err)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// ---- HTTP ---------------------------------------------------------------

func (f *diffFixture) get(t *testing.T, account, query string) *httptest.ResponseRecorder {
	t.Helper()
	e := runs.NewEndpoints(f.svc, quiet).WithDiffs(f.diffs)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/runs/{id}/diff", e.Diff)
	r := httptest.NewRequest(http.MethodGet, "/api/v1/runs/"+f.runID+"/diff"+query, nil)
	r = r.WithContext(accounts.WithAccount(r.Context(), accounts.Account{ID: account}))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

func problemCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var p struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatalf("not a problem: %s", w.Body.String())
	}
	return p.Code
}

func TestDiffRoute(t *testing.T) {
	f := newDiffFixture(t, runs.DiffConfig{})
	w := f.get(t, f.account, "")
	h := w.Header()
	if w.Code != http.StatusOK || w.Body.String() != string(f.data) || h.Get("Content-Type") != "text/x-diff" ||
		h.Get(runs.HeaderDiffCheck) != "matches" || h.Get(runs.HeaderDiffTruncated) != "false" ||
		h.Get(runs.HeaderDiffSHA256) != sum(f.data) || h.Get(runs.HeaderDiffBytes) != strconv.Itoa(len(f.data)) ||
		h.Get(runs.HeaderDiffBaseCommit) != "abc" || h.Get(runs.HeaderDiffHeadCommit) != "def" ||
		h.Get(runs.HeaderDiffFilesChanged) != "1" || h.Get(runs.HeaderDiffLinesAdded) != "2" || h.Get("Cache-Control") != "no-store" ||
		h.Get("Content-Security-Policy") != "sandbox" || !strings.HasPrefix(h.Get("Content-Disposition"), "attachment") {
		t.Fatalf("%d %v %q", w.Code, h, w.Body.String())
	}

	if w := f.get(t, ids.New(ids.Account), ""); w.Code != http.StatusNotFound || problemCode(t, w) != "not_found" {
		t.Fatalf("another account: %d %s", w.Code, w.Body.String())
	}
	if w := f.get(t, f.account, "?allow_changed=maybe"); w.Code != http.StatusBadRequest {
		t.Fatalf("bad allow_changed: %d", w.Code)
	}

	moved := []byte("diff --git a/x b/x\n+moved\n")
	f.worker.reply = func(req *workerv1.DiffRequest) []*workerv1.DiffReply {
		return partsOf(req.GetRequestId(), moved, 1000, summaryOf(moved, "fed"), false)
	}
	if w := f.get(t, f.account, ""); w.Code != http.StatusConflict || problemCode(t, w) != "diff_changed" ||
		w.Header().Get(runs.HeaderDiffCheck) != "changed" {
		t.Fatalf("changed: %d %s", w.Code, w.Body.String())
	}
	if w := f.get(t, f.account, "?allow_changed=true"); w.Code != http.StatusOK || w.Body.String() != string(moved) ||
		w.Header().Get(runs.HeaderDiffCheck) != "changed" || w.Header().Get(runs.HeaderDiffHeadCommit) != "fed" {
		t.Fatalf("changed, allowed: %d %v %s", w.Code, w.Header(), w.Body.String())
	}

	f.worker.connected = false
	if w := f.get(t, f.account, ""); w.Code != http.StatusConflict || problemCode(t, w) != "worker_offline" {
		t.Fatalf("offline: %d %s", w.Code, w.Body.String())
	}
}
