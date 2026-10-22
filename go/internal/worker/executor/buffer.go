package executor

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// BufferLimits bound one execution's unacknowledged events (failure model
// F9). The zero value means the defaults.
type BufferLimits struct {
	MaxEvents int
	MaxBytes  int
}

// Default buffer bounds (failure model F9).
const (
	DefaultMaxEvents = 10_000
	DefaultMaxBytes  = 8 << 20
)

func (l BufferLimits) withDefaults() BufferLimits {
	if l.MaxEvents <= 0 {
		l.MaxEvents = DefaultMaxEvents
	}
	if l.MaxBytes <= 0 {
		l.MaxBytes = DefaultMaxBytes
	}
	return l
}

const (
	eventsFile = "events.jsonl"
	ackedFile  = "acked"
	// trimEvery is how many acknowledged events may stay in the file
	// before it is rewritten without them.
	trimEvery = 256
)

// buffer is one execution's on-disk event buffer: an append-only JSON-lines
// file. Every event is fsynced before it is handed to the sender, so a seq
// that was ever sent is never reused, even after a power loss (design §3).
// The fsync is a group commit: append only writes, and after (what the
// sender reads) syncs first and returns only synced events. That keeps the
// ACP notification handler fast; a slow handler would let the SDK's
// notification queue overflow, which closes the connection. Acknowledged events are trimmed. When the bound is hit,
// the oldest runs of compactable events are folded into gap events that
// cover their seq range, until the buffer is back under three quarters of
// its bound.
type buffer struct {
	dir    string
	limits BufferLimits
	log    *slog.Logger
	now    func() time.Time

	mu      sync.Mutex
	f       *os.File
	events  []stored // unacknowledged, in seq order
	bytes   int
	acked   uint64
	next    uint64
	inFile  int    // acknowledged events still in the file
	synced  uint64 // last seq known to be on disk
	overLog bool
	// closed is set once the execution is released: nothing more is
	// buffered, sent or acknowledged, and the file is closed.
	closed bool
	// notify is signalled after every change; the sender pump waits on it.
	notify chan struct{}
}

type stored struct {
	ev   Event
	size int // bytes of its line, newline included
}

// openBuffer loads the buffer in dir, creating it if absent. Everything from
// the first line that is torn, unreadable or out of sequence on is cut off:
// only the tail written since the last fsync can be damaged by a crash, and
// that tail was never sent.
func openBuffer(dir string, limits BufferLimits, log *slog.Logger, now func() time.Time) (*buffer, error) {
	b := &buffer{dir: dir, limits: limits.withDefaults(), log: log, now: now, notify: make(chan struct{}, 1)}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	acked, err := readAcked(filepath.Join(dir, ackedFile))
	if err != nil {
		return nil, err
	}
	b.acked = acked
	path := filepath.Join(dir, eventsFile)
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	// The first line may start inside the acknowledged range (trimming is
	// lazy); after it, seqs must be contiguous.
	prev, first, off := uint64(0), true, 0
	for off < len(data) {
		n := bytes.IndexByte(data[off:], '\n')
		if n < 0 {
			break // torn: no newline yet
		}
		line := data[off : off+n]
		var ev Event
		if err := json.Unmarshal(line, &ev); err != nil {
			break
		}
		if (first && ev.Seq > acked+1) || (!first && ev.Seq != prev+1) {
			break
		}
		first, prev = false, ev.Last()
		off += n + 1
		if ev.Last() <= acked {
			b.inFile++
			continue
		}
		b.events = append(b.events, stored{ev: ev, size: n + 1})
		b.bytes += n + 1
	}
	if off < len(data) {
		log.Warn("cutting the unsynced tail of an event buffer", "dir", dir, "bytes", len(data)-off)
		if err := os.Truncate(path, int64(off)); err != nil {
			return nil, fmt.Errorf("cut event buffer tail: %w", err)
		}
	}
	b.next = max(acked, prev) + 1
	b.synced = b.next - 1
	if b.f, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600); err != nil {
		return nil, err
	}
	if err := syncDir(dir); err != nil {
		b.f.Close()
		return nil, err
	}
	return b, nil
}

