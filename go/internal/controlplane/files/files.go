// Package files relays the workspace file browser's requests to workers and
// their answers back (D-047, docs/superpowers/specs/2026-10-24-file-browser-design.md).
//
// It stores nothing. A call lives in memory until the worker's last part
// arrives, its deadline passes, or the connection it was sent on ends. File names
// and contents are never logged: logs carry request ids and error codes.
package files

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

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

// Errors from List and Read. A store.ErrNotFound means an unknown worker, or
// another account's.
var (
	ErrWorkerOffline = errors.New("the worker is not connected")
	ErrNotSupported  = errors.New("the worker does not support the file browser; update it")
	ErrBusy          = errors.New("too many file requests to this worker at once; try again")
	// ErrStuck: all of the worker's file slots are held by reads blocked in
	// the file system (a hung network mount). Browsing returns when they end
	// or the worker restarts.
	ErrStuck            = errors.New("reading files on this worker is stuck: its reads are blocked in the file system; restart the worker if it does not recover")
	ErrInvalidPath      = errors.New("the path must be absolute or start with ~/, and be UTF-8 without control characters")
	ErrPathNotFound     = errors.New("no such file or folder")
	ErrOutsideRoot      = errors.New("the path is outside both the projects folder and the workspace")
	ErrNotADirectory    = errors.New("that is not a folder")
	ErrNotAFile         = errors.New("that is not a file")
	ErrInvalidName      = errors.New("the path leads to a name that is not valid UTF-8 or holds a control character, which cannot be shown")
	ErrPermissionDenied = errors.New("the worker's user cannot read that")
	ErrConfirmSensitive = errors.New("this file may hold passwords or keys; confirm to show it")
	ErrTimeout          = errors.New("the worker did not answer in time")
	ErrBadReply         = errors.New("the worker's answer was malformed or too large")
	ErrWorkerFailed     = errors.New("the worker could not answer")
)

const (
	// MaxInFlight bounds one worker's calls at once.
	MaxInFlight = 4
	// DefaultTimeout bounds a call, from sending it to its last part. The
	// worker answers CODE_FAILED "timed out" at its own 8 s deadline, so a
	// hung read reaches the owner as 502 worker_error before this 504. A
	// reply that arrives after the call ended is dropped.
	DefaultTimeout = 10 * time.Second
	// MaxListingBytes bounds one listing: the sum of its parts' proto.Size,
	// each whole FilesReply counted. 2,000 names of 255 bytes, each byte
	// turned into a 3-byte U+FFFD, are about 1.6 MiB.
	MaxListingBytes = 4 << 20
	// MaxEntries is the worker's cap on one listing's entries. An empty
	// entry is 2 bytes on the wire but about 100 in memory, so the byte cap
	// alone would let 2 million of them through.
	MaxEntries = workerws.MaxFilesEntries
	// MaxPreviewBytes is the worker's preview cap. More file bytes than this
	// is a bad reply.
	MaxPreviewBytes = 512 << 10
	// MaxReadBytes bounds a read's parts in all, each whole FilesReply
	// counted, so that parts with little data but long strings cannot pile
	// up. Besides the file bytes, a read's parts carry its path (at most
	// 4 KiB) once, its checksum once, and a request id and index each: far
	// less than one more part.
	MaxReadBytes = MaxPreviewBytes + workerws.MaxFilesPartBytes

	// MaxListingParts and MaxReadParts bound the parts of one answer, so that
	// endless small parts cannot hold memory either. The worker fills each
	// part before it starts the next, and an entry is under 1 KiB while file
	// bytes split anywhere, so every part but the first and the last carries
	// more than half of MaxFilesPartBytes of what the cap counts. An answer
	// within its cap therefore has at most cap / (MaxFilesPartBytes/2) + 2
	// parts: 172 for a listing, 23 for a read (a full preview arrives in 11,
	// whole FilesReply bytes: 49070, then 49074 nine times, then 34225).
	MaxListingParts = MaxListingBytes/(workerws.MaxFilesPartBytes/2) + 2
	MaxReadParts    = MaxPreviewBytes/(workerws.MaxFilesPartBytes/2) + 2

	maxPathBytes   = 4096
	maxDetailRunes = 300
)

