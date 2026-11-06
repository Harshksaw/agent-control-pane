// Package contextslot relays files the owner adds from the browser to a
// project's .ro-context/ folder on a worker, and removals from it (D-069, spec
// docs/superpowers/specs/2026-11-03-context-slot-design.md §4.4).
//
// It stores nothing. A file passes through in chunks and is never held whole,
// never written to the control plane's disk. File names and contents are never
// logged and never reach the ledger, which records only that a file was added
// or removed: logs carry request ids and error codes.
//
// The window keeps an upload from crowding out terminal input, which shares the
// connection's queue: at most 4 chunks of 32 KiB are unacknowledged.
package contextslot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/files"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

// Errors from Upload and Remove. A store.ErrNotFound means an unknown worker,
// or another account's. Each maps to one row of the spec's §4.4.
var (
	ErrWorkerOffline    = errors.New("the worker is not connected")
	ErrNotSupported     = errors.New("the worker does not support adding files; update it")
	ErrBusy             = errors.New("another upload is in progress; try again")
	ErrConfirmSensitive = errors.New("this file's name looks like it holds passwords or keys; confirm to add it")
	ErrSlotFull         = errors.New("this project's context folder is full")
	ErrLengthRequired   = errors.New("the request must say its size in Content-Length")
	ErrTooLarge         = errors.New("the file is over the limit of 50 MiB")
	// ErrInvalidPath is the file browser's: a directory is checked as its
	// paths are.
	ErrInvalidPath      = files.ErrInvalidPath
	ErrInvalidName      = errors.New("that name cannot be used")
	ErrOutsideRoot      = errors.New("the folder is outside the projects folder and the workspace, belongs to a run, or its context folder is not a real folder")
	ErrNotADirectory    = errors.New("that is not a folder")
	ErrPathNotFound     = errors.New("no such file or folder")
	ErrPermissionDenied = errors.New("the worker's user cannot write there")
	ErrNoSpace          = errors.New("the worker's disk is too full")
	ErrBadReply         = errors.New("the worker's answer was malformed")
	ErrWorkerFailed     = errors.New("the worker could not store the file")
	// ErrTimeout: no progress in time. After a commit the file may be stored:
	// the worker has every byte, and only its answer is missing.
	ErrTimeout = errors.New("the worker did not answer in time")
	// ErrIncomplete: the client stopped before all it declared arrived.
	ErrIncomplete = errors.New("the upload ended before all of the file arrived")
)

// mayBeStored is ErrTimeout's detail after a commit. A plain retry would make a
// second copy, spec-2.pdf.
const mayBeStored = "the file may have been stored: look at the folder before adding it again"

const (
	// MaxFileBytes is the most one upload may carry: a first guess, the same
	// as the worker's own cap (D-069).
	MaxFileBytes = 50 << 20
	// SlotDir is the slot's name in a project folder, for a stored file's
	// relative path.
	SlotDir = ".ro-context"

	// MaxUploads bounds uploads at once across all workers: with one chunk
	// being read and a window of them queued, about 1 MiB of memory in all.
	MaxUploads = 8
	// MaxUploadsPerAccount bounds one account's uploads, across its workers,
	// so another account always finds room, as a run diff's share does.
	MaxUploadsPerAccount = MaxUploads / 2
	// MaxRemovals bounds one worker's removals at once.
	MaxRemovals = 4

	// DefaultStall ends an upload with no progress for this long, in either
	// direction: the client's bytes, or the worker's replies.
	DefaultStall = 30 * time.Second
	// DefaultOverall ends an upload this long after it began. An answer the
	// worker owes for a commit may take one more DefaultStall, which is why
	// nginx's timeouts for this route are 11 minutes.
	DefaultOverall = 10 * time.Minute
	// DefaultQueueWait is how long a message refused by the connection's full
	// queue is retried. Terminal input is not retried; it is the upload that
	// gives way.
	DefaultQueueWait = 5 * time.Second

	queueRetry = 20 * time.Millisecond
	// slotDir is the slot's folder in a project (spec §4.1).
	slotDir       = ".ro-context"
	maxNameBytes  = 1 << 10
	maxStoredPath = 8 << 10
	recordTimeout = 5 * time.Second
	windowChunks  = workerws.ContextWindowChunks
	chunkBytes    = workerws.MaxContextChunkBytes
)

