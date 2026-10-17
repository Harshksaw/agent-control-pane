package execution

import "fmt"

// SeqRange is an inclusive range of event seqs. A gap event covers one.
type SeqRange struct{ From, To uint64 }

// Admission is what the control plane does with one reported event.
type Admission int

// Admissions.
const (
	// AdmitNext: store it. It takes the seqs Admit returns, and
	// last_contiguous_seq advances to the range's end.
	AdmitNext Admission = iota + 1
	// AdmitRepeat: its seq is at or below last_contiguous_seq. Compare it
	// with what is stored: identical content is ignored, different content
	// is an integrity error.
	AdmitRepeat
	// AdmitIgnore: a gap wholly at or below last_contiguous_seq, which is an
	// identical repeat.
	AdmitIgnore
	// AdmitEarly: past last_contiguous_seq + 1. Not stored; the worker
	// resends from the acknowledged seq.
	AdmitEarly
)

// Admit decides one event numbered seq, given last, the execution's
// last_contiguous_seq (design §3). covers is set for a gap event, whose seq
// is the first seq it covers.
//
// Only last + 1 is accepted. A gap may overlap events already stored, after
// a lost ack: those are kept, the gap takes only the seqs past last, and
// last advances to its end. Accepted content is never replaced.
func Admit(last, seq uint64, covers *SeqRange) (Admission, SeqRange, error) {
	if seq == 0 {
		return 0, SeqRange{}, fmt.Errorf("%w: seqs start at 1", ErrInvalidSeq)
	}
	if covers == nil {
		switch {
		case seq <= last:
			return AdmitRepeat, SeqRange{}, nil
		case seq == last+1:
			return AdmitNext, SeqRange{seq, seq}, nil
		}
		return AdmitEarly, SeqRange{}, nil
	}
	if covers.From != seq || covers.To < covers.From {
		return 0, SeqRange{}, fmt.Errorf("%w: gap %d covers [%d, %d]", ErrInvalidSeq, seq, covers.From, covers.To)
	}
	switch {
	case covers.To <= last:
		return AdmitIgnore, SeqRange{}, nil
	case covers.From <= last+1:
		return AdmitNext, SeqRange{last + 1, covers.To}, nil
	}
	return AdmitEarly, SeqRange{}, nil
}