// Conns reaches workers' live connections: *gateway.Registry.
type Conns interface {
	Files(workerID string) (connected, supported bool)
	// SendConn queues msg and names the connection it went on.
	SendConn(workerID string, msg *workerv1.ControlPlaneMessage) (gateway.ConnID, error)
}

// OwnerCheck returns an error wrapping store.ErrNotFound unless the worker
// belongs to the account.
type OwnerCheck func(ctx context.Context, workerID, accountID string) error

// Listing is one folder's entries.
type Listing struct {
	Path string
	Root string
	// Parent is the folder above Path; empty at the top.
	Parent    string
	Git       *GitInfo
	Entries   []Entry
	Truncated bool
}

// GitInfo is the repository holding a listed folder.
type GitInfo struct {
	RepoRoot string
	Branch   string
	Head     string
	Ahead    int32
	Behind   int32
	// HasUpstream says the branch tracks an upstream; without one, Ahead and
	// Behind are 0 and mean nothing.
	HasUpstream bool
	Unavailable bool
}

// Entry is one name in a folder.
type Entry struct {
	Name string
	// Kind is "directory", "file", "symlink" or "other".
	Kind string
	// Size is set for files only.
	Size     uint64
	Modified time.Time
	// Git is "modified", "added", "untracked", "renamed", "conflicted", or
	// empty when clean.
	Git           string
	Ignored       bool
	Sensitive     bool
	OutsideRoot   bool
	ChangedInside bool
	// InvalidName says Name is not the real name, which is not valid UTF-8 or
	// holds a control character: invalid sequences and control characters
	// became U+FFFD. Such an entry cannot be opened.
	InvalidName bool
}

// Content is the start of one file, up to the preview cap.
type Content struct {
	Path      string
	Size      uint64
	Binary    bool
	Truncated bool
	SHA256    string
	// Data is empty when Binary.
	Data []byte
}

type kind int

const (
	kindList kind = iota
	kindRead
)

// call is one request waiting for its worker's replies.
type call struct {
	workerID string
	conn     gateway.ConnID // the connection the request went on
	kind     kind
	parts    []*workerv1.FilesReply
	size     int // the parts' proto.Size, at least 1 each
	data     int // file bytes, for a read
	entries  int // a listing's entries so far
	err      error
	done     chan struct{}
	finished bool
}

// Service sends file requests to workers and joins their replies. It is the
// gateway's FilesHandler.
type Service struct {
	owner   OwnerCheck
	conns   Conns
	timeout time.Duration
	log     *slog.Logger

	mu       sync.Mutex
	calls    map[string]*call // request id -> call
	inFlight map[string]int   // worker id -> calls
}

// New returns a Service. A zero timeout means DefaultTimeout.
func New(owner OwnerCheck, conns Conns, timeout time.Duration, log *slog.Logger) *Service {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &Service{owner: owner, conns: conns, timeout: timeout, log: log, calls: map[string]*call{}, inFlight: map[string]int{}}
}

// List returns a folder's entries. An empty path is the projects root.
func (s *Service) List(ctx context.Context, accountID, workerID, path string) (Listing, error) {
	if path != "" {
		if err := CheckPath(path); err != nil {
			return Listing{}, err
		}
	}
	parts, err := s.do(ctx, accountID, workerID, kindList, &workerv1.FilesRequest{
		Kind: &workerv1.FilesRequest_List{List: &workerv1.ListDirectory{Path: path}},
	})
	if err != nil {
		return Listing{}, err
	}
	var out Listing
	for i, p := range parts {
		l := p.GetListing()
		if i == 0 {
			out.Path, out.Root, out.Parent = l.GetPath(), l.GetRoot(), l.GetParent()
			if g := l.GetGit(); g != nil {
				out.Git = &GitInfo{RepoRoot: g.GetRepoRoot(), Branch: g.GetBranch(), Head: g.GetHead(),
					Ahead: g.GetAhead(), Behind: g.GetBehind(), HasUpstream: g.GetHasUpstream(), Unavailable: g.GetUnavailable()}
			}
		}
		for _, e := range l.GetEntries() {
			out.Entries = append(out.Entries, toEntry(e))
		}
		out.Truncated = l.GetTruncated()
	}
	if out.Path == "" {
		return Listing{}, fmt.Errorf("%w: a listing without its folder", ErrBadReply)
	}
	return out, nil
}