// Conns reaches workers' live connections: *gateway.Registry.
type Conns interface {
	ContextSlot(workerID string) (connected, supported bool)
	// SendConn queues msg and names the connection it went on.
	SendConn(workerID string, msg *workerv1.ControlPlaneMessage) (gateway.ConnID, error)
}

// OwnerCheck returns an error wrapping store.ErrNotFound unless the worker
// belongs to the account.
type OwnerCheck func(ctx context.Context, workerID, accountID string) error

// Recorder appends a ledger event about a worker with exactly this payload:
// workers.Service.RecordWorkerEvent.
type Recorder func(ctx context.Context, workerID string, typ events.Type, payload map[string]any) error

// Config tunes a Service. Zero fields take the defaults.
type Config struct {
	Stall     time.Duration
	Overall   time.Duration
	QueueWait time.Duration
}

// UploadRequest is one file on its way to a slot.
type UploadRequest struct {
	Directory string
	Name      string
	// AllowSensitive says the owner confirmed a sensitive name.
	AllowSensitive bool
	// Size is the body's declared size; negative when the request declared
	// none. A larger body is not read past it.
	Size int64
	// Body is read only once every check has passed and the worker is ready.
	Body io.Reader
	// SetReadDeadline bounds Body's reads, from any goroutine, and ends one
	// that is blocked: http.ResponseController.SetReadDeadline, since the
	// server sets no read timeout.
	SetReadDeadline func(time.Time) error
}

// Stored is a file the worker says it has stored.
type Stored struct {
	Path string
	Name string
	Size uint64
	// SHA256 is of the bytes the control plane sent, which the worker hashed
	// as it wrote them. Nothing read the file back.
	SHA256 string
}

// call is one upload or removal waiting for its worker's replies.
type call struct {
	workerID  string
	accountID string
	upload    bool
	conn      gateway.ConnID // the connection its first message went on; never 0 once sent

	ready     bool
	sent      uint32 // chunks sent
	acked     uint32 // every chunk below this is written
	committed bool
	stored    *workerv1.ContextStored
	// answered says the worker sent a final error: nothing is left to abort.
	answered bool

	err      error
	finished bool
	done     chan struct{}
	wake     chan struct{} // worth looking again: the worker made progress
}

// Service relays uploads and removals. It is the gateway's ContextHandler.
type Service struct {
	owner  OwnerCheck
	record Recorder
	conns  Conns
	cfg    Config
	log    *slog.Logger

	mu        sync.Mutex
	calls     map[string]*call    // request id -> call
	uploading map[string]struct{} // worker id -> has an upload
	byAccount map[string]int      // account id -> uploads
	uploads   int
	removing  map[string]int // worker id -> removals
}

// New returns a Service.
func New(owner OwnerCheck, record Recorder, conns Conns, cfg Config, log *slog.Logger) *Service {
	if cfg.Stall <= 0 {
		cfg.Stall = DefaultStall
	}
	if cfg.Overall <= 0 {
		cfg.Overall = DefaultOverall
	}
	if cfg.QueueWait <= 0 {
		cfg.QueueWait = DefaultQueueWait
	}
	return &Service{owner: owner, record: record, conns: conns, cfg: cfg, log: log, calls: map[string]*call{},
		uploading: map[string]struct{}{}, byAccount: map[string]int{}, removing: map[string]int{}}
}

// Stall is how long an upload may go without progress.
func (s *Service) Stall() time.Duration { return s.cfg.Stall }

// Overall is how long an upload may take, up to its commit.
func (s *Service) Overall() time.Duration { return s.cfg.Overall }

// Supported reports whether the worker's connection serves the context slot:
// nil while it is offline.
func (s *Service) Supported(workerID string) *bool {
	connected, supported := s.conns.ContextSlot(workerID)
	if !connected {
		return nil
	}
	return &supported
}

