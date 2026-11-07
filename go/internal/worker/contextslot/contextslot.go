// Package contextslot writes files the owner adds from the browser into a
// project's .ro-context/ folder, so any agent working there can read them
// (D-069, spec docs/superpowers/specs/2026-11-03-context-slot-design.md §4.3).
//
// This is the one place the browser can write to a worker, and it writes
// only there: the worker builds the path itself, cleans the name, never
// overwrites a file, and works through os.Root handles, so nothing here
// walks out of the project. The slot is no security boundary: the agent runs
// as the worker's user and may change or delete anything in it.
//
// Names and contents are never logged: logs carry request ids and codes.
package contextslot

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/projects"
)

// Caps, first guesses and not measured (D-069). The docs say so.
const (
	// MaxFileBytes is the largest file one upload may add.
	MaxFileBytes = 50 << 20
	// MaxSlotBytes is the most one slot may hold, the new file included.
	MaxSlotBytes = 200 << 20
	// MaxSlotFiles is the most files one slot may hold, the new one included.
	MaxSlotFiles = 100
	// MinFreeBytes is the disk an upload must leave free: agents share it.
	MinFreeBytes = 1 << 30
)

// SlotDir is the slot's name in a project folder.
const SlotDir = ".ro-context"

const (
	// stallTimeout ends an upload with no chunk for this long.
	stallTimeout = 60 * time.Second
	// partMaxAge is when a part file left by a killed worker is swept: past
	// any upload still running, since one runs at a time per worker and
	// sweeping happens only as one begins.
	partMaxAge = time.Hour
	// deliverFor is how long a reply waits for room on the control queue. A
	// lost reply stalls the upload, or reports a stored file as failed.
	deliverFor = 10 * time.Second
	deliverTry = 20 * time.Millisecond
	// maxRemoving bounds removals at once: the control plane's MaxRemovals,
	// so a removal it lets through is not refused here as busy.
	maxRemoving = 4
	// maxRequestID bounds the request id echoed back.
	maxRequestID = 128
)

// Config is what a Service needs.
type Config struct {
	// Roots decides which folders may have a slot.
	Roots projects.Roots
	// Forbidden are folders nothing here writes at or under, though they may
	// lie inside the roots: a supervised run's clone belongs to the run
	// (RO_RUNS_DIR, D-049), and an execution's worktree and the worker's state
	// are no project's.
	Forbidden []string
}

// Service answers ContextRequest. New makes one.
type Service struct {
	cfg Config
	log *slog.Logger

	// Replaced by tests.
	stall     time.Duration
	freeSpace func(path string) (uint64, bool)
	write     func(f writer, p []byte) (int, error)

	mu       sync.Mutex
	conn     *conn
	upload   *upload // one at a time per worker
	removing int
	wg       sync.WaitGroup
}

// conn is one connection's way back: a reply goes only on the connection its
// request came on, and its context ends with the connection.
type conn struct {
	ctx    context.Context
	cancel context.CancelFunc
	send   func(*workerv1.WorkerMessage) bool
}

// New returns a Service.
func New(cfg Config, log *slog.Logger) *Service {
	return &Service{
		cfg: cfg, log: log, stall: stallTimeout, freeSpace: freeBytes,
		write: func(f writer, p []byte) (int, error) { return f.Write(p) },
	}
}

// Connected follows a new connection. The connection hands it over only when
// both sides listed context_slot.
func (s *Service) Connected(_ []string, send func(*workerv1.WorkerMessage) bool) {
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != nil {
		s.conn.cancel()
	}
	s.conn = &conn{ctx: ctx, cancel: cancel, send: send}
}

// Disconnected ends what is in progress on the connection that ended: its
// upload's part file is deleted.
func (s *Service) Disconnected() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != nil {
		s.conn.cancel()
		s.conn = nil
	}
}

// Close ends what is in progress and waits for it. The worker is stopping.
func (s *Service) Close() error {
	s.Disconnected()
	s.wg.Wait()
	return nil
}