func readAcked(path string) (uint64, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
}

// releasedBuffer stands in for the buffer of an execution released before
// this process started: nothing is open, and nothing is buffered.
func releasedBuffer(lastSeq uint64) *buffer {
	return &buffer{closed: true, acked: lastSeq, next: lastSeq + 1, synced: lastSeq, notify: make(chan struct{}, 1)}
}

// errBufferClosed is returned by append once the execution is released.
var errBufferClosed = errors.New("the execution's event buffer is released")

// append gives ev the next seq and writes it. It is not durable, and not
// visible to the sender, until the next sync. It returns the event as
// stored.
func (b *buffer) append(ev Event) (Event, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return Event{}, errBufferClosed
	}
	ev.Seq = b.next
	ev.Gap = nil
	if ev.Time.IsZero() {
		ev.Time = b.now().UTC()
	}
	line, err := json.Marshal(ev)
	if err != nil {
		return Event{}, err
	}
	line = append(line, '\n')
	if len(b.events)+1 > b.limits.MaxEvents || b.bytes+len(line) > b.limits.MaxBytes {
		if err := b.compactLocked(len(line)); err != nil {
			return Event{}, err
		}
	}
	if err := b.writeLocked(line); err != nil {
		return Event{}, err
	}
	b.events = append(b.events, stored{ev: ev, size: len(line)})
	b.bytes += len(line)
	b.next = ev.Seq + 1
	b.signal()
	return ev, nil
}

// writeLine writes one line to the buffer file. Tests replace it to
// simulate a short write.
var writeLine = func(f *os.File, line []byte) (int, error) { return f.Write(line) }

// writeLocked appends line. A failed write is cut off again: a partial
// line left in place would join the next line into one unreadable line,
// and loading would then cut every event after it, including ones already
// synced and sent, so their seqs would be reused.
func (b *buffer) writeLocked(line []byte) error {
	st, err := b.f.Stat()
	if err != nil {
		return fmt.Errorf("write event: %w", err)
	}
	if _, err := writeLine(b.f, line); err != nil {
		if terr := b.f.Truncate(st.Size()); terr != nil {
			return fmt.Errorf("write event: %w (and cutting the partial line failed: %w)", err, terr)
		}
		return fmt.Errorf("write event: %w", err)
	}
	return nil
}

func (b *buffer) signal() {
	select {
	case b.notify <- struct{}{}:
	default:
	}
}

// compactLocked folds the oldest runs of compactable events into gaps until
// the buffer, with an incoming line of the given size, is under three
// quarters of its bound. If nothing can be folded, the bound is exceeded
// rather than dropping an event that must not be lost.
func (b *buffer) compactLocked(incoming int) error {
	lowEvents := b.limits.MaxEvents * 3 / 4
	lowBytes := b.limits.MaxBytes * 3 / 4
	count, size := len(b.events), b.bytes
	over := func(c, s int) bool { return c+1 > lowEvents || s+incoming > lowBytes }

	out := make([]stored, 0, len(b.events))
	changed := false
	for i := 0; i < len(b.events); {
		if !over(count, size) || !b.events[i].ev.Kind.compactable() {
			out = append(out, b.events[i])
			i++
			continue
		}
		j, runBytes := i, 0
		for j < len(b.events) && b.events[j].ev.Kind.compactable() {
			runBytes += b.events[j].size
			j++
			if !over(count-(j-i)+1, size-runBytes+gapEstimate) {
				break
			}
		}
		if j-i < 2 {
			out = append(out, b.events[i])
			i++
			continue
		}
		gap, err := makeGap(b.events[i:j])
		if err != nil {
			return err
		}
		count = count - (j - i) + 1
		size = size - runBytes + gap.size
		out = append(out, gap)
		i = j
		changed = true
	}
	if !changed {
		if !b.overLog {
			b.log.Warn("event buffer is over its bound and holds nothing it may compact", "dir", b.dir, "events", len(b.events), "bytes", b.bytes)
			b.overLog = true
		}
		return nil
	}
	b.overLog = false
	b.events, b.bytes = out, size
	return b.rewriteLocked()
}