// Read returns the start of a file. allowSensitive says the owner confirmed
// a name that often holds secrets.
func (s *Service) Read(ctx context.Context, accountID, workerID, path string, allowSensitive bool) (Content, error) {
	if err := CheckPath(path); err != nil {
		return Content{}, err
	}
	parts, err := s.do(ctx, accountID, workerID, kindRead, &workerv1.FilesRequest{
		Kind: &workerv1.FilesRequest_Read{Read: &workerv1.ReadFile{Path: path, AllowSensitive: allowSensitive}},
	})
	if err != nil {
		return Content{}, err
	}
	var out Content
	for i, p := range parts {
		c := p.GetContent()
		if i == 0 {
			out.Path, out.Size, out.Binary, out.Truncated = c.GetPath(), c.GetSize(), c.GetBinary(), c.GetTruncated()
		}
		out.Data = append(out.Data, c.GetData()...)
		out.SHA256 = c.GetSha256()
	}
	// sha256 is the lowercase hex SHA-256 of all bytes sent, checked for
	// every file: a binary file sends none, so its sum is that of no bytes.
	// Matching it exactly also checks its form.
	sum := sha256.Sum256(out.Data)
	switch {
	case out.Path == "":
		return Content{}, fmt.Errorf("%w: content without its file", ErrBadReply)
	case out.Binary && len(out.Data) > 0:
		return Content{}, fmt.Errorf("%w: data for a binary file", ErrBadReply)
	case out.SHA256 != hex.EncodeToString(sum[:]):
		return Content{}, fmt.Errorf("%w: the content does not match its checksum", ErrBadReply)
	}
	return out, nil
}

// do sends one request and waits for all its parts.
func (s *Service) do(ctx context.Context, accountID, workerID string, k kind, req *workerv1.FilesRequest) ([]*workerv1.FilesReply, error) {
	if accountID == "" {
		return nil, fmt.Errorf("worker %s: no account: %w", workerID, store.ErrNotFound)
	}
	if err := s.owner(ctx, workerID, accountID); err != nil {
		return nil, err
	}
	switch connected, supported := s.conns.Files(workerID); {
	case !connected:
		return nil, ErrWorkerOffline
	case !supported:
		return nil, ErrNotSupported
	}

	id := ids.New(ids.FilesRequest)
	c := &call{workerID: workerID, kind: k, done: make(chan struct{})}
	s.mu.Lock()
	if s.inFlight[workerID] >= MaxInFlight {
		s.mu.Unlock()
		return nil, ErrBusy
	}
	s.calls[id] = c
	s.inFlight[workerID]++
	req.RequestId = id
	// Sent under the lock, so no reply is matched before the call knows the
	// connection it went on. SendConn never blocks.
	conn, err := s.conns.SendConn(workerID, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_FilesRequest{FilesRequest: req}})
	c.conn = conn
	s.mu.Unlock()
	defer s.forget(id)
	if err != nil {
		switch {
		case errors.Is(err, gateway.ErrWorkerOffline):
			return nil, ErrWorkerOffline
		case errors.Is(err, gateway.ErrFeatureNotNegotiated):
			return nil, ErrNotSupported
		case errors.Is(err, gateway.ErrQueueFull):
			return nil, ErrBusy
		}
		return nil, err
	}

	timer := time.NewTimer(s.timeout)
	defer timer.Stop()
	select {
	case <-c.done:
	case <-timer.C:
		s.finish(c, ErrTimeout)
	case <-ctx.Done():
		s.finish(c, ctx.Err())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.err != nil {
		s.log.Debug("file request ended", slog.String("request_id", id), slog.String("error", errorCode(c.err)))
		return nil, c.err
	}
	return c.parts, nil
}

