// Package rundiff answers the control plane's DiffRequest for an ended
// execution (plan task A10, design §10): it computes the execution's
// canonical diff (git.Diff) in the worker's own repository and streams it
// back in DiffReply parts over the worker's connection.
//
// It follows the connections whose welcome lists managed_runs and
// run_diffs (connection.Config.Diffs). Its parts go on the connection's
// bulk queue, which the writer drains only when nothing else waits, so a
// diff never holds up a heartbeat or terminal output. When the queue is
// full a part waits for room: parts are never skipped, and a diff in
// progress ends with its connection.
//
// A diff is computed whole before its first part goes out: git's output
// is hashed to its end, so the last part carries the sha256 and size of
// the whole diff, while at most the asked cap is kept in memory and sent.
// At most MaxInFlight diffs are computed at once; another request is
// answered CODE_BUSY.
package rundiff

import (
	"bytes"
	"context"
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
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git"
)

// Target is what a diff is computed from: an execution's repository (the
// worker's own), its branch and its base commit, from its record.
type Target struct {
	Repo   string
	Branch string
	Base   string
	// Ended: the execution has ended, so its branch holds its work.
	Ended bool
}

// ErrUnknown is Lookup's error for an execution this worker has no record
// of.
var ErrUnknown = errors.New("unknown execution")

// Lookup finds an execution's Target.
type Lookup func(executionID string) (Target, error)

const (
	// MaxInFlight bounds the diffs computed at once.
	MaxInFlight = 2
	// Timeout bounds computing one diff and sending it: the control
	// plane waits as long (runs.DiffConfig.Timeout), so a diff it gave up
	// on stops soon after.
	Timeout = 2 * time.Minute
	// maxRequestID bounds the request id echoed back.
	maxRequestID = 128
	// maxDetail bounds an error's detail, in bytes.
	maxDetail = 1 << 10
	// partOverhead is room in a part for everything but its data: the
	// request id, the index, the flags and a summary without an omitted list
	// (two commit names, a branch, a sha256 and numbers), well under 1 KiB.
	// A summary too big for what is left of the last part goes in a part of
	// its own.
	partOverhead = 2 << 10
	// PartData is the most diff bytes in one part.
	PartData = workerws.MaxFilesPartBytes - partOverhead
	// recheck is how long a part the bulk queue refused waits for the
	// queue's room signal before it is offered again anyway.
	recheck = 100 * time.Millisecond
)

// Server answers DiffRequest. New makes one.
type Server struct {
	lookup Lookup
	log    *slog.Logger
	// timeout bounds one diff; Timeout unless a test sets it.
	timeout time.Duration

	mu     sync.Mutex
	send   func(*workerv1.WorkerMessage) bool
	room   <-chan struct{} // the current connection's bulk room signal; nil without one
	ctx    context.Context // the current connection's; cancelled when it ends
	cancel context.CancelFunc
	// running are the diffs in progress, by request id, with what stops
	// each: a DiffRequest with cancel set, or its connection ending.
	running map[string]context.CancelFunc
	wg      sync.WaitGroup
}

// New returns a Server that finds executions with lookup.
func New(lookup Lookup, log *slog.Logger) *Server {
	return &Server{lookup: lookup, log: log, timeout: Timeout, running: map[string]context.CancelFunc{}}
}

// BulkRoom takes the channel the connection signals on whenever its bulk
// queue may have room (connection.BulkHooks). It is called before
// Connected, for the same connection.
func (s *Server) BulkRoom(room <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.room = room
}

// Connected starts following a connection.
func (s *Server) Connected(_ []string, send func(*workerv1.WorkerMessage) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
	s.send = send
	s.ctx, s.cancel = context.WithCancel(context.Background())
}

// Disconnected ends the diffs in progress on the connection that ended.
func (s *Server) Disconnected() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
	s.send, s.room, s.ctx, s.cancel = nil, nil, nil, nil
}

// Wait waits until no diff is in progress. For tests and shutdown.
func (s *Server) Wait() { s.wg.Wait() }

