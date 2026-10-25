package executor

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	acp "github.com/caelis-labs/acp-go-sdk"
)

// MaxMessageText caps the text kept of the agent's final message.
const MaxMessageText = 4 << 10

// acpClient is the client side of the ACP connection: it turns session
// updates into execution events and answers permission requests. It
// advertises no filesystem or terminal capability.
type acpClient struct{ x *execution }

var _ acp.Client = (*acpClient)(nil)

func (c *acpClient) SessionUpdate(ctx context.Context, n acp.SessionNotification) error {
	c.x.onUpdate(ctx, n)
	return nil
}

func (c *acpClient) RequestPermission(ctx context.Context, p acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	return c.x.onPermission(ctx, p), nil
}

// messageAcc gathers consecutive agent message chunks into one message, so
// a streamed reply is one event rather than one per chunk.
type messageAcc struct {
	bytes     int
	text      strings.Builder
	truncated bool
}

func (m *messageAcc) add(s string) {
	m.bytes += len(s)
	if room := MaxMessageText - m.text.Len(); room > 0 {
		if len(s) > room {
			s = s[:room]
			for len(s) > 0 && !utf8.ValidString(s) {
				s = s[:len(s)-1]
			}
			m.truncated = true
		}
		m.text.WriteString(s)
	} else if len(s) > 0 {
		m.truncated = true
	}
}

// flushMessage emits the gathered message, if any. Only the final message
// of the turn carries its text (state model: intermediate message text is
// not stored).
func (x *execution) flushMessage(final bool) {
	x.mu.Lock()
	m := x.msg
	x.msg = messageAcc{}
	x.mu.Unlock()
	if m.bytes == 0 {
		return
	}
	msg := &Message{Bytes: m.bytes, Final: final}
	if final {
		msg.Text, msg.Truncated = m.text.String(), m.truncated
	}
	x.emit(Event{Kind: KindMessage, Message: msg})
}

// onUpdate translates one session/update. The SDK delivers updates one at
// a time, in wire order, so events keep the agent's order.
func (x *execution) onUpdate(ctx context.Context, n acp.SessionNotification) {
	x.mu.Lock()
	sid, pinned := x.sessionID, x.mode
	x.mu.Unlock()
	if sid == "" || string(n.SessionId) != sid {
		return
	}
	u := n.Update
	if c := u.AgentMessageChunk; c != nil {
		if c.Content.Text != nil {
			x.mu.Lock()
			x.msg.add(c.Content.Text.Text)
			x.mu.Unlock()
		}
		return
	}
	switch {
	case u.ToolCall != nil:
		x.flushMessage(false)
		t := u.ToolCall
		x.emit(Event{Kind: KindToolCall, ToolCall: &ToolCall{
			ID: string(t.ToolCallId), Title: t.Title, Kind: string(t.Kind), Status: string(t.Status), Paths: paths(t.Locations),
		}})
	case u.ToolCallUpdate != nil:
		x.flushMessage(false)
		t := u.ToolCallUpdate
		tc := &ToolCall{ID: string(t.ToolCallId), Paths: paths(t.Locations)}
		if t.Title != nil {
			tc.Title = *t.Title
		}
		if t.Kind != nil {
			tc.Kind = string(*t.Kind)
		}
		if t.Status != nil {
			tc.Status = string(*t.Status)
		}
		x.emit(Event{Kind: KindToolCall, ToolCall: tc})
	case u.UsageUpdate != nil:
		x.flushMessage(false)
		raw := rawUpdate(ctx, u.UsageUpdate)
		x.mu.Lock()
		x.usage = raw
		x.mu.Unlock()
		x.emit(Event{Kind: KindUsage, Usage: raw})
	case u.CurrentModeUpdate != nil:
		x.modeReported(pinned, string(u.CurrentModeUpdate.CurrentModeId))
	case u.ConfigOptionUpdate != nil:
		if opt := findMode(u.ConfigOptionUpdate.ConfigOptions); opt != nil {
			x.modeReported(pinned, string(opt.CurrentValue))
		}
	default:
		// Thoughts, plans, command lists, session info and notices are not
		// part of the record.
	}
}

