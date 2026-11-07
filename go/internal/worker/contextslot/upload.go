package contextslot

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
)

// maxNameTries is how many numbered names are tried before giving up.
const maxNameTries = 1000

// errAborted ends an upload the control plane gave up on. It has no reply.
var errAborted = errors.New("aborted")

// writer is what a part file is written through.
type writer interface {
	Write(p []byte) (int, error)
}

// upload is one file on its way in. Handle moves chunks to run through a
// channel the window keeps from filling, so the read loop never waits on the
// disk.
type upload struct {
	id     string
	conn   *conn
	ctx    context.Context
	cancel context.CancelCauseFunc
	events chan uploadEvent
	size   uint64

	// Under Service.mu.
	received uint32
	bytes    uint64
	acked    uint32
	commit   bool
}

// uploadEvent is a chunk's data, or a commit when commit is set.
type uploadEvent struct {
	data   []byte
	sha256 string
	commit bool
}

func newUpload(c *conn, id string, size uint64) *upload {
	ctx, cancel := context.WithCancelCause(c.ctx)
	return &upload{
		id: id, conn: c, ctx: ctx, cancel: cancel, size: size,
		events: make(chan uploadEvent, windowChunks+1),
	}
}

// takeChunk checks a chunk and queues it. Called under Service.mu. Any fault
// fails the upload: this is a protocol fault, not a slow disk.
func (u *upload) takeChunk(c *workerv1.ContextChunk) {
	data := c.GetData()
	fail := func(detail string) { u.cancel(failure(workerv1.ContextError_CODE_FAILED, detail)) }
	switch {
	case u.commit:
		fail("a chunk came after the commit")
	case len(data) > maxChunk:
		fail("a chunk was larger than a chunk may be")
	case c.GetIndex() != u.received:
		fail("a chunk was missing")
	case u.received-u.acked >= windowChunks:
		fail("more chunks came than the window allows")
	case u.bytes+uint64(len(data)) > u.size:
		fail("more bytes came than the upload declared")
	default:
		u.received++
		u.bytes += uint64(len(data))
		select {
		case u.events <- uploadEvent{data: data}:
		default:
			fail("more chunks came than the window allows")
		}
	}
}

// takeCommit queues the commit behind the chunks. Called under Service.mu.
func (u *upload) takeCommit(c *workerv1.ContextCommit) {
	if u.commit {
		return
	}
	u.commit = true
	select {
	case u.events <- uploadEvent{sha256: c.GetSha256(), commit: true}:
	default:
		u.cancel(failure(workerv1.ContextError_CODE_FAILED, "the commit found no room behind the chunks"))
	}
}

// run takes one upload from its begin to its end: a stored file, or no part
// file left behind.
func (s *Service) run(u *upload, b *workerv1.ContextBegin) {
	final := s.receive(u, b)
	u.cancel(nil)
	// Free before replying, so a next upload the reply prompts is not busy.
	s.mu.Lock()
	if s.upload == u {
		s.upload = nil
	}
	s.mu.Unlock()
	if final != nil {
		u.conn.deliver(u.conn.ctx, final)
	}
}

// receive returns the upload's last reply, if it has one.
func (s *Service) receive(u *upload, b *workerv1.ContextBegin) *workerv1.WorkerMessage {
	refused := func(err *slotError) *workerv1.WorkerMessage {
		s.logFailure(u.id, err)
		return errorReply(u.id, err)
	}
	p, serr := s.prepare(u.ctx, b)
	if serr != nil {
		if u.ctx.Err() != nil {
			return s.ended(u) // given up meanwhile
		}
		return refused(serr)
	}
	defer p.discard()
	if !u.conn.deliver(u.ctx, reply(u.id, &workerv1.ContextReply{Body: &workerv1.ContextReply_Ready{Ready: &workerv1.ContextReady{}}})) {
		return s.ended(u)
	}

	stall := time.NewTimer(s.stall)
	defer stall.Stop()
	for {
		select {
		case <-u.ctx.Done():
			return s.ended(u)
		case <-stall.C:
			return refused(failure(workerv1.ContextError_CODE_FAILED, "no chunk came for too long"))
		case e := <-u.events:
			if u.ctx.Err() != nil {
				return s.ended(u)
			}
			if e.commit {
				stored, serr := s.commit(p, e.sha256, u.size)
				if serr != nil {
					return refused(serr)
				}
				return reply(u.id, &workerv1.ContextReply{Body: &workerv1.ContextReply_Stored{Stored: stored}})
			}
			if serr := s.writeChunk(p, e.data); serr != nil {
				return refused(serr)
			}
			if !s.acknowledge(u) {
				return s.ended(u)
			}
			// After the work, so a slow write is not taken for a stall.
			stall.Reset(s.stall)
		}
	}
}

// ended says what an upload whose context ended replies: nothing for an abort
// or a connection that closed, its fault otherwise.
func (s *Service) ended(u *upload) *workerv1.WorkerMessage {
	var serr *slotError
	if errors.As(context.Cause(u.ctx), &serr) {
		s.logFailure(u.id, serr)
		return errorReply(u.id, serr)
	}
	return nil
}

