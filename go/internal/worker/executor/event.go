package executor

import (
	"encoding/json"
	"time"
)

// Kind of an execution event (state model: what the Event ledger holds for
// a run).
type Kind string

// Event kinds.
const (
	KindStarted          Kind = "started"
	KindToolCall         Kind = "tool_call"
	KindMessage          Kind = "message"
	KindUsage            Kind = "usage"
	KindApprovalAsked    Kind = "approval_asked"
	KindApprovalAnswered Kind = "approval_answered"
	KindModeChanged      Kind = "mode_changed"
	KindLimitReached     Kind = "limit_reached"
	KindCancelRequested  Kind = "cancel_requested"
	KindGap              Kind = "gap"
)

// compactable reports whether events of this kind may be folded into a gap
// when the buffer is full (failure model F9). Approvals, limits, cancels,
// mode changes and the start are never dropped.
func (k Kind) compactable() bool {
	switch k {
	case KindToolCall, KindMessage, KindUsage, KindGap:
		return true
	}
	return false
}

// Event is one entry of an execution's timeline. Seq numbers start at 1 and
// are contiguous: a gap event takes the seqs it covers, from Seq to
// Gap.Through.
type Event struct {
	Seq  uint64    `json:"seq"`
	Time time.Time `json:"time"`
	Kind Kind      `json:"kind"`

	Started  *Started        `json:"started,omitempty"`
	ToolCall *ToolCall       `json:"tool_call,omitempty"`
	Message  *Message        `json:"message,omitempty"`
	Usage    json.RawMessage `json:"usage,omitempty"`
	Approval *Approval       `json:"approval,omitempty"`
	Mode     string          `json:"mode,omitempty"`
	Limit    string          `json:"limit,omitempty"`
	Reason   string          `json:"reason,omitempty"`
	Gap      *Gap            `json:"gap,omitempty"`
}

// Last is the last seq the event occupies.
func (e Event) Last() uint64 {
	if e.Gap != nil && e.Gap.Through > e.Seq {
		return e.Gap.Through
	}
	return e.Seq
}

// Started is the first event of a running execution.
type Started struct {
	SessionID    string `json:"session_id"`
	AgentName    string `json:"agent_name,omitempty"`
	AgentVersion string `json:"agent_version,omitempty"`
	Mode         string `json:"mode"`
	Containment  string `json:"containment"`
	Isolation    string `json:"isolation"`
	// Worktree is where the agent works: the worktree (IsolationHost) or
	// the run user's clone (IsolationRunUser). Branch is the execution's
	// branch, and BaseCommit what the base ref resolved to.
	Worktree   string `json:"worktree,omitempty"`
	Branch     string `json:"branch,omitempty"`
	BaseCommit string `json:"base_commit,omitempty"`
}

// ToolCall is a tool call starting or changing. Tool output bodies are never
// carried (state model).
type ToolCall struct {
	ID     string   `json:"id"`
	Title  string   `json:"title,omitempty"`
	Kind   string   `json:"kind,omitempty"`
	Status string   `json:"status,omitempty"`
	Paths  []string `json:"paths,omitempty"`
}

// Message is one agent message. Intermediate messages carry only their
// size; the final message of the turn carries its text, capped, because the
// review page keeps the agent's final summary (state model).
type Message struct {
	Bytes     int    `json:"bytes"`
	Final     bool   `json:"final,omitempty"`
	Text      string `json:"text,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// Approval is a permission request, or the answer to one.
type Approval struct {
	ToolCallID string   `json:"tool_call_id"`
	Title      string   `json:"title,omitempty"`
	Kind       string   `json:"kind,omitempty"`
	Paths      []string `json:"paths,omitempty"`
	Options    []string `json:"options,omitempty"`
	// Decision is allow, deny or cancelled, in the answer only.
	Decision string `json:"decision,omitempty"`
	By       string `json:"by,omitempty"`
}

// Gap stands for events the buffer dropped. It covers Seq..Through.
type Gap struct {
	Through uint64 `json:"through"`
	Events  int    `json:"events"`
}
