// Package files is the worker side of the read-only file browser (D-047,
// docs/superpowers/specs/2026-10-24-file-browser-design.md §4.2). It answers
// the control plane's FilesRequest frames with a folder's entries, git
// badges included, or the first bytes of a text file.
//
// Read-only: nothing here creates, writes, renames or deletes a file, and git
// runs with --no-optional-locks, so not even the index is refreshed. Every
// path is resolved and checked against the projects root and the workspace
// (projects.Roots.ResolvePath). The root guards against mistakes, not against
// the agent, which can read anything its user can (D-035).
//
// File names, listings, contents and error details are never logged: they
// are relayed only. Logs carry request ids and error codes. Nothing here
// reads terminal output; git's output is repository data from the git
// program.
package files

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/projects"
)

// Limits from the spec (§4.2). Config can lower them for tests.
const (
	// MaxEntries is the most entries one listing holds, cut after sorting.
	MaxEntries = 2000
	// MaxPreviewBytes is the most bytes of a file that are sent.
	MaxPreviewBytes = 512 << 10
	// BinaryCheckBytes is how much of a file is searched for a NUL byte.
	BinaryCheckBytes = 8 << 10
	// MaxInFlight is how many file requests may run at once per connection;
	// more are refused with CODE_BUSY.
	MaxInFlight = 4
	// GitTimeout bounds each git command.
	GitTimeout = 3 * time.Second
	// RepoCacheFor is how long a folder's repository root is remembered.
	RepoCacheFor = 60 * time.Second
	// RequestTimeout bounds one request, its sending included. The control
	// plane gives up on a call after 10 s too.
	RequestTimeout = 10 * time.Second
)

// maxRequestID bounds the request ids answered. The control plane's are a
// few dozen bytes; the first part repeats the id, so a huge one could not
// fit a frame.
const maxRequestID = 256

// sendRetry is the pause between attempts to queue a part while the data
// queue is full.
const sendRetry = 5 * time.Millisecond

// Config configures a Service.
type Config struct {
	// Roots decides which paths may be listed and read.
	Roots projects.Roots
	// Git is the git program; empty means "git" on PATH.
	Git string
	// The limits below use the package's constants when zero.
	MaxEntries      int
	MaxPreviewBytes int
	MaxInFlight     int
	GitTimeout      time.Duration
	RequestTimeout  time.Duration
	// Now is the clock for the repository cache; nil means time.Now.
	Now func() time.Time
}

// Service answers file requests. It implements connection.Hooks, following
// one connection at a time. Each request runs on its own goroutine, at most
// MaxInFlight per connection, and ends with its connection or at its
// deadline, whichever comes first.
type Service struct {
	cfg   Config
	log   *slog.Logger
	repos repoCache
	// readHook, if set, runs before a file is opened. For tests that need a
	// read to block.
	readHook func()

	// ctx ends with Close; each connection's context derives from it.
	ctx    context.Context
	cancel context.CancelFunc
	work   sync.WaitGroup

	mu     sync.Mutex
	conn   *conn // the current connection; nil while offline
	closed bool
}

// conn is one connection's share of the service.
type conn struct {
	ctx    context.Context
	cancel context.CancelFunc
	send   func(*workerv1.WorkerMessage) bool
	// inFlight counts this connection's requests holding a slot. Guarded by
	// Service.mu.
	inFlight int
}

