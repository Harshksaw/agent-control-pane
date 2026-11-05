package runs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

// Run diffs (plan task A10, design §10): pull-through, never stored. On
// request the control plane asks the run's worker for its execution's
// canonical diff, joins the worker's DiffReply parts in memory, checks the
// bytes against the sha256 the end report recorded, and hands them to the
// reader. Nothing of a diff is written anywhere, nor logged: logs carry
// request and run ids and error codes.

// Errors from Diff, besides store.ErrNotFound (no such run, or another
// account's) and ErrWorkerOffline.
var (
	// ErrNoDiff: the run has not ended, or ended without a branch (it
	// failed before its workspace was made), so there is no diff yet.
	ErrNoDiff = errors.New("the run has no diff: it has not ended, or ended before its workspace was made")
	// ErrDiffNotSupported: the worker is connected but does not serve run
	// diffs: it is older than this control plane.
	ErrDiffNotSupported = errors.New("the worker does not serve run diffs; update it")
	// ErrDiffBusy: as many diffs as allowed are in flight to this worker,
	// or the worker is computing as many as it allows.
	ErrDiffBusy = errors.New("too many diffs requested from this worker at once; try again shortly")
	// ErrDiffGone: the worker no longer has the execution's record, or its
	// branch or base commit is gone from the repository.
	ErrDiffGone = errors.New("the worker no longer has this run's branch")
	// ErrDiffTimeout: the worker did not send the whole diff in time.
	ErrDiffTimeout = errors.New("the worker did not send the diff in time")
	// ErrDiffBadReply: the worker's parts were out of order, too large, or
	// did not match their own summary.
	ErrDiffBadReply = errors.New("the worker's diff was malformed")
	// ErrDiffFailed: the worker could not compute the diff.
	ErrDiffFailed = errors.New("the worker could not compute the diff")
)

// DiffCheck is how a diff compares with the sha256 its run's end report
// recorded.
type DiffCheck string

const (
	// DiffMatches: the bytes are the recorded diff.
	DiffMatches DiffCheck = "matches"
	// DiffChanged: the branch moved since the run ended (or something
	// rewrote it): these bytes are not what the run recorded.
	DiffChanged DiffCheck = "changed"
	// DiffUnrecorded: the end report recorded no sha256 (the worker could
	// not summarize the branch then), so there is nothing to compare the bytes
	// with. A head it did record still has to match, or the diff is
	// DiffChanged.
	DiffUnrecorded DiffCheck = "unrecorded"
)

// Diff is one run's diff as its worker sent it now.
type Diff struct {
	// Data is the canonical diff, or its start when Truncated.
	Data []byte
	// Summary is the whole diff's, from the worker: its sha256 and bytes
	// are those of the whole diff even when Truncated, and HeadCommit is
	// the branch's commit now.
	Summary   execution.DiffSummary
	Truncated bool
	// Recorded is the end report's summary.
	Recorded execution.DiffSummary
	Check    DiffCheck

	// release gives back the diff's slot and its share of the byte
	// budget; Done calls it.
	release func()
}

// Done gives back what the diff holds: its in-flight slot and its share of
// the byte budget. Call it once Data is written out, or dropped; again is
// harmless.
func (d Diff) Done() {
	if d.release != nil {
		d.release()
	}
}

// DiffConns reaches workers' connections for diffs: *gateway.Registry.
type DiffConns interface {
	RunDiffs(workerID string) (connected, supported bool)
	SendConn(workerID string, msg *workerv1.ControlPlaneMessage) (gateway.ConnID, error)
}

