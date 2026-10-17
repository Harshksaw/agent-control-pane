package executor

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func openTest(t *testing.T, dir string, l BufferLimits) *buffer {
	t.Helper()
	b, err := openBuffer(dir, l, slog.New(slog.DiscardHandler), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.close() })
	return b
}

func mustAppend(t *testing.T, b *buffer, k Kind) Event {
	t.Helper()
	ev, err := b.append(Event{Kind: k, ToolCall: &ToolCall{ID: "c", Title: "a title long enough to weigh something"}})
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

func mustAfter(t *testing.T, b *buffer, seq uint64) []Event {
	t.Helper()
	evs, err := b.after(seq)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func checkContiguous(t *testing.T, evs []Event, from uint64) {
	t.Helper()
	next := from
	for _, e := range evs {
		if e.Seq > next || e.Last() < next {
			t.Fatalf("event %d..%d where %d was expected", e.Seq, e.Last(), next)
		}
		next = e.Last() + 1
	}
}

func TestBufferAckTrimsAndSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	b := openTest(t, dir, BufferLimits{})
	for i := 0; i < 5; i++ {
		mustAppend(t, b, KindToolCall)
	}
	if err := b.ack(3); err != nil {
		t.Fatal(err)
	}
	if got := mustAfter(t, b, 0); len(got) != 2 || got[0].Seq != 4 {
		t.Fatalf("after ack(3): %+v", got)
	}
	// An ack never moves backwards or past what was written.
	if err := b.ack(1); err != nil || b.ackedSeq() != 3 {
		t.Fatalf("ack went backwards: %d %v", b.ackedSeq(), err)
	}
	if err := b.ack(99); err != nil || b.ackedSeq() != 5 {
		t.Fatalf("ack past the end: %d %v", b.ackedSeq(), err)
	}
	_ = b.close()

	again := openTest(t, dir, BufferLimits{})
	if got := mustAfter(t, again, 0); len(got) != 0 {
		t.Fatalf("acked events came back: %+v", got)
	}
	// Seqs continue: none is ever reused.
	if ev := mustAppend(t, again, KindToolCall); ev.Seq != 6 {
		t.Fatalf("next seq after reopen = %d", ev.Seq)
	}
}

// Only the tail written since the last sync can be damaged by a crash; it
// was never handed to the sender, so it is cut and its seqs are reused.
func TestBufferCutsADamagedTail(t *testing.T) {
	dir := t.TempDir()
	b := openTest(t, dir, BufferLimits{})
	for i := 0; i < 3; i++ {
		mustAppend(t, b, KindToolCall)
	}
	mustAfter(t, b, 0) // sync: these three were sent
	_ = b.close()
	f, err := os.OpenFile(filepath.Join(dir, eventsFile), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"seq":4,"kind":"tool_call"}` + "\n" + `{"seq":5,"ki`)
	f.Close()

	again := openTest(t, dir, BufferLimits{})
	got := mustAfter(t, again, 0)
	if len(got) != 4 || got[3].Seq != 4 {
		t.Fatalf("after a torn line: %+v", got)
	}
	if ev := mustAppend(t, again, KindToolCall); ev.Seq != 5 {
		t.Fatalf("next seq = %d", ev.Seq)
	}
	// Garbage in the middle of the unsynced tail cuts everything after it.
	_ = again.close()
	f, _ = os.OpenFile(filepath.Join(dir, eventsFile), os.O_WRONLY|os.O_APPEND, 0)
	_, _ = f.WriteString("\x00\x00\x00\n" + `{"seq":6,"kind":"tool_call"}` + "\n")
	f.Close()
	third := openTest(t, dir, BufferLimits{})
	if got := mustAfter(t, third, 0); len(got) != 5 {
		t.Fatalf("after garbage: %d events", len(got))
	}
}

// A failed write leaves no partial line behind, so events written after
// it, and synced, survive a reopen with their seqs.
func TestBufferFailedWriteLeavesNoPartialLine(t *testing.T) {
	dir := t.TempDir()
	b := openTest(t, dir, BufferLimits{})
	mustAppend(t, b, KindToolCall)
	orig := writeLine
	writeLine = func(f *os.File, line []byte) (int, error) {
		n, _ := f.Write(line[:len(line)/2])
		return n, errors.New("disk full")
	}
	_, err := b.append(Event{Kind: KindToolCall, ToolCall: &ToolCall{ID: "c"}})
	writeLine = orig
	if err == nil {
		t.Fatal("append succeeded on a failed write")
	}
	mustAppend(t, b, KindToolCall)
	mustAppend(t, b, KindToolCall)
	sent := mustAfter(t, b, 0) // sync: these were sent
	_ = b.close()

	again := openTest(t, dir, BufferLimits{})
	got := mustAfter(t, again, 0)
	if len(got) != len(sent) || got[len(got)-1].Seq != sent[len(sent)-1].Seq {
		t.Fatalf("after reopen: %d events, want the %d sent", len(got), len(sent))
	}
	if ev := mustAppend(t, again, KindToolCall); ev.Seq != sent[len(sent)-1].Seq+1 {
		t.Fatalf("next seq = %d: a sent seq would be reused", ev.Seq)
	}
}

func TestBufferBoundFoldsToolProgressIntoGaps(t *testing.T) {
	dir := t.TempDir()
	b := openTest(t, dir, BufferLimits{MaxEvents: 20})
	mustAppend(t, b, KindStarted)
	for i := 0; i < 100; i++ {
		mustAppend(t, b, KindToolCall)
		if i == 50 {
			mustAppend(t, b, KindApprovalAsked)
		}
	}
	got := mustAfter(t, b, 0)
	if len(got) > 20 {
		t.Fatalf("buffer holds %d events over a bound of 20", len(got))
	}
	checkContiguous(t, got, 1)
	if got[0].Kind != KindStarted {
		t.Fatalf("first = %s", got[0].Kind)
	}
	gaps, kept, approvals := 0, 0, 0
	for _, e := range got {
		switch e.Kind {
		case KindGap:
			gaps++
			kept += e.Gap.Events
		case KindApprovalAsked:
			approvals++
			kept++
		default:
			kept++
		}
	}
	if gaps == 0 || approvals != 1 || kept != 102 {
		t.Fatalf("gaps=%d approvals=%d covered events=%d, want >0, 1, 102", gaps, approvals, kept)
	}
	if last := got[len(got)-1]; last.Last() != 102 {
		t.Fatalf("last seq %d", last.Last())
	}

	// The compacted buffer is what a restart sees.
	_ = b.close()
	again := openTest(t, dir, BufferLimits{MaxEvents: 20})
	reloaded := mustAfter(t, again, 0)
	if len(reloaded) != len(got) {
		t.Fatalf("reloaded %d events, had %d", len(reloaded), len(got))
	}
	// A gap that overlaps an ack is still handed out for the part past it.
	var gap Event
	for _, e := range reloaded {
		if e.Kind == KindGap {
			gap = e
			break
		}
	}
	if err := again.ack(gap.Seq); err != nil {
		t.Fatal(err)
	}
	if first := mustAfter(t, again, gap.Seq)[0]; first.Seq != gap.Seq || first.Kind != KindGap {
		t.Fatalf("after acking into a gap, first = %+v", first)
	}
}

// Events that may never be dropped are kept even past the bound.
func TestBufferNeverDropsWhatMustBeKept(t *testing.T) {
	b := openTest(t, t.TempDir(), BufferLimits{MaxEvents: 4})
	for i := 0; i < 10; i++ {
		mustAppend(t, b, KindApprovalAnswered)
	}
	got := mustAfter(t, b, 0)
	if len(got) != 10 {
		t.Fatalf("kept %d of 10", len(got))
	}
	checkContiguous(t, got, 1)
}

func TestBufferByteBound(t *testing.T) {
	b := openTest(t, t.TempDir(), BufferLimits{MaxBytes: 4 << 10})
	for i := 0; i < 500; i++ {
		mustAppend(t, b, KindToolCall)
	}
	if b.bytes > 4<<10 {
		t.Fatalf("buffer holds %d bytes over a bound of 4 KiB", b.bytes)
	}
	checkContiguous(t, mustAfter(t, b, 0), 1)
}