// New returns a service, not yet following any connection.
func New(cfg Config, log *slog.Logger) *Service {
	if cfg.Git == "" {
		cfg.Git = "git"
	}
	if cfg.MaxEntries <= 0 {
		cfg.MaxEntries = MaxEntries
	}
	if cfg.MaxPreviewBytes <= 0 {
		cfg.MaxPreviewBytes = MaxPreviewBytes
	}
	if cfg.MaxInFlight <= 0 {
		cfg.MaxInFlight = MaxInFlight
	}
	if cfg.GitTimeout <= 0 {
		cfg.GitTimeout = GitTimeout
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = RequestTimeout
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{cfg: cfg, log: log, ctx: ctx, cancel: cancel}
}

// Connected implements connection.Hooks. The service serves a connection
// only when the control plane listed file_browser in its welcome; on any
// other it answers nothing, since FilesReply is not part of that protocol.
func (s *Service) Connected(features []string, send func(*workerv1.WorkerMessage) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropLocked()
	if s.closed || send == nil || !slices.Contains(features, workerws.FeatureFileBrowser) {
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.conn = &conn{ctx: ctx, cancel: cancel, send: send}
}

// Disconnected implements connection.Hooks. The connection's requests are
// dropped: their git commands are killed and nothing more is sent for them.
func (s *Service) Disconnected() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropLocked()
}

func (s *Service) dropLocked() {
	if s.conn != nil {
		s.conn.cancel()
		s.conn = nil
	}
}

// Handle implements connection.Hooks. It never blocks: a request runs on
// its own goroutine, and a refusal is queued without waiting.
func (s *Service) Handle(msg *workerv1.ControlPlaneMessage) {
	req := msg.GetFilesRequest()
	if req == nil {
		return
	}
	id := req.GetRequestId()
	s.mu.Lock()
	c := s.conn
	switch {
	case c == nil:
		s.mu.Unlock()
		return // not negotiated, or offline: the call ends on the control plane
	case id == "" || len(id) > maxRequestID:
		s.mu.Unlock()
		s.log.Warn("file request without a usable request id dropped", slog.Int("request_id_bytes", len(id)))
		return
	case c.inFlight >= s.cfg.MaxInFlight:
		s.mu.Unlock()
		s.refuseBusy(c, id)
		return
	}
	c.inFlight++
	s.work.Add(1)
	s.mu.Unlock()
	go s.serve(c, req)
}

// Close drops every request and waits until none is being answered. A read
// still blocked in the file system is not waited for; it ends on its own,
// and nothing is sent for it.
func (s *Service) Close() error {
	s.mu.Lock()
	s.closed = true
	s.dropLocked()
	s.mu.Unlock()
	s.cancel()
	s.work.Wait()
	return nil
}

func (s *Service) release(c *conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c.inFlight--
}

// refuseBusy answers a request over the limit. Handle must not block, so a
// full queue drops the refusal, and the call times out on the control plane.
func (s *Service) refuseBusy(c *conn, id string) {
	code := workerv1.FilesError_CODE_BUSY
	s.log.Info("file request refused", slog.String("request_id", id), slog.String("code", code.String()))
	if !c.send(frames(id, failure(code, "too many file requests are running on this worker"))[0]) {
		s.log.Warn("outbound queue full; file request refusal dropped", slog.String("request_id", id))
	}
}

// serve answers one request and sends its parts in order. It holds one of
// the connection's slots until the reply is queued or the request ends.
func (s *Service) serve(c *conn, req *workerv1.FilesRequest) {
	defer s.work.Done()
	ctx, cancel := context.WithTimeout(c.ctx, s.cfg.RequestTimeout)
	defer cancel()
	free := sync.OnceFunc(func() { s.release(c) })
	defer free()
	id := req.GetRequestId()
	log := s.log.With(slog.String("request_id", id))

	// The answer is worked out on its own goroutine: a read blocked in the
	// file system cannot be interrupted. At the deadline the request frees
	// its slot and says so; the late answer is dropped.
	answered := make(chan result, 1)
	go func() { answered <- s.answer(ctx, log, req) }()
	var res result
	select {
	case res = <-answered:
	case <-ctx.Done():
		free()
		if c.ctx.Err() != nil {
			log.Info("file request dropped: the connection ended")
			return
		}
		code := workerv1.FilesError_CODE_FAILED
		log.Info("file request timed out", slog.String("code", code.String()))
		if !c.send(frames(id, failure(code, "timed out"))[0]) {
			log.Warn("outbound queue full; file request time-out not sent")
		}
		return
	}
	if res.err != nil {
		log.Info("file request refused", slog.String("code", res.err.GetCode().String()))
	}
	parts := frames(id, res)
	for _, p := range parts {
		// A part is never skipped: one that cannot be queued ends the reply.
		if !deliver(ctx, c, p) {
			log.Info("file request abandoned: the connection ended or the request timed out while sending")
			return
		}
	}
	log.Debug("file request answered", slog.Int("parts", len(parts)))
}

// answer works out a request's result.
func (s *Service) answer(ctx context.Context, log *slog.Logger, req *workerv1.FilesRequest) result {
	switch k := req.GetKind().(type) {
	case *workerv1.FilesRequest_List:
		return s.list(ctx, log, k.List.GetPath())
	case *workerv1.FilesRequest_Read:
		return s.read(k.Read.GetPath(), k.Read.GetAllowSensitive())
	}
	return failure(workerv1.FilesError_CODE_FAILED, "this worker does not know this kind of file request")
}

// deliver queues msg on the connection's data queue, retrying while the
// queue is full, until the request ends: terminal output may fill the queue
// for a moment, and a preview should not fail for it.
func deliver(ctx context.Context, c *conn, msg *workerv1.WorkerMessage) bool {
	for {
		if ctx.Err() != nil {
			return false
		}
		if c.send(msg) {
			return true
		}
		t := time.NewTimer(sendRetry)
		select {
		case <-ctx.Done():
			t.Stop()
			return false
		case <-t.C:
		}
	}
}

// result is a request's answer before it is split into parts: exactly one
// field is set.
type result struct {
	listing *workerv1.DirectoryListing
	content *workerv1.FileContent
	err     *workerv1.FilesError
}

// failure is a result that refuses the request.
func failure(code workerv1.FilesError_Code, detail string) result {
	return result{err: &workerv1.FilesError{Code: code, Detail: detail}}
}
