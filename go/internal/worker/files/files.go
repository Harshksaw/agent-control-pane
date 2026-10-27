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
	"os"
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
	// It is the control plane's cap too (workerws), so the two cannot drift.
	MaxEntries = workerws.MaxFilesEntries
	// MaxPreviewBytes is the most bytes of a file that are sent.
	MaxPreviewBytes = 512 << 10
	// BinaryCheckBytes is how much of a file is searched for a NUL byte.
	BinaryCheckBytes = 8 << 10
	// MaxInFlight is how many file requests may run at once; more are
	// refused with CODE_BUSY. The slots belong to the service, not to a
	// connection. A request past its deadline keeps its slot until its
	// operation really returns, so at most this many can ever be stuck on a
	// hung file system; when every holder is past its deadline, requests
	// are refused with CODE_STUCK.
	MaxInFlight = 4
	// GitTimeout is the budget for all the git commands of one listing.
	GitTimeout = 3 * time.Second
	// RequestTimeout bounds one request, its sending included. It is shorter
	// than the control plane's 10 s, so the worker's "timed out" arrives
	// first.
	RequestTimeout = 8 * time.Second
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
	// RunsDir is where supervised runs keep their clones (RO_RUNS_DIR,
	// D-049); git never runs for a folder at or under it. Empty means
	// DefaultRunsDir.
	RunsDir string
	// Git is the git program; empty means "git" on PATH.
	Git string
	// PasswdFile and GroupFile are where accounts are read from, once, to
	// decide whether the worker's primary group is private (D-050). Empty
	// means /etc/passwd and /etc/group. For tests.
	PasswdFile, GroupFile string
	// The limits below use the package's constants when zero.
	MaxEntries      int
	MaxPreviewBytes int
	MaxInFlight     int
	GitTimeout      time.Duration
	RequestTimeout  time.Duration
}

// DefaultRunsDir is RO_RUNS_DIR's default (D-049).
const DefaultRunsDir = "/var/lib/remote-orchestrator/runs"

// Service answers file requests. It implements connection.Hooks, following
// one connection at a time. Each request runs on its own goroutine, at most
// MaxInFlight at once, and is answered by its deadline unless its
// connection ends first.
type Service struct {
	cfg Config
	log *slog.Logger
	// readHook, if set, runs before a file is opened. For tests that need a
	// read to block.
	readHook func()
	// openHook, if set, runs just before a resolved file or folder is
	// opened. For tests that swap something in after resolving.
	openHook func(path string)
	// resolvedHook, if set, runs just after a path is resolved, before
	// anything looks at it. For tests that swap something in there.
	resolvedHook func(path string)
	// meta lstats a path for the repository checks; a test replaces it,
	// since it cannot give a file to another user.
	meta func(path string) (fileMeta, error)
	// group is the worker's private group, or -1 when its primary group is
	// shared or could not be decided (D-050). Decided once, in New.
	group int

	// ctx ends with Close; each connection's context derives from it.
	ctx    context.Context
	cancel context.CancelFunc
	work   sync.WaitGroup

	mu     sync.Mutex
	conn   *conn // the current connection; nil while offline
	closed bool
	// slots holds the start time of each request holding a slot, from this
	// connection or an earlier one: an operation stuck on a hung file system
	// holds its slot across a reconnect. A holder is past its deadline once
	// the time is after its start plus RequestTimeout.
	slots  map[uint64]time.Time
	nextID uint64
}

// conn is one connection's share of the service.
type conn struct {
	ctx    context.Context
	cancel context.CancelFunc
	send   func(*workerv1.WorkerMessage) bool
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
	if cfg.RunsDir == "" {
		cfg.RunsDir = DefaultRunsDir
	}
	if cfg.PasswdFile == "" {
		cfg.PasswdFile = passwdFile
	}
	if cfg.GroupFile == "" {
		cfg.GroupFile = groupFile
	}
	group := privateGroup(cfg.PasswdFile, cfg.GroupFile, os.Getuid(), os.Getgid())
	if group < 0 {
		log.Info("the worker's primary group is not private: group-writable repositories get no git badges")
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{cfg: cfg, log: log, meta: statMeta, group: group, ctx: ctx, cancel: cancel, slots: map[uint64]time.Time{}}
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
	case len(s.slots) >= s.cfg.MaxInFlight:
		allStuck := s.allStuckLocked(time.Now())
		s.mu.Unlock()
		s.refuseBusy(c, id, allStuck)
		return
	}
	start := time.Now()
	slot := s.nextID
	s.nextID++
	s.slots[slot] = start
	s.work.Add(1)
	s.mu.Unlock()
	go s.serve(c, req, slot, start.Add(s.cfg.RequestTimeout))
}

