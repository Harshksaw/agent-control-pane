package harness

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Event is one observation, in the order the harness saw it.
type Event struct {
	Seq    int    `json:"seq"`
	AtMS   int64  `json:"atMs"`
	Kind   string `json:"kind"`
	Detail string `json:"detail,omitempty"`
}

// Decision policies for permission requests.
const (
	PolicyAllow = "allow"
	PolicyDeny  = "deny"
	PolicyHold  = "hold" // wait until the harness resolves it (cancel test)
)

// Recorder implements Hooks. It logs every callback and answers permission
// requests from a scripted policy queue.
type Recorder struct {
	mu      sync.Mutex
	start   time.Time
	events  []Event
	updates []Update

	// UpdateDelay slows each session/update handler, to make any missing
	// response-after-notifications barrier in an SDK observable.
	UpdateDelay time.Duration

	policies []string
	pending  map[int]chan PermissionDecision
	nextPerm int
	held     chan struct{} // receives once per held request
	ctxDone  int           // permission handlers whose ctx was cancelled by the peer
}

// NewRecorder returns a recorder that answers permission requests with the
// given policies in order; when exhausted it denies.
func NewRecorder(policies ...string) *Recorder {
	return &Recorder{
		start:    time.Now(),
		policies: policies,
		pending:  map[int]chan PermissionDecision{},
		held:     make(chan struct{}, 16),
	}
}

// Log appends an event.
func (r *Recorder) Log(kind, format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.logLocked(kind, fmt.Sprintf(format, args...))
}

func (r *Recorder) logLocked(kind, detail string) {
	r.events = append(r.events, Event{
		Seq:    len(r.events) + 1,
		AtMS:   time.Since(r.start).Milliseconds(),
		Kind:   kind,
		Detail: detail,
	})
}

// OnUpdate implements Hooks.
func (r *Recorder) OnUpdate(_ context.Context, u Update) {
	if r.UpdateDelay > 0 {
		time.Sleep(r.UpdateDelay)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.updates = append(r.updates, u)
	d := u.Text
	if u.ToolCallID != "" {
		d = u.ToolCallID + " " + u.Status
	}
	r.logLocked("update:"+u.Kind, d)
}

// OnPermission implements Hooks.
func (r *Recorder) OnPermission(ctx context.Context, req PermissionRequest) PermissionDecision {
	r.mu.Lock()
	policy := PolicyDeny
	if r.nextPerm < len(r.policies) {
		policy = r.policies[r.nextPerm]
	}
	id := r.nextPerm
	r.nextPerm++
	r.logLocked("permission:request", fmt.Sprintf("#%d tool=%s options=%d policy=%s", id, req.ToolCallID, len(req.Options), policy))
	var ch chan PermissionDecision
	if policy == PolicyHold {
		ch = make(chan PermissionDecision, 1)
		r.pending[id] = ch
	}
	r.mu.Unlock()

	var d PermissionDecision
	switch policy {
	case PolicyAllow:
		d = PermissionDecision{OptionID: pickOption(req.Options, "allow_once", "allow_always")}
	case PolicyDeny:
		d = PermissionDecision{OptionID: pickOption(req.Options, "reject_once", "reject_always")}
	case PolicyHold:
		r.held <- struct{}{}
		select {
		case d = <-ch:
		case <-ctx.Done():
			// The agent-side SDK withdrew the request ($/cancel_request).
			r.mu.Lock()
			r.ctxDone++
			delete(r.pending, id)
			r.logLocked("permission:ctx_cancelled", fmt.Sprintf("#%d cause=%v", id, context.Cause(ctx)))
			r.mu.Unlock()
			d = PermissionDecision{Cancelled: true}
		}
	}
	if d.OptionID == "" && !d.Cancelled {
		d.Cancelled = true
	}
	r.Log("permission:response", "#%d %s", id, describeDecision(d))
	return d
}

func describeDecision(d PermissionDecision) string {
	if d.Cancelled {
		return "cancelled"
	}
	return "selected:" + d.OptionID
}

func pickOption(opts []PermissionOption, kinds ...string) string {
	for _, k := range kinds {
		for _, o := range opts {
			if o.Kind == k {
				return o.ID
			}
		}
	}
	return ""
}

// WaitHeld blocks until a permission request is being held, or ctx ends.
func (r *Recorder) WaitHeld(ctx context.Context) error {
	select {
	case <-r.held:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ResolveHeldCancelled answers every held permission request with the
// cancelled outcome, as the ACP prompt-turn spec requires after
// session/cancel. It returns how many it resolved.
func (r *Recorder) ResolveHeldCancelled() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for id, ch := range r.pending {
		ch <- PermissionDecision{Cancelled: true}
		delete(r.pending, id)
		n++
	}
	r.logLocked("permission:resolve_cancelled", fmt.Sprintf("resolved=%d", n))
	return n
}

// PeerCancelledPermissions is how many permission handlers saw their context
// cancelled by the agent before the harness answered.
func (r *Recorder) PeerCancelledPermissions() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ctxDone
}

// Events returns a copy of the event log.
func (r *Recorder) Events() []Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Event(nil), r.events...)
}

// Updates returns a copy of all session updates.
func (r *Recorder) Updates() []Update {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Update(nil), r.updates...)
}

// MarkPromptResponse records the moment Prompt returned and how many updates
// had been handled by then.
func (r *Recorder) MarkPromptResponse(stop string, err error) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.logLocked("prompt:response", fmt.Sprintf("stopReason=%s err=%v updatesSoFar=%d", stop, err, len(r.updates)))
	return len(r.updates)
}