// Handle takes a ContextRequest. It never blocks: the read loop calls it, so
// disk work and replies happen on other goroutines. A chunk, commit or abort
// for a request id with no upload is ignored.
func (s *Service) Handle(msg *workerv1.ControlPlaneMessage) {
	req := msg.GetContextRequest()
	if req == nil {
		return
	}
	id := req.GetRequestId()
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.conn
	if c == nil {
		return
	}
	switch k := req.GetKind().(type) {
	case *workerv1.ContextRequest_Begin:
		s.beginLocked(c, id, k.Begin)
	case *workerv1.ContextRequest_Chunk:
		if u := s.activeLocked(c, id); u != nil {
			u.takeChunk(k.Chunk)
		}
	case *workerv1.ContextRequest_Commit:
		if u := s.activeLocked(c, id); u != nil {
			u.takeCommit(k.Commit)
		}
	case *workerv1.ContextRequest_Abort:
		if u := s.activeLocked(c, id); u != nil {
			u.cancel(errAborted)
		}
	case *workerv1.ContextRequest_Remove:
		s.removeLocked(c, id, k.Remove)
	}
}

func (s *Service) activeLocked(c *conn, id string) *upload {
	if u := s.upload; u != nil && u.conn == c && u.id == id {
		return u
	}
	return nil
}

func (s *Service) beginLocked(c *conn, id string, b *workerv1.ContextBegin) {
	if u := s.upload; u != nil {
		if u.conn == c && u.id == id {
			u.cancel(failure(workerv1.ContextError_CODE_FAILED, "this upload had already begun"))
			return
		}
		// One small reply: offered once, like any refusal.
		c.send(errorReply(id, failure(workerv1.ContextError_CODE_BUSY, "another upload to this worker is in progress")))
		return
	}
	u := newUpload(c, id, b.GetSize())
	s.upload = u
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.run(u, b)
	}()
}

func (s *Service) removeLocked(c *conn, id string, r *workerv1.ContextRemove) {
	if s.removing >= maxRemoving {
		c.send(errorReply(id, failure(workerv1.ContextError_CODE_BUSY, "the worker is removing other files")))
		return
	}
	s.removing++
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		answer := reply(id, &workerv1.ContextReply{Body: &workerv1.ContextReply_Removed{Removed: &workerv1.ContextRemoved{}}})
		if err := s.remove(r.GetDirectory(), r.GetName()); err != nil {
			s.logFailure(id, err)
			answer = errorReply(id, err)
		}
		// Free before replying, so a next removal the reply prompts is not busy.
		s.mu.Lock()
		s.removing--
		s.mu.Unlock()
		c.deliver(c.ctx, answer)
	}()
}

func (s *Service) logFailure(id string, err *slotError) {
	s.log.Info("context slot request failed", slog.String("request_id", cleanID(id)), slog.String("code", err.code.String()))
}

// deliver queues msg on the connection, waiting a while for room while ctx
// lasts, and reports whether it went. A live upload passes its own context,
// so an abort does not wait on a stuck queue while it holds the worker's one
// upload place.
func (c *conn) deliver(ctx context.Context, msg *workerv1.WorkerMessage) bool {
	deadline := time.After(deliverFor)
	for {
		if ctx.Err() != nil {
			return false
		}
		if c.send(msg) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-deadline:
			return false
		case <-time.After(deliverTry):
		}
	}
}

func reply(id string, r *workerv1.ContextReply) *workerv1.WorkerMessage {
	r.RequestId = cleanID(id)
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ContextReply{ContextReply: r}}
}

func errorReply(id string, err *slotError) *workerv1.WorkerMessage {
	return reply(id, &workerv1.ContextReply{Body: &workerv1.ContextReply_Error{
		Error: &workerv1.ContextError{Code: err.code, Detail: err.detail},
	}})
}

func cleanID(id string) string {
	id = strings.ToValidUTF8(id, string(utf8.RuneError))
	if len(id) <= maxRequestID {
		return id
	}
	id = id[:maxRequestID]
	for !utf8.ValidString(id) {
		id = id[:len(id)-1]
	}
	return id
}

// The window and the chunk limit are the protocol's.
const (
	windowChunks = workerws.ContextWindowChunks
	maxChunk     = workerws.MaxContextChunkBytes
)