// Upload relays one file to the worker and waits for its answer. Everything
// that can refuse an upload refuses it before Body is read.
func (s *Service) Upload(ctx context.Context, accountID, workerID string, in UploadRequest) (Stored, error) {
	if err := s.admit(ctx, accountID, workerID); err != nil {
		return Stored{}, err
	}
	switch {
	case in.Size < 0:
		return Stored{}, ErrLengthRequired
	case in.Size > MaxFileBytes:
		return Stored{}, ErrTooLarge
	}
	if err := checkTarget(in.Directory, in.Name); err != nil {
		return Stored{}, err
	}
	id := ids.New(ids.ContextRequest)
	c := s.newCall(workerID, accountID, true)
	if err := s.claimUpload(id, c); err != nil {
		return Stored{}, err
	}
	defer s.forget(id)

	stored, err := s.relay(ctx, id, c, in)
	if err != nil {
		s.log.Info("context slot upload failed", slog.String("request_id", id), slog.String(logging.WorkerID, workerID), slog.String("error", errorCode(err)))
		return Stored{}, err
	}
	// The file is there whether or not this is recorded, so a refused record
	// must not tell the owner to add it again: that would make a second copy.
	s.recordEvent(ctx, id, workerID, events.ContextFileAdded, map[string]any{"bytes": in.Size, "sha256": stored.SHA256})
	return stored, nil
}

// Remove deletes one file from the slot. A removal is final once sent, like a
// commit: the worker may have done it, so a client going away does not stop the
// wait for its answer, or its ledger event.
func (s *Service) Remove(ctx context.Context, accountID, workerID, directory, name string) error {
	if err := s.admit(ctx, accountID, workerID); err != nil {
		return err
	}
	if err := checkTarget(directory, name); err != nil {
		return err
	}
	id := ids.New(ids.ContextRequest)
	c := s.newCall(workerID, accountID, false)
	if err := s.claimRemoval(id, c); err != nil {
		return err
	}
	defer s.forget(id)

	err := s.send(ctx, c, &workerv1.ContextRequest{RequestId: id, Kind: &workerv1.ContextRequest_Remove{
		Remove: &workerv1.ContextRemove{Directory: directory, Name: name},
	}}, nil)
	if err == nil {
		err = s.await(context.WithoutCancel(ctx), c, nil, func() bool { return false })
	}
	if err != nil {
		s.log.Info("context slot removal failed", slog.String("request_id", id), slog.String(logging.WorkerID, workerID), slog.String("error", errorCode(err)))
		return err
	}
	s.recordEvent(ctx, id, workerID, events.ContextFileRemoved, nil)
	return nil
}

// admit checks what every request needs: the account's worker, connected, with
// the feature.
func (s *Service) admit(ctx context.Context, accountID, workerID string) error {
	if accountID == "" {
		return fmt.Errorf("worker %s: no account: %w", workerID, store.ErrNotFound)
	}
	if err := s.owner(ctx, workerID, accountID); err != nil {
		return err
	}
	switch connected, supported := s.conns.ContextSlot(workerID); {
	case !connected:
		return ErrWorkerOffline
	case !supported:
		return ErrNotSupported
	}
	return nil
}

// checkTarget checks what is sent before it is sent: an oversized ContextBegin
// would exceed the frame limit and close the worker's connection, and a string
// that is not UTF-8 could not be encoded at all.
func checkTarget(directory, name string) error {
	if err := files.CheckPath(directory); err != nil {
		return err
	}
	if name == "" || len(name) > maxNameBytes || !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
		return fmt.Errorf("%w: it must be 1 KiB at most, and UTF-8 without control characters", ErrInvalidName)
	}
	return nil
}

func (s *Service) newCall(workerID, accountID string, upload bool) *call {
	return &call{workerID: workerID, accountID: accountID, upload: upload, done: make(chan struct{}), wake: make(chan struct{}, 1)}
}

func (s *Service) claimUpload(id string, c *call) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, busy := s.uploading[c.workerID]
	switch {
	case busy:
		return fmt.Errorf("%w: this worker is taking another file", ErrBusy)
	case s.uploads >= MaxUploads:
		return fmt.Errorf("%w: the control plane is relaying as many files as it allows", ErrBusy)
	case s.byAccount[c.accountID] >= MaxUploadsPerAccount:
		return fmt.Errorf("%w: this account is adding as many files as it may at once", ErrBusy)
	}
	s.uploading[c.workerID] = struct{}{}
	s.byAccount[c.accountID]++
	s.uploads++
	s.calls[id] = c
	return nil
}

func (s *Service) claimRemoval(id string, c *call) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.removing[c.workerID] >= MaxRemovals {
		return fmt.Errorf("%w: this worker is removing other files", ErrBusy)
	}
	s.removing[c.workerID]++
	s.calls[id] = c
	return nil
}

