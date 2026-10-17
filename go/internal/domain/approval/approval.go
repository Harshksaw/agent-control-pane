package approval

import (
	"errors"
	"fmt"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// Outcome is how an approval request was answered. The empty Outcome means
// the request is still pending.
type Outcome string

// Approval outcomes.
const (
	OutcomeAllowed   Outcome = "allowed"
	OutcomeDenied    Outcome = "denied"
	OutcomeExpired   Outcome = "expired"   // nobody answered before the expiry; the worker denied it (fail closed)
	OutcomeCancelled Outcome = "cancelled" // the execution stopped while the request was pending
)

// Valid reports whether o is one of the outcomes above.
func (o Outcome) Valid() bool {
	switch o {
	case OutcomeAllowed, OutcomeDenied, OutcomeExpired, OutcomeCancelled:
		return true
	}
	return false
}

// DeciderKind names who answered an allowed or denied request.
type DeciderKind string

// Decider kinds.
const (
	DecidedByPolicy  DeciderKind = "policy"  // the worker's policy answered without asking anyone
	DecidedByAccount DeciderKind = "account" // a person answered
)

// Decider is who answered a request. Expired and cancelled requests have
// none: time or the end of the execution decided them.
type Decider struct {
	Kind      DeciderKind
	AccountID string // set only for DecidedByAccount
}

// ByPolicy is the Decider for an answer the policy gave.
func ByPolicy() Decider { return Decider{Kind: DecidedByPolicy} }

// ByAccount is the Decider for an answer a person gave.
func ByAccount(accountID string) Decider {
	return Decider{Kind: DecidedByAccount, AccountID: accountID}
}

func (d Decider) valid() bool {
	switch d.Kind {
	case DecidedByPolicy:
		return d.AccountID == ""
	case DecidedByAccount:
		return ids.Valid(ids.Account, d.AccountID)
	}
	return false
}

// ToolCall is what the agent asked to do, as the adapter described it. Its
// output is never part of it.
type ToolCall struct {
	Title string
	Kind  ToolKind
	Paths []string
}

// Request is one time the agent asked before acting. See
// docs/architecture/state-model.md.
type Request struct {
	ID          string // appr_..., chosen by the worker so a resend is recognised
	ExecutionID string
	Call        ToolCall
	AskedAt     time.Time
	ExpiresAt   time.Time
	Outcome     Outcome // empty while pending
	DecidedBy   Decider // zero unless Outcome is allowed or denied
	DecidedAt   *time.Time
}

// Errors returned by the functions in this file.
var (
	ErrInvalidRequest  = errors.New("invalid approval request")
	ErrInvalidDecision = errors.New("invalid approval decision")
	ErrAlreadyDecided  = errors.New("approval request already decided")
	ErrOnlyOnce        = errors.New(`only "this once" approvals exist in v1`)
)

// NewRequest builds a pending request.
func NewRequest(id, executionID string, call ToolCall, askedAt, expiresAt time.Time) (Request, error) {
	switch {
	case !ids.Valid(ids.ApprovalRequest, id):
		return Request{}, fmt.Errorf("%w: id %q is not an appr_ id", ErrInvalidRequest, id)
	case !ids.Valid(ids.Execution, executionID):
		return Request{}, fmt.Errorf("%w: execution %q is not an exec_ id", ErrInvalidRequest, executionID)
	case !expiresAt.After(askedAt):
		return Request{}, fmt.Errorf("%w: expiry %s is not after %s", ErrInvalidRequest, expiresAt, askedAt)
	}
	return Request{ID: id, ExecutionID: executionID, Call: call, AskedAt: askedAt, ExpiresAt: expiresAt}, nil
}

// Pending reports whether the request has no outcome yet.
func (r Request) Pending() bool { return r.Outcome == "" }

// Decide records the worker's answer. The worker's answer is the record: a
// person's click is only an intent until the worker applies it (design §6).
// Allowed and denied need a Decider; expired and cancelled must not have one.
// A request is decided once.
func (r Request) Decide(o Outcome, by Decider, at time.Time) (Request, error) {
	if !r.Pending() {
		return r, fmt.Errorf("%w: %s is %s", ErrAlreadyDecided, r.ID, r.Outcome)
	}
	switch o {
	case OutcomeAllowed, OutcomeDenied:
		if !by.valid() {
			return r, fmt.Errorf("%w: %s needs a policy or account decider, got %+v", ErrInvalidDecision, o, by)
		}
	case OutcomeExpired, OutcomeCancelled:
		if by != (Decider{}) {
			return r, fmt.Errorf("%w: %s has no decider, got %+v", ErrInvalidDecision, o, by)
		}
	default:
		return r, fmt.Errorf("%w: unknown outcome %q", ErrInvalidDecision, o)
	}
	r.Outcome, r.DecidedBy, r.DecidedAt = o, by, &at
	return r, nil
}

// TooLate reports whether a person's decision arriving at at can no longer
// take effect: the request is already answered, or its expiry has passed.
// The page shows such a click as "too late".
func (r Request) TooLate(at time.Time) bool {
	return !r.Pending() || !at.Before(r.ExpiresAt)
}

// Choice is what a person can answer. There is deliberately no "allow
// always".
type Choice string

// Choices.
const (
	AllowOnce Choice = "allow_once"
	Deny      Choice = "deny"
)

// ParseChoice accepts "allow_once" and "deny". Any "always" option, such as
// the ones ACP offers, is ErrOnlyOnce.
func ParseChoice(s string) (Choice, error) {
	switch Choice(s) {
	case AllowOnce, Deny:
		return Choice(s), nil
	case "allow_always", "reject_always":
		return "", fmt.Errorf("%w: %q", ErrOnlyOnce, s)
	}
	return "", fmt.Errorf("%w: unknown choice %q", ErrInvalidDecision, s)
}

// Outcome is the outcome the choice leads to once the worker applies it.
func (c Choice) Outcome() Outcome {
	if c == AllowOnce {
		return OutcomeAllowed
	}
	return OutcomeDenied
}