// Handle takes a DiffRequest. It never blocks: the diff is computed and
// sent in its own goroutine.
func (s *Server) Handle(msg *workerv1.ControlPlaneMessage) {
	req := msg.GetDiffRequest()
	if req == nil {
		return
	}
	id := clean(req.GetRequestId(), maxRequestID)
	s.mu.Lock()
	if req.GetCancel() {
		// The control plane gave up on it: stop computing and sending.
		if stop, ok := s.running[id]; ok {
			stop()
		}
		s.mu.Unlock()
		return
	}
	send, room, connCtx := s.send, s.room, s.ctx
	if send == nil {
		s.mu.Unlock()
		return
	}
	if _, dup := s.running[id]; dup || len(s.running) >= MaxInFlight {
		s.mu.Unlock()
		// One small reply: offered once, like any refusal.
		send(errorReply(id, workerv1.DiffError_CODE_BUSY, "the worker is computing other diffs; try again shortly"))
		return
	}
	ctx, cancel := context.WithTimeout(connCtx, s.timeout)
	s.running[id] = cancel
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		defer func() {
			cancel()
			s.mu.Lock()
			delete(s.running, id)
			s.mu.Unlock()
		}()
		s.serve(ctx, send, room, id, req)
	}()
}

func (s *Server) serve(ctx context.Context, send func(*workerv1.WorkerMessage) bool, room <-chan struct{}, id string, req *workerv1.DiffRequest) {
	replies, code, err := s.compute(ctx, id, req)
	if err != nil {
		s.log.Info("diff request refused", slog.String("request_id", id), slog.String("execution_id", clean(req.GetExecutionId(), maxRequestID)),
			slog.String("code", code.String()))
		replies = []*workerv1.WorkerMessage{errorReply(id, code, err.Error())}
	}
	for _, r := range replies {
		if !offer(ctx, send, room, r) {
			s.log.Info("diff not sent: cancelled, its connection ended, or it timed out", slog.String("request_id", id))
			return
		}
	}
}

// offer queues msg, waiting while ctx lasts for the bulk queue's room
// signal when it is full, and offering again at least every recheck.
func offer(ctx context.Context, send func(*workerv1.WorkerMessage) bool, room <-chan struct{}, msg *workerv1.WorkerMessage) bool {
	var t *time.Timer
	defer func() {
		if t != nil {
			t.Stop()
		}
	}()
	for {
		// A diff cancelled before this send sends nothing more.
		if ctx.Err() != nil {
			return false
		}
		if send(msg) {
			return true
		}
		if t == nil {
			t = time.NewTimer(recheck)
		} else {
			t.Reset(recheck)
		}
		select {
		case <-ctx.Done():
			return false
		case <-room:
		case <-t.C:
		}
	}
}

// compute makes the replies for req, or says why not.
func (s *Server) compute(ctx context.Context, id string, req *workerv1.DiffRequest) ([]*workerv1.WorkerMessage, workerv1.DiffError_Code, error) {
	t, err := s.lookup(req.GetExecutionId())
	switch {
	case errors.Is(err, ErrUnknown):
		return nil, workerv1.DiffError_CODE_UNKNOWN_EXECUTION, errors.New("this worker has no record of the execution")
	case err != nil:
		return nil, workerv1.DiffError_CODE_FAILED, err
	case !t.Ended:
		return nil, workerv1.DiffError_CODE_NOT_ENDED, errors.New("the execution has not ended")
	case t.Branch == "" || t.Base == "":
		return nil, workerv1.DiffError_CODE_NO_BRANCH, errors.New("the execution has no branch: it ended before its workspace was made")
	}
	limit := int(min(req.GetMaxBytes(), workerws.MaxDiffBytes))
	if limit == 0 {
		limit = workerws.MaxDiffBytes
	}
	buf := &capped{max: limit}
	sum, err := git.Diff(ctx, t.Repo, t.Base, "refs/heads/"+t.Branch, buf)
	switch {
	case errors.Is(err, git.ErrNoBranch):
		return nil, workerv1.DiffError_CODE_NO_BRANCH, fmt.Errorf("the branch %s or its base is gone from the repository", t.Branch)
	case ctx.Err() != nil:
		return nil, workerv1.DiffError_CODE_FAILED, errors.New("computing the diff timed out")
	case err != nil:
		// The list outlives the patch: it is why a branch has no diff (D-068.4).
		s.log.Info("diff failed", slog.String("request_id", id), slog.String("execution_id", clean(req.GetExecutionId(), maxRequestID)))
		reply := errorReply(id, workerv1.DiffError_CODE_FAILED, err.Error())
		reply.GetDiffReply().Summary = &executionv1.DiffSummary{
			BaseCommit: sum.BaseCommit, HeadCommit: sum.HeadCommit, Branch: clean(t.Branch, maxRequestID),
			Omitted: omittedParts(sum.Omitted), OmittedIncomplete: sum.OmittedIncomplete,
		}
		return []*workerv1.WorkerMessage{reply}, 0, nil
	}
	data, truncated := buf.b.Bytes(), sum.Bytes > int64(limit)
	if truncated {
		data = data[:Cut(data)]
	}
	return Parts(id, data, &executionv1.DiffSummary{
		BaseCommit: sum.BaseCommit, HeadCommit: sum.HeadCommit, Branch: clean(t.Branch, maxRequestID),
		FilesChanged: uint32(min(sum.FilesChanged, 1<<31)), LinesAdded: uint64(max(sum.LinesAdded, 0)),
		LinesDeleted: uint64(max(sum.LinesDeleted, 0)), Bytes: uint64(max(sum.Bytes, 0)), Sha256: sum.SHA256,
		Omitted: omittedParts(sum.Omitted), OmittedIncomplete: sum.OmittedIncomplete,
	}, truncated), 0, nil
}

