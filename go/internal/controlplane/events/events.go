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
	"encoding/json"
	"fmt"
	"reflect"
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
	TerminalSessionRenamed   Type = "terminal_session.renamed"    // payload: account_id, length (0 = cleared); never the title (D-078)
	// Parallel terminals (D-035). Who started, changed or ended an agent,
	// and where; the worker's refusals.
	// A request the Home agent made (D-046) adds requested_by "home" and
	// home_session_id; a start of the Home slot adds role "home"; an end the
	// Home agent asked for adds its reason, which the owner reads.
	TerminalSessionStartRequested Type = "terminal_session.start_requested" // subject: the worker; payload: account_id, request_id, agent_type, directory, tmux_name, replaces_session_id
	TerminalSessionEndRequested   Type = "terminal_session.end_requested"   // payload: account_id, request_id
	TerminalSessionCommandRefused Type = "terminal_session.command_refused" // subject: the worker; payload: request_id, reason
	// The owner's answer to the Home agent's end request (D-046).
	TerminalSessionEndConfirmed Type = "terminal_session.end_confirmed" // payload: account_id, request_id
	TerminalSessionEndDeclined  Type = "terminal_session.end_declined"  // payload: account_id, request_id

	// Accounts (D-009). Payloads never carry a password, token or hash.
	AccountCreated        Type = "account.created"         // payload: via ("setup" or "admin")
	AccountLoginSucceeded Type = "account.login_succeeded" // payload: login_session_id
	AccountLoginFailed    Type = "account.login_failed"    // payload: reason only
	AccountPasswordReset  Type = "account.password_reset"  // payload: login_sessions_revoked
	LoginSessionRevoked   Type = "login_session.revoked"   // subject: the account; payload: login_session_id

	// Worker joining (D-009). Payloads never carry a code or secret.
	WorkerJoined            Type = "worker.joined"             // payload: account_id, join_code_id, worker_credential_id; was_removed if it was (D-060)
	WorkerCredentialRevoked Type = "worker.credential_revoked" // payload: account_id (the owner who revoked)
	WorkerRemoved           Type = "worker.removed"            // payload: account_id (the owner who removed it; D-060)
	// WorkerConnectApproved: a signed-in person approved a connect request
	// from a new machine (D-029). subject: the account; payload:
	// join_code_id, worker_id (the machine the code is bound to),
	// display_name, ip.
	WorkerConnectApproved Type = "worker.connect_approved"

	// The owner's name and icon for a worker (D-032). payload: account_id,
	// and name or icon, empty when cleared.
	WorkerRenamed     Type = "worker.renamed"
	WorkerIconChanged Type = "worker.icon_changed"

	// The owner's tags and notes for a worker (D-034). payload: account_id,
	// and tags (the whole set, empty when cleared) or the notes' length in
	// characters (0 when cleared); the notes' text is never recorded.
	WorkerTagsChanged  Type = "worker.tags_changed"
	WorkerNotesChanged Type = "worker.notes_changed"

	// The owner asked a worker, from the dashboard, to look for an update
	// (checked) or to install one (requested) (D-056). payload: account_id,
	// request_id. Never a binary, a URL or the worker's reply.
	WorkerUpdateChecked   Type = "worker.update_checked"
	WorkerUpdateRequested Type = "worker.update_requested"

	// Worker controls from the dashboard (D-057). auto_update_requested and
	// restart_requested are recorded when the owner asks, before the worker
	// answers; payload: account_id, request_id, and requested (the setting
	// asked for) for auto_update_requested. auto_update_changed is recorded
	// once the worker has answered the switch, and says what is so, not what
	// was asked: payload account_id, request_id, enabled (the worker's
	// setting afterwards), requested, and locked (RO_AUTO_UPDATE=off held
	// it). With no answer it is not recorded. end_all_requested's payload is
	// account_id, ended and skipped (counts); each session it ends also
	// records its own terminal_session.end_requested.
	WorkerAutoUpdateRequested Type = "worker.auto_update_requested"
	WorkerAutoUpdateChanged   Type = "worker.auto_update_changed"
	WorkerRestartRequested    Type = "worker.restart_requested"
	WorkerEndAllRequested     Type = "worker.end_all_requested"

	// Install CodeBurn from the dashboard (D-089). install_requested is
	// recorded when the owner asks, before the worker answers; payload:
	// account_id, request_id, and version (the CodeBurn version the worker
	// installs) when it is known. install_ended is recorded once when the
	// worker reports the end of an install asked for since the control plane
	// started; payload: account_id, request_id, outcome ("installed" or
	// "failed"). Never npm's output or a path.
	WorkerUsageReaderInstallRequested Type = "worker.usage_reader_install_requested"
	WorkerUsageReaderInstallEnded     Type = "worker.usage_reader_install_ended"

	// The context slot (D-069). subject: the worker. A file's name is never
	// recorded, nor anything else about what it was: the rule for terminal
	// input. file_added's payload is bytes and sha256 only, of the bytes the
	// control plane sent: the worker confirmed it hashed the same bytes as it
	// wrote them, but nothing read the file back, and an agent may change it
	// the next moment. file_removed's payload is empty.
	ContextFileAdded   Type = "context.file_added"
	ContextFileRemoved Type = "context.file_removed"

	// Supervised runs. The timeline of one execution, numbered by its
	// worker (SubjectSeq), except CancelRequested, ApprovalDecisionRequested
	// and Ended, which the control plane records unnumbered. Tool output
	// bodies and intermediate agent message text are never stored.
	ExecutionStarted          Type = "execution.started"            // payload: worktree_path, branch, base_commit, isolation
	ExecutionToolCallStarted  Type = "execution.tool_call_started"  // payload: tool_call_id, title, kind, status, paths
	ExecutionToolCallFinished Type = "execution.tool_call_finished" // payload: tool_call_id, title, kind, status, paths
	ExecutionApprovalAsked    Type = "execution.approval_asked"     // payload: approval_request_id, title, kind, paths, expires_after_ms
	ExecutionApprovalAnswered Type = "execution.approval_answered"  // payload: approval_request_id, outcome (or too_late), decided_by
	ExecutionUsageReported    Type = "execution.usage_reported"     // payload: input_tokens, output_tokens, total_tokens, cost_micros, currency
	// ExecutionMessageReported is a message from the agent. payload: final,
	// and text (redacted) only for the final one.
	ExecutionMessageReported Type = "execution.message_reported"
	ExecutionLimitReached    Type = "execution.limit_reached" // payload: reason
	// ExecutionOtherReported is an event of a kind this control plane does
	// not know (a newer worker's, or one the protocol has no field for yet):
	// it keeps its seq so the timeline stays contiguous. payload: empty.
	ExecutionOtherReported   Type = "execution.other_reported"
	ExecutionCancelRequested Type = "execution.cancel_requested" // payload: account_id
	// ExecutionApprovalDecisionRequested is a person's answer to an
	// approval request: an intent sent to the worker, which applies it only
	// if the request is still pending there (design §6). payload:
	// approval_request_id, decision, account_id.
	ExecutionApprovalDecisionRequested Type = "execution.approval_decision_requested"
	// ExecutionEventsDropped is the gap event: the worker's buffer replaced
	// a run of events with it. payload: covers_from, covers_to, as stored.
	ExecutionEventsDropped Type = "execution.events_dropped"
	// ExecutionEnded records the end as stored: the worker's end report, a
	// refusal, or lost. payload: outcome, stop_reason, termination,
	// received_late, and recovery, last_seq, detail (redacted) and refusal
	// when they apply.
	ExecutionEnded Type = "execution.ended"
)