// FromWorker takes one reply that arrived on connection conn. Replies are
// matched by connection and request id: one for a call that is unknown,
// finished, or sent on another connection (or to another worker) is dropped
// and leaves the call waiting.
func (s *Service) FromWorker(_ context.Context, conn gateway.ConnID, workerID string, reply *workerv1.FilesReply) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.calls[reply.GetRequestId()]
	if !ok || c.conn != conn || c.workerID != workerID || c.finished {
		s.log.Debug("dropping a file reply for no waiting request", slog.String("request_id", reply.GetRequestId()))
		return
	}
	// An error is the worker's final answer at any index, last or not:
	// parts before it are discarded.
	if e := reply.GetError(); e != nil {
		s.finishLocked(c, workerError(e))
		return
	}
	// Parts count from 0 with no gap, so a part lost on the way fails the
	// call instead of shortening the answer.
	if want := uint32(len(c.parts)); reply.GetPart() != want {
		s.finishLocked(c, fmt.Errorf("%w: part %d where %d was next", ErrBadReply, reply.GetPart(), want))
		return
	}
	// Everything a call keeps is counted, whole replies and parts alike, so
	// a worker cannot hold memory with parts that carry little of what the
	// content caps count. Over a cap, the call fails and drops its parts.
	c.size += max(proto.Size(reply), 1)
	switch c.kind {
	case kindList:
		c.entries += len(reply.GetListing().GetEntries())
		switch {
		case reply.GetListing() == nil:
			s.finishLocked(c, fmt.Errorf("%w: expected a listing", ErrBadReply))
			return
		case len(c.parts) >= MaxListingParts:
			s.finishLocked(c, fmt.Errorf("%w: the listing has more than %d parts", ErrBadReply, MaxListingParts))
			return
		case c.entries > MaxEntries:
			s.finishLocked(c, fmt.Errorf("%w: the listing has more than %d entries", ErrBadReply, MaxEntries))
			return
		case c.size > MaxListingBytes:
			s.finishLocked(c, fmt.Errorf("%w: the listing is larger than %d bytes", ErrBadReply, MaxListingBytes))
			return
		}
	case kindRead:
		if reply.GetContent() == nil {
			s.finishLocked(c, fmt.Errorf("%w: expected file content", ErrBadReply))
			return
		}
		c.data += len(reply.GetContent().GetData())
		switch {
		case len(c.parts) >= MaxReadParts:
			s.finishLocked(c, fmt.Errorf("%w: the file has more than %d parts", ErrBadReply, MaxReadParts))
			return
		case c.data > MaxPreviewBytes:
			s.finishLocked(c, fmt.Errorf("%w: more than %d bytes of file", ErrBadReply, MaxPreviewBytes))
			return
		case c.size > MaxReadBytes:
			s.finishLocked(c, fmt.Errorf("%w: the file's parts are larger than %d bytes", ErrBadReply, MaxReadBytes))
			return
		}
	}
	c.parts = append(c.parts, reply)
	if reply.GetLast() {
		s.finishLocked(c, nil)
	}
}

// ConnGone fails the calls sent on a connection that ended: as offline when
// nothing had arrived, as timed out when the reply stopped part-way.
func (s *Service) ConnGone(_ context.Context, conn gateway.ConnID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.calls {
		if c.conn != conn || c.finished {
			continue
		}
		if len(c.parts) == 0 {
			s.finishLocked(c, ErrWorkerOffline)
		} else {
			s.finishLocked(c, ErrTimeout)
		}
	}
}

// Supported reports whether the worker's connection serves the file browser:
// nil while it is offline.
func (s *Service) Supported(workerID string) *bool {
	connected, supported := s.conns.Files(workerID)
	if !connected {
		return nil
	}
	return &supported
}

func (s *Service) finish(c *call, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finishLocked(c, err)
}

// finishLocked ends c with err (nil: all parts arrived), once.
func (s *Service) finishLocked(c *call, err error) {
	if c.finished {
		return
	}
	c.finished, c.err = true, err
	if err != nil {
		c.parts = nil
	}
	close(c.done)
}

func (s *Service) forget(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.calls[id]
	if !ok {
		return
	}
	delete(s.calls, id)
	if s.inFlight[c.workerID]--; s.inFlight[c.workerID] <= 0 {
		delete(s.inFlight, c.workerID)
	}
}

