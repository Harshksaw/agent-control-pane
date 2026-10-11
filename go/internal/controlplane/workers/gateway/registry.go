package gateway

import (
	"errors"
	"sync"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
)

// ErrWorkerOffline means the worker has no live connection.
var ErrWorkerOffline = errors.New("worker is not connected")

// ErrQueueFull means the worker's connection is not keeping up. The message
// was not queued; the caller decides whether to drop it or retry.
var ErrQueueFull = errors.New("worker outbound queue is full")

// outboundCapacity is how many frames may wait for a connection's writer.
const outboundCapacity = 256

// Outbound is one connection's queue of frames for the worker. A single
// writer goroutine drains it, so nothing else ever writes to the connection.
type Outbound struct {
	ch chan *workerv1.ControlPlaneMessage
}

func newOutbound(n int) *Outbound {
	return &Outbound{ch: make(chan *workerv1.ControlPlaneMessage, n)}
}

// enqueue queues msg without blocking and reports whether it was accepted.
// The channel is never closed, so a late enqueue after the connection ends is
// harmless: the frame is simply never written.
func (o *Outbound) enqueue(msg *workerv1.ControlPlaneMessage) bool {
	select {
	case o.ch <- msg:
		return true
	default:
		return false
	}
}

// Registry maps each connected worker to its live connection's queue, so the
// rest of the control plane can reach a worker without writing to its
// connection.
type Registry struct {
	mu    sync.Mutex
	conns map[string]*Outbound
}

// NewRegistry returns an empty Registry.
func NewRegistry() *Registry {
	return &Registry{conns: make(map[string]*Outbound)}
}

// Register makes o the worker's live connection, replacing any older one.
// The returned unregister removes the entry only if it still points at o,
// because a reconnect registers its new connection before the old one has
// finished closing. unregister reports whether o was still the live
// connection.
func (r *Registry) Register(workerID string, o *Outbound) (unregister func() bool) {
	r.mu.Lock()
	r.conns[workerID] = o
	r.mu.Unlock()
	return func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.conns[workerID] != o {
			return false
		}
		delete(r.conns, workerID)
		return true
	}
}

// Send queues msg for the worker's live connection. It never blocks.
func (r *Registry) Send(workerID string, msg *workerv1.ControlPlaneMessage) error {
	r.mu.Lock()
	o, ok := r.conns[workerID]
	r.mu.Unlock()
	if !ok {
		return ErrWorkerOffline
	}
	if !o.enqueue(msg) {
		return ErrQueueFull
	}
	return nil
}