func (s *Service) forget(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.calls[id]
	if !ok {
		return
	}
	delete(s.calls, id)
	if !c.upload {
		if s.removing[c.workerID]--; s.removing[c.workerID] <= 0 {
			delete(s.removing, c.workerID)
		}
		return
	}
	delete(s.uploading, c.workerID)
	s.uploads--
	if s.byAccount[c.accountID]--; s.byAccount[c.accountID] <= 0 {
		delete(s.byAccount, c.accountID)
	}
}

// relay takes an upload from its begin to the worker's last answer.
func (s *Service) relay(ctx context.Context, id string, c *call, in UploadRequest) (_ Stored, err error) {
	defer func() {
		if err != nil {
			s.abort(id, c, err)
		}
	}()
	deadline := time.Now().Add(s.cfg.Overall)
	overall := time.NewTimer(s.cfg.Overall)
	defer overall.Stop()

	if err := s.send(ctx, c, &workerv1.ContextRequest{RequestId: id, Kind: &workerv1.ContextRequest_Begin{Begin: &workerv1.ContextBegin{
		Directory: in.Directory, Name: in.Name, Size: uint64(in.Size), AllowSensitive: in.AllowSensitive,
	}}}, nil); err != nil {
		return Stored{}, err
	}
	// The body stays unread until the worker has made its own checks: a slot
	// that is full or a name it wants confirmed is refused before any of it.
	if err := s.await(ctx, c, overall.C, func() bool { return c.ready }); err != nil {
		return Stored{}, err
	}
	sum, err := s.stream(ctx, id, c, in, overall.C, deadline)
	if err != nil {
		return Stored{}, err
	}
	// Every chunk written before the commit, so that everything that can still
	// fail short of the commit can still be aborted.
	if err := s.await(ctx, c, overall.C, func() bool { return c.acked == c.sent }); err != nil {
		return Stored{}, err
	}
	if err := s.send(ctx, c, &workerv1.ContextRequest{RequestId: id, Kind: &workerv1.ContextRequest_Commit{
		Commit: &workerv1.ContextCommit{Sha256: sum},
	}}, func() { c.committed = true }); err != nil {
		return Stored{}, err
	}
	// A commit is final: no abort follows it, even if the client has gone, and
	// this waits for stored so that the ledger event is written.
	if err := s.await(context.WithoutCancel(ctx), c, nil, func() bool { return false }); err != nil {
		if errors.Is(err, ErrTimeout) {
			return Stored{}, fmt.Errorf("%w: %s", ErrTimeout, mayBeStored)
		}
		return Stored{}, err
	}
	return checkStored(c.stored, uint64(in.Size), sum)
}

// stream reads the body into chunks and sends them, at most a window ahead of
// the worker, and returns the bytes' sha256. Reads block on the client, so
// anything that ends the upload meanwhile also ends the read in progress.
func (s *Service) stream(ctx context.Context, id string, c *call, in UploadRequest, overall <-chan time.Time, deadline time.Time) (string, error) {
	guard := &readGuard{set: in.SetReadDeadline}
	reading := make(chan struct{})
	watching := make(chan struct{})
	go func() {
		defer close(watching)
		select {
		case <-c.done:
		case <-ctx.Done():
		case <-reading:
			return
		}
		guard.stop(time.Now())
	}()
	finish := sync.OnceFunc(func() {
		close(reading)
		<-watching
	})
	defer finish()

	body := &boundedReader{r: in.Body, guard: guard, stall: s.cfg.Stall, deadline: deadline}
	hash := sha256.New()
	for rest := in.Size; rest > 0; {
		if err := s.await(ctx, c, overall, func() bool { return c.sent-c.acked < windowChunks }); err != nil {
			return "", err
		}
		// A new buffer each time: the queue holds the last one until it is
		// written.
		data := make([]byte, min(rest, chunkBytes))
		if _, err := io.ReadFull(body, data); err != nil {
			return "", s.readFailed(c, err)
		}
		_, _ = hash.Write(data) // a hash never fails
		rest -= int64(len(data))
		s.mu.Lock()
		index := c.sent
		s.mu.Unlock()
		if err := s.send(ctx, c, &workerv1.ContextRequest{RequestId: id, Kind: &workerv1.ContextRequest_Chunk{
			Chunk: &workerv1.ContextChunk{Index: index, Data: data},
		}}, func() { c.sent++ }); err != nil {
			return "", err
		}
	}
	finish()
	// Nothing is read from here on. A deadline left behind would end the
	// server's watch for the client going away, and with it the context.
	_ = in.SetReadDeadline(time.Time{})
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// readFailed ends an upload whose body could not be read, and says why: what
// ended the read when something else did, or what the read met.
func (s *Service) readFailed(c *call, err error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !c.finished {
		switch {
		case errors.Is(err, errNoDeadline):
			s.finishLocked(c, err)
		case errors.Is(err, os.ErrDeadlineExceeded):
			s.finishLocked(c, fmt.Errorf("%w: the upload made no progress", ErrTimeout))
		default:
			s.finishLocked(c, ErrIncomplete)
		}
	}
	return c.err
}

// abort tells the worker to drop what it has of an upload that failed, unless
// it has the last word already. Best effort: a full queue or a gone connection
// drops it, and the worker's own stall deletes the part file.
func (s *Service) abort(id string, c *call, err error) {
	s.mu.Lock()
	skip := c.conn == 0 || c.committed || c.answered || errors.Is(err, ErrWorkerOffline)
	s.mu.Unlock()
	if skip {
		return
	}
	_, _ = s.conns.SendConn(c.workerID, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_ContextRequest{
		ContextRequest: &workerv1.ContextRequest{RequestId: id, Kind: &workerv1.ContextRequest_Abort{Abort: &workerv1.ContextAbort{}}},
	}})
}