// modeReported records a mode the agent reports mid-session. Leaving the
// pinned mode fails the execution at the end of the turn.
//
// Reports that arrive before the pin is set are not judged: pinMode checks
// the agent's answer itself. claude-agent-acp announces the new mode before
// it answers session/set_config_option, and the SDK delivers every update
// sent before that answer before pinMode returns.
//
// TODO(A6): stop the execution at once with the escalation.
func (x *execution) modeReported(pinned, mode string) {
	if pinned == "" || mode == "" || mode == pinned {
		return
	}
	x.flushMessage(false)
	x.mu.Lock()
	if x.modeLeft == "" {
		x.modeLeft = mode
	}
	x.mu.Unlock()
	x.emit(Event{Kind: KindModeChanged, Mode: mode})
	go x.e.stop(x, StopModeMismatch)
}

// rawUpdate returns the update object as the agent sent it. Usage fields
// are unstable in the ACP schema, and the typed decoder drops what it does
// not know (spike), so the raw JSON is kept.
func rawUpdate(ctx context.Context, typed any) json.RawMessage {
	if params, ok := acp.InboundParamsFromContext(ctx); ok {
		var p struct {
			Update json.RawMessage `json:"update"`
		}
		if json.Unmarshal(params, &p) == nil && len(p.Update) > 0 {
			return p.Update
		}
	}
	b, _ := json.Marshal(typed)
	return b
}

func paths(locs []acp.ToolCallLocation) []string {
	var out []string
	for _, l := range locs {
		out = append(out, l.Path)
	}
	return out
}

// ---- permissions --------------------------------------------------------------

// PermissionRequest is one permission request from the agent.
type PermissionRequest struct {
	ExecutionID string
	ToolCallID  string
	Title       string
	Kind        string
	Paths       []string
	Options     []PermissionOption
}

// PermissionOption is one answer the agent offers.
type PermissionOption struct {
	ID   string
	Name string
	Kind string // allow_once, allow_always, reject_once, reject_always
}

// Decision answers a permission request. An empty OptionID answers
// cancelled.
type Decision struct {
	OptionID string
	By       string // "policy" or who decided
}

// Approver decides permission requests. ctx ends if the agent withdraws the
// request; the answer is then cancelled.
//
// TODO(A7): the typed policy, decided by Classify (which resolves symlinks
// on this host), routing "ask" to the control plane, and the one expiry
// rule.
type Approver interface {
	Decide(ctx context.Context, req PermissionRequest) Decision
}

// DenyAll answers every request with the agent's reject-once option, or
// cancelled if it offers none. It fails closed until approvals exist (A7).
type DenyAll struct{}

// Decide implements Approver.
func (DenyAll) Decide(_ context.Context, req PermissionRequest) Decision {
	for _, o := range req.Options {
		if o.Kind == string(acp.PermissionOptionKindRejectOnce) {
			return Decision{OptionID: o.ID, By: "policy"}
		}
	}
	return Decision{By: "policy"}
}

func (x *execution) onPermission(ctx context.Context, p acp.RequestPermissionRequest) acp.RequestPermissionResponse {
	x.flushMessage(false)
	req := PermissionRequest{ExecutionID: x.id, ToolCallID: string(p.ToolCall.ToolCallId), Paths: paths(p.ToolCall.Locations)}
	if p.ToolCall.Title != nil {
		req.Title = *p.ToolCall.Title
	}
	if p.ToolCall.Kind != nil {
		req.Kind = string(*p.ToolCall.Kind)
	}
	var names []string
	for _, o := range p.Options {
		req.Options = append(req.Options, PermissionOption{ID: string(o.OptionId), Name: o.Name, Kind: string(o.Kind)})
		names = append(names, string(o.Kind))
	}
	x.emit(Event{Kind: KindApprovalAsked, Approval: &Approval{
		ToolCallID: req.ToolCallID, Title: req.Title, Kind: req.Kind, Paths: req.Paths, Options: names,
	}})

	// A stop answers a pending request as cancelled (design §5, step 1).
	dctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-x.stopCh:
			cancel()
		case <-dctx.Done():
		}
	}()
	d := x.e.cfg.Approver.Decide(dctx, req)
	decision := "cancelled"
	resp := acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}
	if dctx.Err() == nil && d.OptionID != "" {
		for _, o := range p.Options {
			if string(o.OptionId) != d.OptionID {
				continue
			}
			// v1 answers "this once" only; an "always" choice is refused.
			switch o.Kind {
			case acp.PermissionOptionKindAllowOnce:
				decision = "allow"
			case acp.PermissionOptionKindRejectOnce:
				decision = "deny"
			}
			if decision != "cancelled" {
				resp = acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeSelected(o.OptionId)}
			}
		}
	}
	x.emit(Event{Kind: KindApprovalAnswered, Approval: &Approval{ToolCallID: req.ToolCallID, Decision: decision, By: d.By}})
	return resp
}