// gapEstimate is about the size of one gap line, for the compaction target.
const gapEstimate = 120

func makeGap(run []stored) (stored, error) {
	first, last := run[0].ev, run[len(run)-1].ev
	n := 0
	for _, s := range run {
		if s.ev.Gap != nil {
			n += s.ev.Gap.Events
		} else {
			n++
		}
	}
	ev := Event{Seq: first.Seq, Time: first.Time, Kind: KindGap, Gap: &Gap{Through: last.Last(), Events: n}}
	line, err := json.Marshal(ev)
	if err != nil {
		return stored{}, err
	}
	return stored{ev: ev, size: len(line) + 1}, nil
}

// rewriteLocked replaces the file with the unacknowledged events, durably.
func (b *buffer) rewriteLocked() error {
	path := filepath.Join(b.dir, eventsFile)
	var buf bytes.Buffer
	for _, s := range b.events {
		line, err := json.Marshal(s.ev)
		if err != nil {
			return err
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	if err := writeFileAtomic(path, buf.Bytes()); err != nil {
		return fmt.Errorf("rewrite event buffer: %w", err)
	}
	b.f.Close()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	b.f = f
	b.inFile = 0
	b.synced = b.next - 1
	return nil
}

// ack records that the control plane holds every seq up to lastContiguous,
// durably, and trims those events. It never moves backwards, and never past
// what was written. Once the buffer is released there is nothing left to
// trim, and an ack is ignored.
func (b *buffer) ack(lastContiguous uint64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	lastContiguous = min(lastContiguous, b.next-1)
	if lastContiguous <= b.acked {
		return nil
	}
	if err := writeFileAtomic(filepath.Join(b.dir, ackedFile), []byte(strconv.FormatUint(lastContiguous, 10)+"\n")); err != nil {
		return fmt.Errorf("record ack: %w", err)
	}
	b.acked = lastContiguous
	k := 0
	for k < len(b.events) && b.events[k].ev.Last() <= lastContiguous {
		b.bytes -= b.events[k].size
		k++
	}
	b.events = append([]stored(nil), b.events[k:]...)
	b.inFile += k
	if b.inFile >= trimEvery || (len(b.events) == 0 && b.inFile > 0) {
		return b.rewriteLocked()
	}
	return nil
}

// after fsyncs what was written, then returns the unacknowledged events
// that reach past seq, in order. A gap that starts at or before seq but
// covers more is included. Only synced events are ever returned. A
// released buffer holds none.
func (b *buffer) after(seq uint64) ([]Event, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, nil
	}
	if err := b.syncLocked(); err != nil {
		return nil, err
	}
	var out []Event
	for _, s := range b.events {
		if s.ev.Last() > seq {
			out = append(out, s.ev)
		}
	}
	return out, nil
}

func (b *buffer) syncLocked() error {
	if b.synced == b.next-1 {
		return nil
	}
	if err := b.f.Sync(); err != nil {
		return fmt.Errorf("fsync events: %w", err)
	}
	b.synced = b.next - 1
	return nil
}

// lastSeq is the last seq written.
func (b *buffer) lastSeq() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.next - 1
}

func (b *buffer) ackedSeq() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.acked
}

// close syncs and closes the file and forgets the buffered events. The
// file stays on disk. It is idempotent.
func (b *buffer) close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	b.closed = true
	err := errors.Join(b.syncLocked(), b.f.Close())
	b.f, b.events, b.bytes = nil, nil, 0
	return err
}

// writeFileAtomic writes data to path through a synced temporary file and a
// rename, then syncs the directory, so a crash leaves the old or the new
// content and never a mix.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	return syncDir(dir)
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