// send queues one message, retrying a full queue for a while, and calls sent
// under the lock once it went. Every send compares the connection with the
// call's: a change means the worker reconnected, its upload is gone with the
// old connection, and the new one ignores this request id.
func (s *Service) send(ctx context.Context, c *call, req *workerv1.ContextRequest, sent func()) error {
	msg := &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_ContextRequest{ContextRequest: req}}
	giveUp := time.NewTimer(s.cfg.QueueWait)
	defer giveUp.Stop()
	for {
		queueFull, err := s.trySend(c, msg, sent)
		if !queueFull {
			return err
		}
		select {
		case <-c.done:
		case <-ctx.Done():
			s.finish(c, ctx.Err())
		case <-giveUp.C:
			s.finish(c, fmt.Errorf("%w: the worker's connection is not keeping up", ErrBusy))
		case <-time.After(queueRetry):
		}
	}
}

// trySend makes one attempt. Under the lock, so no reply is matched before the
// call knows the connection it went on. SendConn never blocks.
func (s *Service) trySend(c *call, msg *workerv1.ControlPlaneMessage, sent func()) (queueFull bool, _ error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.finished {
		return false, c.err
	}
	conn, err := s.conns.SendConn(c.workerID, msg)
	switch {
	case errors.Is(err, gateway.ErrQueueFull):
		return true, nil
	case errors.Is(err, gateway.ErrWorkerOffline):
		s.finishLocked(c, ErrWorkerOffline)
	case errors.Is(err, gateway.ErrFeatureNotNegotiated):
		s.finishLocked(c, ErrNotSupported)
	case err != nil:
		s.finishLocked(c, err)
	case c.conn != 0 && conn != c.conn:
		s.finishLocked(c, fmt.Errorf("%w: it reconnected during the upload; add the file again", ErrWorkerOffline))
	default:
		c.conn = conn
		if sent != nil {
			sent()
		}
		return false, nil
	}
	return false, c.err
}

// await waits until ready says so or the call finishes, and returns the call's
// error. ready runs under the lock. The stall counts from the last progress
// the worker made; a nil overall never fires.
func (s *Service) await(ctx context.Context, c *call, overall <-chan time.Time, ready func() bool) error {
	stall := time.NewTimer(s.cfg.Stall)
	defer stall.Stop()
	for {
		s.mu.Lock()
		if c.finished {
			defer s.mu.Unlock()
			return c.err
		}
		if ready() {
			s.mu.Unlock()
			return nil
		}
		s.mu.Unlock()
		select {
		case <-c.done:
		case <-c.wake:
			stall.Reset(s.cfg.Stall)
		case <-stall.C:
			s.finish(c, fmt.Errorf("%w: no progress for %s", ErrTimeout, s.cfg.Stall))
		case <-overall:
			s.finish(c, fmt.Errorf("%w: the upload took longer than %s", ErrTimeout, s.cfg.Overall))
		case <-ctx.Done():
			s.finish(c, ctx.Err())
		}
	}
}

