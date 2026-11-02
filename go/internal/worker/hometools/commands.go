package hometools

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

// commandWait bounds the wait for the control plane's answer to a command.
// It answers at once (pending, awaiting_owner or refused): the owner's
// click and the agent's start come later, through request_status.
const commandWait = 15 * time.Second

// Errors worded for the Home agent.
var (
	// ErrUnreachable means no connection lists "home_agent", so the command
	// was not sent.
	ErrUnreachable = errors.New("cannot reach Run Control; nothing was started or ended")
	// errLost means the connection ended after the command was sent.
	errLost = errors.New("the connection to Run Control ended before it answered; once it is back, ask request_status with request_id")
	// errNoAnswer means the control plane did not answer in time.
	errNoAnswer = errors.New("no answer from Run Control in time; ask request_status with request_id")
)

// Commands sends the Home agent's commands to the control plane and hands
// back its answers (spec §4.6). It implements connection.Hooks, following
// only the connections whose welcome lists "home_agent".
type Commands struct {
	// wait bounds the wait for an answer: commandWait, or less in tests.
	wait time.Duration

	mu      sync.Mutex
	send    func(*workerv1.WorkerMessage) bool
	waiting map[string]chan *workerv1.HomeCommandResult
	// lost is closed when the connection the waiting commands went out on
	// ends.
	lost chan struct{}
}

// NewCommands returns Commands, not yet following any connection.
func NewCommands() *Commands {
	return &Commands{wait: commandWait, waiting: map[string]chan *workerv1.HomeCommandResult{}, lost: make(chan struct{})}
}

// Connected implements connection.Hooks.
func (c *Commands) Connected(features []string, send func(*workerv1.WorkerMessage) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if slices.Contains(features, workerws.FeatureHomeAgent) {
		c.send = send
	}
}

// Disconnected implements connection.Hooks. Commands waiting for an answer
// are told the connection ended.
func (c *Commands) Disconnected() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.send = nil
	close(c.lost)
	c.lost = make(chan struct{})
}

// Handle implements connection.Hooks: it hands a HomeCommandResult to the
// command waiting for it. An answer nobody waits for (it came too late) is
// dropped.
func (c *Commands) Handle(msg *workerv1.ControlPlaneMessage) {
	r := msg.GetHomeCommandResult()
	if r == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if ch, ok := c.waiting[r.GetRequestId()]; ok {
		delete(c.waiting, r.GetRequestId())
		ch <- r // buffered, and only one answer is ever handed over
	}
}

// Do sends cmd, with a new request id, and waits for the answer. On a
// timeout or a lost connection the result carries only the request id,
// since the command may still be carried out.
func (c *Commands) Do(ctx context.Context, cmd *workerv1.HomeCommand) (*workerv1.HomeCommandResult, error) {
	// A terminal request id, so the control plane can record an open as the
	// terminal request it becomes.
	cmd.RequestId = ids.New(ids.TerminalRequest)
	ch := make(chan *workerv1.HomeCommandResult, 1)
	c.mu.Lock()
	send, lost := c.send, c.lost
	if send == nil {
		c.mu.Unlock()
		return nil, ErrUnreachable
	}
	c.waiting[cmd.RequestId] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.waiting, cmd.RequestId)
		c.mu.Unlock()
	}()
	if !send(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_HomeCommand{HomeCommand: cmd}}) {
		return nil, ErrUnreachable // the queue is full: nothing was sent
	}
	t := time.NewTimer(c.wait)
	defer t.Stop()
	select {
	case r := <-ch:
		return r, nil
	case <-lost:
		return &workerv1.HomeCommandResult{RequestId: cmd.RequestId}, errLost
	case <-t.C:
		return &workerv1.HomeCommandResult{RequestId: cmd.RequestId}, errNoAnswer
	case <-ctx.Done():
		return &workerv1.HomeCommandResult{RequestId: cmd.RequestId}, ctx.Err()
	}
}