// SubjectKind is the kind of entity an event is about.
type SubjectKind string

// Subject kinds.
const (
	SubjectWorker          SubjectKind = "worker"
	SubjectTerminalSession SubjectKind = "terminal_session"
	SubjectAccount         SubjectKind = "account"
	SubjectExecution       SubjectKind = "execution"
)

// Event is one ledger entry.
type Event struct {
	ID            string
	Type          Type
	SchemaVersion int
	SubjectKind   SubjectKind
	SubjectID     string
	// SubjectSeq numbers the event within its subject when the subject's
	// reporter numbers them (an execution's worker); zero otherwise. Unique
	// per subject.
	SubjectSeq uint64
	OccurredAt time.Time
	Payload    map[string]any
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

// NormalizePayload returns p as it reads back from storage: a JSON round
// trip, so numbers become float64. Stores keep payloads in this form, so a
// comparison does not depend on where a payload came from. A nil payload
// normalizes to an empty map, as an empty one does.
func NormalizePayload(p map[string]any) (map[string]any, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("encode payload: %w", err)
	}
	out := map[string]any{}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("decode payload: %w", err)
	}
	if out == nil { // a nil map encodes as null
		out = map[string]any{}
	}
	return out, nil
}

// SameContent reports whether a and b record the same fact: the same type,
// schema version, time (to the microsecond, as stored) and payload. Ids and
// subjects are not compared: a resent event gets a new id.
func SameContent(a, b Event) bool {
	if a.Type != b.Type || a.SchemaVersion != b.SchemaVersion ||
		!a.OccurredAt.Truncate(time.Microsecond).Equal(b.OccurredAt.Truncate(time.Microsecond)) {
		return false
	}
	pa, errA := NormalizePayload(a.Payload)
	pb, errB := NormalizePayload(b.Payload)
	return errA == nil && errB == nil && reflect.DeepEqual(pa, pb)
}