// omittedParts is the wire's omitted list of git's: the paths are cleaned
// the way protocol strings must be, and the worker only ever collected
// OmittedFiles entries, so there is nothing further to cap.
func omittedParts(fs []git.OmittedFile) []*executionv1.OmittedFile {
	kept := make([]*executionv1.OmittedFile, 0, len(fs))
	for _, f := range fs {
		kept = append(kept, &executionv1.OmittedFile{
			Path: clean(f.Path, 768), Bytes: uint64(max(f.Bytes, 0)), Added: f.Added, Modified: f.Modified,
		})
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}

// Cut is where a diff cut at the cap ends, given the bytes up to the cap,
// so that no hunk is broken and no file shows without its hunks: before
// the last hunk header ("@@ " starting a line) of the last file the bytes
// reach, if that file has a whole hunk before it, else before that file's
// header ("diff --git " starting a line), which is 0 when the first file
// alone is over the cap: nothing is sent then. A content line always
// starts with "+", "-", " " or "\", so neither header can be content.
func Cut(data []byte) int {
	file := bytes.LastIndex(data, []byte("\ndiff --git ")) + 1 // 0: the first file
	last := data[file:]
	first, lastHunk := bytes.Index(last, []byte("\n@@ ")), bytes.LastIndex(last, []byte("\n@@ "))
	if first >= 0 && lastHunk > first {
		return file + lastHunk + 1
	}
	return file
}

// Parts splits data into DiffReply parts of at most PartData bytes each;
// the last carries summary and truncated, in a part with no data if the two
// would not fit one part. No data is one last part.
func Parts(id string, data []byte, summary *executionv1.DiffSummary, truncated bool) []*workerv1.WorkerMessage {
	var out []*workerv1.WorkerMessage
	for part := uint32(0); ; part++ {
		n := min(len(data), PartData)
		r := &workerv1.DiffReply{RequestId: id, Part: part, Data: data[:n]}
		data = data[n:]
		if len(data) == 0 && (n == 0 || n+proto.Size(summary)+partOverhead <= workerws.MaxFilesPartBytes) {
			r.Last, r.Summary, r.Truncated = true, summary, truncated
		}
		out = append(out, wrap(r))
		if r.Last {
			return out
		}
	}
}

func wrap(r *workerv1.DiffReply) *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_DiffReply{DiffReply: r}}
}

func errorReply(id string, code workerv1.DiffError_Code, detail string) *workerv1.WorkerMessage {
	return wrap(&workerv1.DiffReply{RequestId: id, Last: true, Error: &workerv1.DiffError{Code: code, Detail: clean(detail, maxDetail)}})
}

// capped keeps the first max bytes written to it and drops the rest.
type capped struct {
	b   bytes.Buffer
	max int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.b.Len(); room > 0 {
		c.b.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// clean makes s valid UTF-8 without control characters, at most n bytes,
// as protobuf strings must be.
func clean(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return utf8.RuneError
		}
		return r
	}, strings.ToValidUTF8(s, string(utf8.RuneError)))
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
