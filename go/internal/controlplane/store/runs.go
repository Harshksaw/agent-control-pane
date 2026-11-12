package store

import (
	"fmt"
	"maps"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
)

// Supervised runs (proposed in docs/architecture/state-model.md; tables in
// migration 00004).

// PendingApproval is an approval request still waiting for an answer,
// with the run it belongs to, for the owner's inbox across runs.
type PendingApproval struct {
	Request approval.Request
	RunID   string
	RunTask string
}

// Reporter is who sent a report about an execution: the worker, the
// connection it came on (its WorkerSession) and the worker process (the
// instance id from that connection's hello). The runs service fills it from
// the gateway's connection, never from the message itself.
//
// Every write a worker causes takes a Reporter, and the store refuses it,
// with an error wrapping execution.ErrReportRefused, unless the session is
// the worker's open one and the execution's one-writer rule allows the
// instance (execution.Execution.CheckSender, CheckEventSender).
type Reporter struct {
	WorkerID   string
	SessionID  string
	InstanceID string
}

// ExecutionEvent is one event a worker reported about an execution,
// numbered by the worker.
type ExecutionEvent struct {
	Seq uint64
	// Gap is set for a gap event (type events.ExecutionEventsDropped), whose
	// Seq is the first seq it covers.
	Gap *execution.SeqRange
	// Event carries the type, schema version, time and payload. The store
	// sets its subject and SubjectSeq.
	Event events.Event
}

// EventIngest is what happened to a batch of reported events.
type EventIngest struct {
	// LastContiguousSeq is the execution's after the batch: what to
	// acknowledge.
	LastContiguousSeq uint64
	// Accepted lists the SubjectSeq of each stored event. A gap is stored
	// at its first seq past the previous LastContiguousSeq.
	Accepted []uint64
	// Ignored lists identical repeats, gaps wholly at or below
	// LastContiguousSeq, and seqs a stored gap already covers.
	Ignored []uint64
	// IntegrityErrors lists repeats whose content differs from what is
	// stored. They are counted on the execution; the stored event is kept.
	IntegrityErrors []uint64
	// Early lists seqs past LastContiguousSeq + 1. They are not stored; the
	// worker resends them after the ack.
	Early []uint64
}

// IngestExecutionEvents applies the event rules of design §3 to e, for the
// store implementations, which call it with e locked: stored looks up the
// event already stored at a seq, insert stores one. It returns e with its
// LastContiguousSeq, IntegrityErrors and ReceivedLate updated, for the
// caller to write.
func IngestExecutionEvents(
	e execution.Execution, evts []ExecutionEvent,
	stored func(seq uint64) (events.Event, bool, error),
	insert func(events.Event) error,
) (execution.Execution, EventIngest, error) {
	var res EventIngest
	last := e.LastContiguousSeq
	for _, ev := range evts {
		if (ev.Gap != nil) != (ev.Event.Type == events.ExecutionEventsDropped) {
			return e, res, fmt.Errorf("%w: seq %d: a gap must be of type %s, and only a gap", execution.ErrInvalidSeq, ev.Seq, events.ExecutionEventsDropped)
		}
		adm, applied, err := execution.Admit(last, ev.Seq, ev.Gap)
		if err != nil {
			return e, res, fmt.Errorf("execution %s: %w", e.ID, err)
		}
		switch adm {
		case execution.AdmitNext:
			row := ev.Event
			row.SubjectKind, row.SubjectID, row.SubjectSeq = events.SubjectExecution, e.ID, applied.From
			payload := maps.Clone(row.Payload)
			if ev.Gap != nil {
				if payload == nil {
					payload = map[string]any{}
				}
				// The range as stored: seqs already accepted keep their events.
				payload["covers_from"], payload["covers_to"] = applied.From, applied.To
			}
			if row.Payload, err = events.NormalizePayload(payload); err != nil {
				return e, res, fmt.Errorf("event %s: %w", row.ID, err)
			}
			if err := insert(row); err != nil {
				return e, res, err
			}
			res.Accepted = append(res.Accepted, applied.From)
			last = applied.To
		case execution.AdmitRepeat:
			prev, ok, err := stored(ev.Seq)
			switch {
			case err != nil:
				return e, res, err
			case !ok || events.SameContent(prev, ev.Event):
				// No row: the seq lies inside a stored gap.
				res.Ignored = append(res.Ignored, ev.Seq)
			default:
				res.IntegrityErrors = append(res.IntegrityErrors, ev.Seq)
			}
		case execution.AdmitIgnore:
			res.Ignored = append(res.Ignored, ev.Seq)
		case execution.AdmitEarly:
			res.Early = append(res.Early, ev.Seq)
		}
	}
	e.LastContiguousSeq = last
	e.IntegrityErrors += len(res.IntegrityErrors)
	if len(res.Accepted) > 0 {
		e = e.NoteLateReport()
	}
	res.LastContiguousSeq = last
	return e, res, nil
}