// FromWorker takes one reply that arrived on connection conn. Replies are
// matched by connection and request id: one for a call that is unknown,
// finished, or sent on another connection (or to another worker) is dropped.
func (s *Service) FromWorker(_ context.Context, conn gateway.ConnID, workerID string, reply *workerv1.ContextReply) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.calls[reply.GetRequestId()]
	if !ok || c.conn != conn || c.workerID != workerID || c.finished {
		s.log.Debug("dropping a context slot reply for no waiting request", slog.String("request_id", reply.GetRequestId()))
		return
	}
	switch b := reply.GetBody().(type) {
	case *workerv1.ContextReply_Error:
		c.answered = true
		s.finishLocked(c, workerError(b.Error))
	case *workerv1.ContextReply_Ready:
		if !c.upload || c.ready {
			s.finishLocked(c, fmt.Errorf("%w: ready when none was due", ErrBadReply))
			return
		}
		c.ready = true
		c.wakeLocked()
	case *workerv1.ContextReply_Ack:
		next := b.Ack.GetNextIndex()
		switch {
		case !c.upload || !c.ready || next > c.sent || next < c.acked:
			s.finishLocked(c, fmt.Errorf("%w: an acknowledgement of chunks not sent", ErrBadReply))
		case next > c.acked:
			c.acked = next
			c.wakeLocked()
		}
	case *workerv1.ContextReply_Stored:
		if !c.upload || !c.committed || b.Stored == nil {
			s.finishLocked(c, fmt.Errorf("%w: stored before the commit", ErrBadReply))
			return
		}
		c.stored = b.Stored
		s.finishLocked(c, nil)
	case *workerv1.ContextReply_Removed:
		if c.upload {
			s.finishLocked(c, fmt.Errorf("%w: removed when none was asked", ErrBadReply))
			return
		}
		s.finishLocked(c, nil)
	default:
		s.finishLocked(c, fmt.Errorf("%w: a reply with no body", ErrBadReply))
	}
}

// ConnGone fails the calls sent on a connection that ended. Before a commit the
// worker has dropped its part file. After one nobody can say: it may have
// stored the file before the connection went.
func (s *Service) ConnGone(_ context.Context, conn gateway.ConnID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.calls {
		if c.conn != conn || c.finished {
			continue
		}
		if c.committed {
			s.finishLocked(c, fmt.Errorf("%w: the connection ended", ErrTimeout))
		} else if !c.upload {
			// A removal is one message: it may have been carried out.
			s.finishLocked(c, fmt.Errorf("%w: the connection ended; the file may already be gone", ErrTimeout))
		} else {
			s.finishLocked(c, ErrWorkerOffline)
		}
	}
}

func (c *call) wakeLocked() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (s *Service) finish(c *call, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finishLocked(c, err)
}

// finishLocked ends c with err (nil: the worker's last answer came), once.
func (s *Service) finishLocked(c *call, err error) {
	if c.finished {
		return
	}
	c.finished, c.err = true, err
	close(c.done)
}

// recordEvent appends the ledger event, past any client going away. A failure
// is logged and goes no further: the worker has already done it.
func (s *Service) recordEvent(ctx context.Context, id, workerID string, typ events.Type, payload map[string]any) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	if err := s.record(rctx, workerID, typ, payload); err != nil {
		s.log.Error("record a context slot event", slog.String("request_id", id), slog.String(logging.WorkerID, workerID),
			slog.String("type", string(typ)), slog.Any("error", err))
	}
}

// storedName says whether name is one a worker's cleaning can give (spec §4.3):
// letters, digits, their marks, ".", "_", "-" and space, with no leading dot or
// space. The name goes into a terminal on a click, so nothing else gets through.
func storedName(name string) bool {
	if name == "" || len(name) > maxNameBytes || !utf8.ValidString(name) || name[0] == '.' || name[0] == ' ' {
		return false
	}
	return !strings.ContainsFunc(name, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) && r != '.' && r != '_' && r != '-' && r != ' '
	})
}

// storedPath says whether p is an absolute, clean path to name in a slot. The
// project's resolved folder is the worker's to know, so the rest is its word.
func storedPath(p, name string) bool {
	return len(p) <= maxStoredPath && path.IsAbs(p) && path.Clean(p) == p && utf8.ValidString(p) &&
		strings.HasSuffix(p, "/"+slotDir+"/"+name) && !strings.ContainsFunc(p, unicode.IsControl)
}

