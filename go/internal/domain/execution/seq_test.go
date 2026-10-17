package execution

import (
	"errors"
	"testing"
)

func TestAdmit(t *testing.T) {
	gap := func(from, to uint64) *SeqRange { return &SeqRange{from, to} }
	cases := []struct {
		name    string
		last    uint64
		seq     uint64
		covers  *SeqRange
		want    Admission
		applied SeqRange
	}{
		{"first event", 0, 1, nil, AdmitNext, SeqRange{1, 1}},
		{"next event", 4, 5, nil, AdmitNext, SeqRange{5, 5}},
		{"repeat of the last", 4, 4, nil, AdmitRepeat, SeqRange{}},
		{"repeat of an old one", 4, 1, nil, AdmitRepeat, SeqRange{}},
		{"one ahead", 4, 6, nil, AdmitEarly, SeqRange{}},
		{"far ahead", 0, 100, nil, AdmitEarly, SeqRange{}},

		{"gap at the next seq", 4, 5, gap(5, 9), AdmitNext, SeqRange{5, 9}},
		{"one-seq gap", 4, 5, gap(5, 5), AdmitNext, SeqRange{5, 5}},
		// A lost ack: 5..7 were stored, then compacted into a gap over 3..9.
		{"gap overlapping stored events", 7, 3, gap(3, 9), AdmitNext, SeqRange{8, 9}},
		{"gap ending one past last", 7, 3, gap(3, 8), AdmitNext, SeqRange{8, 8}},
		{"gap ending at last", 7, 3, gap(3, 7), AdmitIgnore, SeqRange{}},
		{"gap wholly below last", 7, 2, gap(2, 4), AdmitIgnore, SeqRange{}},
		{"gap ahead", 4, 6, gap(6, 9), AdmitEarly, SeqRange{}},
	}
	for _, c := range cases {
		got, applied, err := Admit(c.last, c.seq, c.covers)
		if err != nil || got != c.want || applied != c.applied {
			t.Errorf("%s: got %v %v, %v; want %v %v", c.name, got, applied, err, c.want, c.applied)
		}
	}
}

func TestAdmitRejectsBadSeqs(t *testing.T) {
	cases := map[string]struct {
		seq    uint64
		covers *SeqRange
	}{
		"seq zero":             {0, nil},
		"gap at zero":          {0, &SeqRange{0, 3}},
		"gap not at its start": {4, &SeqRange{3, 9}},
		"gap ending first":     {9, &SeqRange{9, 3}},
	}
	for name, c := range cases {
		if _, _, err := Admit(2, c.seq, c.covers); !errors.Is(err, ErrInvalidSeq) {
			t.Errorf("%s: err = %v, want ErrInvalidSeq", name, err)
		}
	}
}

// TestAdmitReplayAfterLostAck walks the plan's scenario: events committed,
// the ack lost, the worker compacts into a gap over stored events, then
// reconnects and resends from what it last saw acknowledged.
func TestAdmitReplayAfterLostAck(t *testing.T) {
	type ev struct {
		seq    uint64
		covers *SeqRange
	}
	stored := map[uint64]bool{}
	var last uint64
	send := func(evs ...ev) {
		for _, e := range evs {
			adm, applied, err := Admit(last, e.seq, e.covers)
			if err != nil {
				t.Fatal(err)
			}
			if adm == AdmitNext {
				if stored[applied.From] {
					t.Fatalf("seq %d stored twice", applied.From)
				}
				stored[applied.From] = true
				last = applied.To
			}
		}
	}
	send(ev{1, nil}, ev{2, nil}, ev{3, nil}, ev{4, nil}, ev{5, nil}) // ack of 5 lost; the worker saw 2
	send(ev{3, &SeqRange{3, 7}}, ev{8, nil}, ev{9, nil})             // resent from 3 after compaction
	if last != 9 {
		t.Fatalf("replay stalled at %d", last)
	}
	for _, seq := range []uint64{1, 2, 3, 4, 5, 6, 8, 9} {
		if !stored[seq] {
			t.Errorf("seq %d not stored", seq)
		}
	}
	if stored[7] {
		t.Error("the gap was stored at 7, not at its first new seq 6")
	}
}