// DiffConfig tunes Diffs. Zero fields take the defaults.
type DiffConfig struct {
	// MaxBytes is the most diff bytes asked of a worker: design §10's
	// cap, workerws.MaxDiffBytes (20 MiB), which is also the most a
	// worker sends.
	MaxBytes int
	// Timeout bounds one diff, from the request to its last part. Default
	// 2 minutes.
	Timeout time.Duration
	// MaxInFlight bounds one worker's diffs at once. Default 2, which is
	// also what a worker computes at once.
	MaxInFlight int
	// MaxPerAccount bounds one account's diffs at once, across its
	// workers. Default 2: with the default cap and budget, one account
	// can never hold more than about 42% of the budget.
	MaxPerAccount int
	// AccountShare bounds the bytes one account's calls hold of the
	// budget: an account may hold its share whatever anyone asked, and
	// may hold more only while no other account holds any, and never so
	// much that another account's share would not fit. So a second account
	// always has room for its share, however the first got there (the
	// third challenge of #159, the challenge of #161). Past a second account
	// this promises nothing: three accounts can fill the budget and refuse a
	// fourth, at the defaults. Default Budget/3,
	// which covers one full-cap diff plus its slack.
	AccountShare int64
	// Budget bounds the bytes all diffs in flight may hold at once, from
	// their request until their answer is written. Each reserves what its
	// run recorded (at most MaxBytes) plus diffSlack at the request, and
	// more as its parts need it, up to MaxBytes. Default 96 MiB, three
	// shares. A request, or a diff that outgrows its reservation, finding
	// no room is busy.
	Budget int64
	// WriteTimeout bounds writing one diff to its reader. Default 2
	// minutes.
	WriteTimeout time.Duration
	// IdleRead is the minimum read rate: a diff with no part for this long
	// since its last one is given up, and its slot and share of the budget
	// go back without waiting out the whole timeout. It is measured from
	// the last part, so parts closer together than this always keep a diff
	// going. Before the first part only Timeout bounds the wait: the worker
	// may be computing. Default 15 seconds.
	IdleRead time.Duration
}

// diffPartRoom is what a part may carry besides its data: the request id,
// index, flags and the last part's summary.
const diffPartRoom = 4 << 10

// Diffs relays run diffs. It is the gateway's DiffsHandler.
type Diffs struct {
	runs  *Service
	conns DiffConns
	cfg   DiffConfig
	log   *slog.Logger

	mu        sync.Mutex
	calls     map[string]*diffCall // request id -> call
	inFlight  map[string]int       // worker id -> calls
	byAccount map[string]int       // account id -> calls
	// accountBytes are the bytes each account's calls hold of the budget,
	// against cfg.AccountShare.
	accountBytes map[string]int64
	used         int64 // bytes reserved by calls, against cfg.Budget
}

// diffSlack is what a call reserves beyond its run's recorded size: a
// branch that moved a little, and the last part.
const diffSlack = 256<<10 + workerws.MaxFilesPartBytes

// initialReserve is what a call reserves at its request: the recorded
// size, at most the cap, plus diffSlack.
func (d *Diffs) initialReserve(recorded int64) int64 {
	return min(max(recorded, 0), int64(d.cfg.MaxBytes)) + diffSlack
}

// growLocked reserves room for need bytes of data in c and one part more,
// and reports whether the budget and c's account had room. It doubles the
// reservation, up to the cap and its slack, or takes all the room there is if
// less, so a diff near the budget's edge does not grow, and copy, part by part.
func (d *Diffs) growLocked(c *diffCall, need int) bool {
	exact := int64(need) + workerws.MaxFilesPartBytes
	if exact <= c.reserved {
		return true
	}
	want := min(max(exact, 2*c.reserved), int64(c.maxBytes)+diffSlack)
	others := d.accountBytes[c.accountID] - c.reserved
	want = min(want, d.cfg.Budget-(d.used-c.reserved), d.mostHeldLocked(c.accountID)-others)
	if want < exact {
		return false
	}
	d.used += want - c.reserved
	d.accountBytes[c.accountID] += want - c.reserved
	c.reserved = want
	return true
}

// mostHeldLocked is the most an account's calls may hold now: canHoldLocked's
// limit. The global budget is checked apart.
func (d *Diffs) mostHeldLocked(accountID string) int64 {
	for id, held := range d.accountBytes {
		if id != accountID && held > 0 {
			return d.cfg.AccountShare
		}
	}
	return max(d.cfg.AccountShare, d.cfg.Budget-d.cfg.AccountShare)
}

// canHoldLocked says whether an account whose calls would hold total
// bytes may: within its share always; beyond it only while every other
// account holds none of the budget and a share would still fit beside it,
// so a second account's share is never starved, even with no queue to wait in
// (the third challenge of #159, the challenge of #161). This holds while
// AccountShare is at most half the budget, as its default is. The global
// budget is checked apart.
func (d *Diffs) canHoldLocked(accountID string, total int64) bool {
	return total <= d.mostHeldLocked(accountID)
}