func (s *Service) acknowledge(u *upload) bool {
	s.mu.Lock()
	u.acked++
	next := u.acked
	s.mu.Unlock()
	return u.conn.deliver(u.ctx, reply(u.id, &workerv1.ContextReply{Body: &workerv1.ContextReply_Ack{Ack: &workerv1.ContextAck{NextIndex: next}}}))
}

// part is a file being written into a slot under a name the worker made up.
type part struct {
	slot     *slot
	name     string // the cleaned name it will take
	partName string
	file     *os.File
	hash     hash.Hash
	written  uint64
}

// prepare runs a begin's checks, cheapest first, and creates the part file.
func (s *Service) prepare(ctx context.Context, b *workerv1.ContextBegin) (*part, *slotError) {
	name, ok, sensitive := cleanName(b.GetName())
	switch {
	case sensitive && !b.GetAllowSensitive():
		return nil, failure(workerv1.ContextError_CODE_SENSITIVE, "this file's name looks like it holds a secret")
	case !ok:
		return nil, failure(workerv1.ContextError_CODE_INVALID_NAME, "nothing of the file's name is left once cleaned")
	case b.GetSize() > MaxFileBytes:
		return nil, failure(workerv1.ContextError_CODE_TOO_LARGE, "the file is over the limit for one file")
	}
	project, serr := s.resolve(b.GetDirectory())
	if serr != nil {
		return nil, serr
	}
	if free, known := s.freeSpace(project); known && free < b.GetSize()+MinFreeBytes {
		return nil, failure(workerv1.ContextError_CODE_NO_SPACE, "the upload would leave the worker's disk too full")
	}
	l, serr := openSlot(project, true)
	if serr != nil {
		return nil, serr
	}
	if serr := l.checkRoom(b.GetSize()); serr != nil {
		l.close()
		return nil, serr
	}
	if err := ctx.Err(); err != nil {
		l.close()
		return nil, failure(workerv1.ContextError_CODE_FAILED, "the upload was given up")
	}
	// A name the worker makes up: the request id never becomes a file name.
	partName := partPrefix + rand.Text() + partSuffix
	f, err := l.dir.OpenFile(partName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		l.close()
		return nil, diskFailure(err)
	}
	return &part{slot: l, name: name, partName: partName, file: f, hash: sha256.New()}, nil
}

// discard closes what the part holds, and deletes the part file if it is
// still there.
func (p *part) discard() {
	if p.file != nil {
		_ = p.file.Close()
	}
	if p.partName != "" {
		_ = p.slot.dir.Remove(p.partName)
	}
	p.slot.close()
}

func (s *Service) writeChunk(p *part, data []byte) *slotError {
	if _, err := s.write(p.file, data); err != nil {
		return diskFailure(err)
	}
	_, _ = p.hash.Write(data) // a hash never fails
	p.written += uint64(len(data))
	return nil
}

// commit checks the bytes, makes them durable and gives them their name.
func (s *Service) commit(p *part, want string, size uint64) (*workerv1.ContextStored, *slotError) {
	got := hex.EncodeToString(p.hash.Sum(nil))
	switch {
	case p.written != size:
		return nil, failure(workerv1.ContextError_CODE_FAILED, "fewer bytes came than the upload declared")
	case got != want:
		return nil, failure(workerv1.ContextError_CODE_HASH_MISMATCH, "the bytes written are not the bytes sent")
	}
	if err := p.file.Sync(); err != nil {
		return nil, diskFailure(err)
	}
	// The name must still be the file the bytes went into, and the slot the
	// one the reply will name, or stored would describe something else.
	opened, oerr := p.file.Stat()
	named, nerr := p.slot.dir.Lstat(p.partName)
	if oerr != nil || nerr != nil || !named.Mode().IsRegular() || !os.SameFile(opened, named) {
		return nil, failure(workerv1.ContextError_CODE_FAILED, "the upload's file was changed while it was written")
	}
	if serr := p.slot.check(); serr != nil {
		return nil, serr
	}
	err := p.file.Close()
	p.file = nil
	if err != nil {
		return nil, diskFailure(err)
	}
	final, serr := p.link()
	if serr != nil {
		return nil, serr
	}
	return &workerv1.ContextStored{
		Path: filepath.Join(p.slot.project, SlotDir, final), Name: final, Size: size, Sha256: got,
	}, nil
}

// link gives the part file its final name. A link fails on a name already
// there, so a file is never overwritten, whatever appeared meanwhile: an
// agent may already have read the first spec.pdf, so this one is spec-2.pdf.
func (p *part) link() (string, *slotError) {
	for n := 1; n <= maxNameTries; n++ {
		final := numbered(p.name, n)
		err := p.slot.dir.Link(p.partName, final)
		switch {
		case err == nil:
			return final, nil
		case !errors.Is(err, fs.ErrExist):
			return "", linkFailure(err)
		}
	}
	return "", failure(workerv1.ContextError_CODE_SLOT_FULL, "too many files in the slot share this name")
}