// checkStored checks the worker's stored against what was sent. The size and
// the hash must be what the control plane sent, so that the ledger's come from
// the control plane's own count, not from the worker's word. A name or path of
// a shape the worker never writes fails here.
func checkStored(st *workerv1.ContextStored, size uint64, sum string) (Stored, error) {
	name, p := st.GetName(), st.GetPath()
	switch {
	case st.GetSize() != size:
		return Stored{}, fmt.Errorf("%w: stored %d bytes of %d", ErrBadReply, st.GetSize(), size)
	case st.GetSha256() != sum:
		return Stored{}, fmt.Errorf("%w: stored with another checksum", ErrBadReply)
	case !storedName(name):
		return Stored{}, fmt.Errorf("%w: stored under a name that is not one", ErrBadReply)
	case !storedPath(p, name):
		return Stored{}, fmt.Errorf("%w: stored at a path that is not its name's", ErrBadReply)
	}
	return Stored{Path: p, Name: name, Size: size, SHA256: sum}, nil
}

// workerError turns a worker's refusal into one of the errors above, with its
// detail, which may name a file: relayed, never logged.
func workerError(e *workerv1.ContextError) error {
	var base error
	switch e.GetCode() {
	case workerv1.ContextError_CODE_NOT_FOUND:
		base = ErrPathNotFound
	case workerv1.ContextError_CODE_OUTSIDE_ROOT:
		base = ErrOutsideRoot
	case workerv1.ContextError_CODE_NOT_A_DIRECTORY:
		base = ErrNotADirectory
	case workerv1.ContextError_CODE_PERMISSION_DENIED:
		base = ErrPermissionDenied
	case workerv1.ContextError_CODE_SENSITIVE:
		base = ErrConfirmSensitive
	case workerv1.ContextError_CODE_INVALID_NAME:
		base = ErrInvalidName
	case workerv1.ContextError_CODE_TOO_LARGE:
		base = ErrTooLarge
	case workerv1.ContextError_CODE_SLOT_FULL:
		base = ErrSlotFull
	case workerv1.ContextError_CODE_NO_SPACE:
		base = ErrNoSpace
	case workerv1.ContextError_CODE_BUSY:
		base = ErrBusy
	default: // a hash mismatch, CODE_FAILED, or a code this control plane does not know
		base = ErrWorkerFailed
	}
	return files.WithDetail(base, e.GetDetail())
}

// errorCode names err for logs, without its detail, which may hold a name.
func errorCode(err error) string {
	for _, known := range []error{
		ErrWorkerOffline, ErrNotSupported, ErrBusy, ErrConfirmSensitive, ErrSlotFull, ErrTooLarge, ErrInvalidName,
		ErrOutsideRoot, ErrNotADirectory, ErrPathNotFound, ErrPermissionDenied, ErrNoSpace, ErrBadReply, ErrWorkerFailed,
		ErrTimeout, ErrIncomplete, errNoDeadline, context.Canceled, context.DeadlineExceeded,
	} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return "other"
}

// errNoDeadline: the body's reads cannot be bounded, so it is not read at all.
// The route's writer does not support deadlines: a bug, not a client's fault.
var errNoDeadline = errors.New("the request's reads cannot be given a deadline")

// readGuard sets the body's read deadline, until stop. Stop's deadline wins: a
// read about to start cannot push it back into the future.
type readGuard struct {
	mu      sync.Mutex
	stopped bool
	set     func(time.Time) error
}

func (g *readGuard) arm(at time.Time) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return os.ErrDeadlineExceeded
	}
	if err := g.set(at); err != nil {
		return fmt.Errorf("%w: %w", errNoDeadline, err)
	}
	return nil
}

func (g *readGuard) stop(at time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stopped = true
	_ = g.set(at)
}

// boundedReader gives each read its own deadline, so a client still sending
// makes progress, and one that stops does not hold its place past the stall.
type boundedReader struct {
	r        io.Reader
	guard    *readGuard
	stall    time.Duration
	deadline time.Time
}

func (b *boundedReader) Read(p []byte) (int, error) {
	at := time.Now().Add(b.stall)
	if at.After(b.deadline) {
		at = b.deadline
	}
	if err := b.guard.arm(at); err != nil {
		return 0, err
	}
	return b.r.Read(p)
}