// CheckPath accepts an absolute path or one starting with "~/", valid UTF-8,
// without a control character: Unicode Cc (unicode.IsControl: C0, DEL and
// C1), the same test the worker uses. The worker resolves it and decides
// whether it may be read. A path that is not UTF-8
// (a raw %FF in the query) is refused here: the request's protobuf string
// could not carry it, and the failed frame would end the worker's connection.
func CheckPath(p string) error {
	if len(p) > maxPathBytes || !utf8.ValidString(p) || strings.ContainsFunc(p, unicode.IsControl) {
		return ErrInvalidPath
	}
	if !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "~/") {
		return ErrInvalidPath
	}
	return nil
}

// workerError turns a worker's refusal into one of the errors above, with the
// worker's detail, shortened and without control characters.
func workerError(e *workerv1.FilesError) error {
	var base error
	switch e.GetCode() {
	case workerv1.FilesError_CODE_NOT_FOUND:
		base = ErrPathNotFound
	case workerv1.FilesError_CODE_OUTSIDE_ROOT:
		base = ErrOutsideRoot
	case workerv1.FilesError_CODE_NOT_A_DIRECTORY:
		base = ErrNotADirectory
	case workerv1.FilesError_CODE_NOT_A_FILE:
		base = ErrNotAFile
	case workerv1.FilesError_CODE_PERMISSION_DENIED:
		base = ErrPermissionDenied
	case workerv1.FilesError_CODE_SENSITIVE:
		base = ErrConfirmSensitive
	case workerv1.FilesError_CODE_BUSY:
		base = ErrBusy
	case workerv1.FilesError_CODE_INVALID_NAME:
		base = ErrInvalidName
	case workerv1.FilesError_CODE_STUCK:
		base = ErrStuck
	default:
		base = ErrWorkerFailed
	}
	return WithDetail(base, e.GetDetail())
}

// WithDetail adds a worker's detail to base, shortened and without control
// characters. A detail may name a file: it is relayed, never logged.
func WithDetail(base error, detail string) error {
	detail = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, detail)
	if r := []rune(detail); len(r) > maxDetailRunes {
		detail = string(r[:maxDetailRunes]) + "…"
	}
	if detail == "" {
		return base
	}
	return fmt.Errorf("%w: %s", base, detail)
}

// errorCode names err for logs, without its detail, which may hold a path.
func errorCode(err error) string {
	for _, known := range []error{
		ErrWorkerOffline, ErrNotSupported, ErrBusy, ErrStuck, ErrPathNotFound, ErrOutsideRoot, ErrNotADirectory,
		ErrNotAFile, ErrInvalidName, ErrPermissionDenied, ErrConfirmSensitive, ErrTimeout, ErrBadReply, ErrWorkerFailed,
		context.Canceled, context.DeadlineExceeded,
	} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return "other"
}

func toEntry(e *workerv1.DirectoryListing_Entry) Entry {
	out := Entry{
		Name: e.GetName(), Size: e.GetSize(), Ignored: e.GetIgnored(), Sensitive: e.GetSensitive(),
		OutsideRoot: e.GetOutsideRoot(), ChangedInside: e.GetChangedInside(), InvalidName: e.GetInvalidName(),
	}
	switch e.GetKind() {
	case workerv1.DirectoryListing_KIND_DIRECTORY:
		out.Kind = "directory"
	case workerv1.DirectoryListing_KIND_FILE:
		out.Kind = "file"
	case workerv1.DirectoryListing_KIND_SYMLINK:
		out.Kind = "symlink"
	default:
		out.Kind = "other"
	}
	if out.Kind != "file" {
		out.Size = 0
	}
	if ms := e.GetModifiedUnixMs(); ms > 0 {
		out.Modified = time.UnixMilli(ms).UTC()
	}
	switch e.GetGit() {
	case workerv1.DirectoryListing_GIT_STATE_MODIFIED:
		out.Git = "modified"
	case workerv1.DirectoryListing_GIT_STATE_ADDED:
		out.Git = "added"
	case workerv1.DirectoryListing_GIT_STATE_UNTRACKED:
		out.Git = "untracked"
	case workerv1.DirectoryListing_GIT_STATE_RENAMED:
		out.Git = "renamed"
	case workerv1.DirectoryListing_GIT_STATE_CONFLICTED:
		out.Git = "conflicted"
	}
	return out
}