type diffCall struct {
	workerID  string
	accountID string
	conn      gateway.ConnID
	maxBytes  int
	reserved  int64 // bytes held against the budget
	parts     uint32
	size      int // the parts' proto.Size
	data      []byte
	last      *workerv1.DiffReply
	err       error
	done      chan struct{}
	// lastPart is when the latest part arrived. Zero until one does.
	lastPart time.Time
	finished bool
}

// NewDiffs returns the relay over runs' records and conns.
func NewDiffs(runs *Service, conns DiffConns, cfg DiffConfig, log *slog.Logger) *Diffs {
	if cfg.MaxBytes <= 0 || cfg.MaxBytes > workerws.MaxDiffBytes {
		cfg.MaxBytes = workerws.MaxDiffBytes
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 2 * time.Minute
	}
	if cfg.MaxInFlight <= 0 {
		cfg.MaxInFlight = 2
	}
	if cfg.MaxPerAccount <= 0 {
		cfg.MaxPerAccount = 2
	}
	if cfg.Budget <= 0 {
		cfg.Budget = 96 << 20
	}
	if cfg.AccountShare <= 0 {
		cfg.AccountShare = cfg.Budget / 3
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = 2 * time.Minute
	}
	if cfg.IdleRead <= 0 {
		cfg.IdleRead = 15 * time.Second
	}
	return &Diffs{runs: runs, conns: conns, cfg: cfg, log: log, calls: map[string]*diffCall{}, inFlight: map[string]int{},
		byAccount: map[string]int{}, accountBytes: map[string]int64{}}
}

// Diff fetches the diff of one of the account's runs from its worker.
func (d *Diffs) Diff(ctx context.Context, runID, accountID string) (Diff, error) {
	v, err := d.runs.Get(ctx, runID, accountID)
	if err != nil {
		return Diff{}, err
	}
	e := v.Execution
	if e.ID == "" || e.EndedAt == nil || e.Diff == nil || e.Diff.BaseCommit == "" {
		return Diff{}, ErrNoDiff
	}
	recorded := *e.Diff
	switch connected, supported := d.conns.RunDiffs(e.WorkerID); {
	case !connected:
		return Diff{}, ErrWorkerOffline
	case !supported:
		return Diff{}, ErrDiffNotSupported
	}

	id := ids.New(ids.DiffRequest)
	c := &diffCall{workerID: e.WorkerID, accountID: accountID, maxBytes: d.cfg.MaxBytes, done: make(chan struct{}),
		reserved: d.initialReserve(recorded.Bytes)}
	d.mu.Lock()
	switch {
	case d.byAccount[accountID] >= d.cfg.MaxPerAccount:
		d.mu.Unlock()
		return Diff{}, fmt.Errorf("%w: this account has %d diffs in flight already", ErrDiffBusy, d.cfg.MaxPerAccount)
	case d.inFlight[e.WorkerID] >= d.cfg.MaxInFlight:
		d.mu.Unlock()
		return Diff{}, ErrDiffBusy
	case !d.canHoldLocked(accountID, d.accountBytes[accountID]+c.reserved):
		d.mu.Unlock()
		return Diff{}, fmt.Errorf("%w: this account's share of the diff budget is held; wait for its diffs to be written", ErrDiffBusy)
	case d.used+c.reserved > d.cfg.Budget:
		d.mu.Unlock()
		return Diff{}, fmt.Errorf("%w: the control plane holds as many diffs as it allows", ErrDiffBusy)
	}
	d.calls[id] = c
	d.inFlight[e.WorkerID]++
	d.byAccount[accountID]++
	d.accountBytes[accountID] += c.reserved
	d.used += c.reserved
	// Reserved first, then allocated: room for the recorded size at once,
	// never more than the cap.
	c.data = make([]byte, 0, min(max(recorded.Bytes, 0), int64(d.cfg.MaxBytes)))
	// Sent under the lock, so no part is matched before the call knows the
	// connection it went on. SendConn never blocks.
	conn, err := d.conns.SendConn(e.WorkerID, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_DiffRequest{
		DiffRequest: &workerv1.DiffRequest{RequestId: id, ExecutionId: e.ID, MaxBytes: uint64(d.cfg.MaxBytes)},
	}})
	c.conn = conn
	d.mu.Unlock()
	// The slot and the budget are held until the caller has written the
	// diff out (Diff.Done), or until here on any error.
	release := sync.OnceFunc(func() { d.forget(id) })
	ok := false
	defer func() {
		if !ok {
			release()
		}
	}()
	if err != nil {
		switch {
		case errors.Is(err, gateway.ErrWorkerOffline):
			return Diff{}, ErrWorkerOffline
		case errors.Is(err, gateway.ErrFeatureNotNegotiated):
			return Diff{}, ErrDiffNotSupported
		case errors.Is(err, gateway.ErrQueueFull):
			return Diff{}, ErrDiffBusy
		}
		return Diff{}, err
	}

	timer := time.NewTimer(d.cfg.Timeout)
	defer timer.Stop()
	stall := time.NewTimer(d.cfg.IdleRead)
	defer stall.Stop()
