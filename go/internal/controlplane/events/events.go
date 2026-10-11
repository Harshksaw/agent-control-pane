// Package events defines entries in the append-only project event ledger.
//
// The ledger complements current-state tables; it is not event sourcing.
// State is read from normal tables. Events exist for audit, provenance,
// debugging, timeline reconstruction and handoffs, and are always written in
// the same transaction as the state change they describe.
//
// Event types and payloads are specified in specs/event/v1.
package events

import (
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// Type names an event. Types are past-tense facts: "<subject>.<verb-ed>".
type Type string

// Event types in use. Keep in sync with specs/event/v1/README.md.
const (
	WorkerRegistered    Type = "worker.registered"
	WorkerSessionOpened Type = "worker.session_opened"
	WorkerSessionEnded  Type = "worker.session_ended"

	TerminalSessionStarted   Type = "terminal_session.started"
	TerminalSessionExited    Type = "terminal_session.exited"
	TerminalSessionInputSent Type = "terminal_session.input_sent" // payload: byte count only, never the bytes
)

// SubjectKind is the kind of entity an event is about.
type SubjectKind string

// Subject kinds.
const (
	SubjectWorker          SubjectKind = "worker"
	SubjectTerminalSession SubjectKind = "terminal_session"
)

// Event is one ledger entry.
type Event struct {
	ID            string
	Type          Type
	SchemaVersion int
	SubjectKind   SubjectKind
	SubjectID     string
	OccurredAt    time.Time
	Payload       map[string]any
}

// New builds an event with a fresh ID and schema version 1.
func New(t Type, kind SubjectKind, subjectID string, at time.Time, payload map[string]any) Event {
	if payload == nil {
		payload = map[string]any{}
	}
	return Event{
		ID:            ids.NewAt(ids.Event, at),
		Type:          t,
		SchemaVersion: 1,
		SubjectKind:   kind,
		SubjectID:     subjectID,
		OccurredAt:    at,
		Payload:       payload,
	}
}