// allStuckLocked reports whether every slot's holder is past its deadline
// at now. The deadline is computed from the same start time the request's
// own deadline is, so once a request has been answered "timed out", its
// slot counts as stuck for every later request: CODE_STUCK never lags the
// time-out.
func (s *Service) allStuckLocked(now time.Time) bool {
	for _, start := range s.slots {
		if now.Before(start.Add(s.cfg.RequestTimeout)) {
			return false
		}
	}
	return true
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

func (s *Service) release(slot uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.slots, slot)
}

// held is how many slots are taken. For tests.
func (s *Service) held() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.slots)
}

// refuseBusy answers a request when every slot is taken: CODE_STUCK when
// every one is held by work past its deadline, which only its return or a
// worker restart frees, else CODE_BUSY. Handle must not block, so a full
// queue drops the refusal, and the call times out on the control plane.
func (s *Service) refuseBusy(c *conn, id string, allStuck bool) {
	code, detail := workerv1.FilesError_CODE_BUSY, "too many file requests are running on this worker"
	if allStuck {
		code, detail = workerv1.FilesError_CODE_STUCK, "every file request slot is held by an operation blocked in the file system"
	}
	s.log.Info("file request refused", slog.String("request_id", id), slog.String("code", code.String()))
	if !c.send(frames(id, failure(code, detail))[0]) {
		s.log.Warn("outbound queue full; file request refusal dropped", slog.String("request_id", id))
	}
}

// serve answers one request and sends its parts in order. It holds a slot
// until its final part is about to be queued, or, if the request ends
// first, until the work on it really returns.
func (s *Service) serve(c *conn, req *workerv1.FilesRequest, slot uint64, deadline time.Time) {
	defer s.work.Done()
	ctx, cancel := context.WithDeadline(c.ctx, deadline)
	defer cancel()
	free := sync.OnceFunc(func() { s.release(slot) })
	// handedOff is set when the slot's release is left to the goroutine
	// still working on the answer.
	handedOff := false
	defer func() {
		if !handedOff {
			free()
		}
	}()
	id := req.GetRequestId()
	log := s.log.With(slog.String("request_id", id))

	// The answer is worked out on its own goroutine: a read blocked in the
	// file system cannot be interrupted. At the deadline the request says
	// so, and its late answer is dropped; the slot stays taken until that
	// answer comes, so stuck reads cannot pile up beyond MaxInFlight.
	answered := make(chan result, 1)
	go func() { answered <- s.answer(ctx, log, req) }()
	var res result
	select {
	case res = <-answered:
	case <-ctx.Done():
		select {
		case <-answered:
		default:
			// The slot is freed when the work returns; until then
			// Handle counts it as stuck, from its start time.
			handedOff = true
			go func() { <-answered; free() }()
		}
		if c.ctx.Err() != nil {
			log.Info("file request dropped: the connection ended")
			return
		}
		s.timedOut(c, log, id)
		return
	}
	if res.err != nil {
		log.Info("file request refused", slog.String("code", res.err.GetCode().String()))
	}
	parts := frames(id, res)
	for i, p := range parts {
		if i == len(parts)-1 {
			// The slot is free before the final part is queued, so the
			// control plane, which counts the call done when that part
			// arrives, never finds the worker still busy with it.
			free()
		}
		// A part is never skipped: one that cannot be queued ends the reply.
		if !deliver(ctx, c, p) {
			if c.ctx.Err() != nil {
				log.Info("file request dropped while sending: the connection ended")
				return
			}
			// The deadline passed with the data queue still full. An error
			// is a final reply that discards the parts already sent, so the
			// call ends now rather than at the control plane's deadline.
			free()
			s.timedOut(c, log, id)
			return
		}
	}
	log.Debug("file request answered", slog.Int("parts", len(parts)))
}

// timedOut answers a request that passed its deadline. The queue is not
// waited for: if it is full, the call ends at the control plane's deadline.
func (s *Service) timedOut(c *conn, log *slog.Logger, id string) {
	code := workerv1.FilesError_CODE_FAILED
	log.Info("file request timed out", slog.String("code", code.String()))
	if !c.send(frames(id, failure(code, "timed out"))[0]) {
		log.Warn("outbound queue full; file request time-out not sent")
	}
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