loop:
	for {
		select {
		case <-c.done:
			break loop
		case <-timer.C:
			d.finish(c, ErrDiffTimeout)
			break loop
		case <-stall.C:
			d.mu.Lock()
			last := c.lastPart
			// No part yet: the worker may be computing, and only the whole
			// timeout bounds that. Otherwise wait out what is left of the
			// window since the latest part.
			wait := d.cfg.IdleRead
			if !last.IsZero() {
				wait -= time.Since(last)
			}
			if wait <= 0 {
				d.finishLocked(c, fmt.Errorf("%w: no part for %s", ErrDiffTimeout, d.cfg.IdleRead))
				d.mu.Unlock()
				break loop
			}
			d.mu.Unlock()
			stall.Reset(wait)
		case <-ctx.Done():
			d.finish(c, ctx.Err())
			break loop
		}
	}
	d.mu.Lock()
	data, last, err := c.data, c.last, c.err
	d.mu.Unlock()
	if err != nil {
		if !errors.Is(err, ErrWorkerOffline) && last == nil {
			// The worker may still be computing or sending it: tell it to
			// stop. Best effort: a full queue or a gone connection drops it.
			_, _ = d.conns.SendConn(e.WorkerID, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_DiffRequest{
				DiffRequest: &workerv1.DiffRequest{RequestId: id, Cancel: true},
			}})
		}
		d.log.Info("run diff failed", slog.String("request_id", id), slog.String("run_id", runID), slog.String("error", diffErrorCode(err)))
		return Diff{}, err
	}
	out, err := d.check(data, last, recorded)
	if err != nil {
		return Diff{}, err
	}
	ok = true
	out.release = release
	return out, nil
}

// check reads the last part's summary and compares the diff with the
// recorded one. An untruncated diff's bytes are hashed here and must match
// the worker's own summary; a truncated one's summary is the worker's
// word for the whole diff.
func (d *Diffs) check(data []byte, last *workerv1.DiffReply, recorded execution.DiffSummary) (Diff, error) {
	s := last.GetSummary()
	if s == nil {
		return Diff{}, fmt.Errorf("%w: no summary", ErrDiffBadReply)
	}
	out := Diff{
		Data: data, Truncated: last.GetTruncated(), Recorded: recorded,
		Summary: execution.DiffSummary{
			BaseCommit: s.GetBaseCommit(), HeadCommit: s.GetHeadCommit(), FilesChanged: int(s.GetFilesChanged()),
			LinesAdded: int(min(s.GetLinesAdded(), 1<<31)), LinesDeleted: int(min(s.GetLinesDeleted(), 1<<31)),
			Bytes: int64(min(s.GetBytes(), 1<<62)), SHA256: s.GetSha256(), OmittedIncomplete: s.GetOmittedIncomplete(),
			Omitted: omittedOf(s),
		},
	}
	sum := sha256.Sum256(data)
	switch {
	case out.Truncated && (uint64(len(data)) >= s.GetBytes() || len(data) > d.cfg.MaxBytes):
		return Diff{}, fmt.Errorf("%w: a truncated diff of %d bytes from %d", ErrDiffBadReply, len(data), s.GetBytes())
	case !out.Truncated && (uint64(len(data)) != s.GetBytes() || hex.EncodeToString(sum[:]) != s.GetSha256()):
		return Diff{}, fmt.Errorf("%w: the bytes do not match their summary", ErrDiffBadReply)
	case out.Summary.BaseCommit != recorded.BaseCommit:
		return Diff{}, fmt.Errorf("%w: the diff is against %s, not the run's base %s", ErrDiffBadReply, out.Summary.BaseCommit, recorded.BaseCommit)
	}
	switch {
	case recorded.HeadCommit != "" && recorded.HeadCommit != out.Summary.HeadCommit:
		// Before the sha256: a run that recorded none is no way to move a branch
		// past its review.
		out.Check = DiffChanged
	case recorded.SHA256 == "":
		out.Check = DiffUnrecorded
	case recorded.SHA256 == out.Summary.SHA256 && recorded.HeadCommit == out.Summary.HeadCommit:
		out.Check = DiffMatches
	default:
		out.Check = DiffChanged
	}
	return out, nil
}

// FromWorker takes one part that arrived on connection conn. Parts are
// matched by connection and request id: one for a call that is unknown,
// finished, or sent on another connection (or to another worker) is
// dropped.
func (d *Diffs) FromWorker(_ context.Context, conn gateway.ConnID, workerID string, reply *workerv1.DiffReply) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c, ok := d.calls[reply.GetRequestId()]
	if !ok || c.conn != conn || c.workerID != workerID || c.finished {
		d.log.Debug("dropping a diff part for no waiting request", slog.String("request_id", reply.GetRequestId()))
		return
	}
	if e := reply.GetError(); e != nil {
		d.finishLocked(c, diffWorkerError(e, reply.GetSummary()))
		return
	}
	if reply.GetPart() != c.parts {
		d.finishLocked(c, fmt.Errorf("%w: part %d where %d was next", ErrDiffBadReply, reply.GetPart(), c.parts))
		return
	}
	// Everything kept is counted, so a worker cannot hold memory with
	// parts that carry little data.
	c.size += max(proto.Size(reply), 1)
	c.parts++
	c.lastPart = time.Now()
	if len(c.data)+len(reply.GetData()) > c.maxBytes || c.size > c.maxBytes+int(c.parts)*diffPartRoom {
		d.finishLocked(c, fmt.Errorf("%w: more than the %d bytes asked", ErrDiffBadReply, c.maxBytes))
		return
	}
	if need := len(c.data) + len(reply.GetData()); need > cap(c.data) {
		// More than reserved: reserve more first, or fail cleanly.
		if !d.growLocked(c, need) {
			d.finishLocked(c, fmt.Errorf("%w: the diff is larger than its run recorded, and the control plane has no room for more of it now", ErrDiffBusy))
			return
		}
		// To what is reserved and no further, leaving the one part the
		// reservation counts on, so the budget covers the live bytes, never
		// past the cap. Old buffers wait for the garbage collector, so the heap
		// can run well past the budget for a while: it bounds what is held, not
		// what has been allocated.
		grown := make([]byte, len(c.data), min(c.reserved-workerws.MaxFilesPartBytes, int64(c.maxBytes)))
		copy(grown, c.data)
		c.data = grown
	}
	c.data = append(c.data, reply.GetData()...)
	if reply.GetLast() {
		c.last = reply
		d.finishLocked(c, nil)
	}
}

// ConnGone fails the calls sent on a connection that ended: as offline when
// nothing had arrived, as timed out when the parts stopped part-way.
func (d *Diffs) ConnGone(_ context.Context, conn gateway.ConnID) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, c := range d.calls {
		if c.conn != conn || c.finished {
			continue
		}
		if c.parts == 0 {
			d.finishLocked(c, ErrWorkerOffline)
		} else {
			d.finishLocked(c, ErrDiffTimeout)
		}
	}
}

func (d *Diffs) finish(c *diffCall, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.finishLocked(c, err)
}

func (d *Diffs) finishLocked(c *diffCall, err error) {
	if c.finished {
		return
	}
	c.finished, c.err = true, err
	if err != nil {
		c.data = nil
	}
	close(c.done)
}

func (d *Diffs) forget(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c, ok := d.calls[id]
	if !ok {
		return
	}
	delete(d.calls, id)
	d.used -= c.reserved
	if ab := d.accountBytes[c.accountID] - c.reserved; ab > 0 {
		d.accountBytes[c.accountID] = ab
	} else {
		delete(d.accountBytes, c.accountID)
	}
	c.reserved = 0
	c.data, c.last = nil, nil
	if d.inFlight[c.workerID]--; d.inFlight[c.workerID] <= 0 {
		delete(d.inFlight, c.workerID)
	}
	if d.byAccount[c.accountID]--; d.byAccount[c.accountID] <= 0 {
		delete(d.byAccount, c.accountID)
	}
}

// DiffFailure is ErrDiffFailed when the worker could still say which huge files
// the branch holds: git could not write the diff, so nothing is shown, and this
// is what may have cost it (D-068.4).
type DiffFailure struct {
	err               error
	Omitted           []execution.OmittedFile
	OmittedIncomplete bool
}

func (f *DiffFailure) Error() string { return f.err.Error() }
func (f *DiffFailure) Unwrap() error { return f.err }

// omittedOf is a worker's omitted list, bounded and cleaned here too: a worker
// sends at most 16 entries with clean paths, but this is where its word enters
// the store and the API, and jsonb refuses a NUL.
func omittedOf(s *executionv1.DiffSummary) []execution.OmittedFile {
	var out []execution.OmittedFile
	for _, o := range s.GetOmitted() {
		if len(out) == maxOmittedFiles {
			break
		}
		out = append(out, execution.OmittedFile{
			Path: omittedPath(o.GetPath()), Bytes: int64(min(o.GetBytes(), 1<<62)), Added: o.GetAdded(), Modified: o.GetModified(),
		})
	}
	return out
}

// omittedPath makes a worker's path safe to store and show: control characters
// and bidirectional controls become U+FFFD, and it is cut at 1024 bytes on a
// rune boundary.
func omittedPath(p string) string {
	p = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return utf8.RuneError
		}
		return r
	}, strings.ToValidUTF8(p, string(utf8.RuneError)))
	if len(p) > 1024 {
		p = strings.ToValidUTF8(p[:1024], "")
	}
	return p
}

// maxOmittedFiles is the most omitted files kept from a worker: the store
// refuses more, and a worker sends at most 16.
const maxOmittedFiles = 32

// diffWorkerError turns the worker's refusal into one of the errors above,
// with its detail, shortened and without control characters. summary is what
// came with it, if anything.
func diffWorkerError(e *workerv1.DiffError, summary *executionv1.DiffSummary) error {
	var base error
	switch e.GetCode() {
	case workerv1.DiffError_CODE_UNKNOWN_EXECUTION, workerv1.DiffError_CODE_NO_BRANCH:
		base = ErrDiffGone
	case workerv1.DiffError_CODE_NOT_ENDED:
		base = ErrNoDiff
	case workerv1.DiffError_CODE_BUSY:
		base = ErrDiffBusy
	default:
		base = ErrDiffFailed
	}
	detail := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, e.GetDetail())
	if r := []rune(detail); len(r) > 300 {
		detail = string(r[:300]) + "…"
	}
	err := base
	if detail != "" {
		err = fmt.Errorf("%w: %s", base, detail)
	}
	if errors.Is(base, ErrDiffFailed) && (len(summary.GetOmitted()) > 0 || summary.GetOmittedIncomplete()) {
		return &DiffFailure{err: err, Omitted: omittedOf(summary), OmittedIncomplete: summary.GetOmittedIncomplete()}
	}
	return err
}

// diffErrorCode names err for logs, without its detail, which may name
// paths.
func diffErrorCode(err error) string {
	for _, known := range []error{
		ErrWorkerOffline, ErrDiffNotSupported, ErrDiffBusy, ErrDiffGone, ErrNoDiff, ErrDiffTimeout, ErrDiffBadReply,
		ErrDiffFailed, context.Canceled, context.DeadlineExceeded,
	} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return "other"
}
