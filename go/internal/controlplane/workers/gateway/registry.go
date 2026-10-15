package gateway

import (
	"errors"
	"hash/fnv"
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
// It also stands for the connection's generation in the Registry: only the
// worker's current Outbound may route session messages or receive sends.
type Outbound struct {
	ch      chan *workerv1.ControlPlaneMessage
	retired chan struct{} // closed when a newer connection replaces this one

	revokeOnce sync.Once
	revoked    chan struct{} // closed when the worker's credential is revoked
}

func newOutbound(n int) *Outbound {
	return &Outbound{ch: make(chan *workerv1.ControlPlaneMessage, n), retired: make(chan struct{}), revoked: make(chan struct{})}
}

// Retired is closed when a newer connection from the same worker replaces
// this one. The gateway then closes this connection.
func (o *Outbound) Retired() <-chan struct{} { return o.retired }

// Revoked is closed when the worker's credential is revoked. The gateway
// then closes this connection.
func (o *Outbound) Revoked() <-chan struct{} { return o.revoked }

// revoke closes Revoked, once.
func (o *Outbound) revoke() { o.revokeOnce.Do(func() { close(o.revoked) }) }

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
//
// Each worker also has a lifecycle lock. Registering a connection, routing a
// session message from it, and announcing that it has gone all hold that
// lock, so for one worker they happen one at a time and in order: a replaced
// connection can never route a message after its replacement registered, and
// an "offline" notice from an old connection always reaches viewers before
// anything the new connection sends. Send takes only the map lock, so it
// never waits on any of that.
type Registry struct {
	mu        sync.Mutex
	conns     map[string]*Outbound
	lifecycle map[string]*sync.Mutex
	// admission serialises Admit per worker. It is a fixed set of striped
	// locks, not a map, so a client sending hellos for endless invented
	// worker IDs cannot grow it; workers sharing a stripe only wait for each
	// other's admission, which is short.
	admission [admissionStripes]sync.Mutex
}

const admissionStripes = 64

func (r *Registry) admissionLock(workerID string) *sync.Mutex {
	h := fnv.New32a()
	_, _ = h.Write([]byte(workerID))
	return &r.admission[h.Sum32()%admissionStripes]
}

// NewRegistry returns an empty Registry.
func NewRegistry() *Registry {
	return &Registry{conns: make(map[string]*Outbound), lifecycle: make(map[string]*sync.Mutex)}
}

func (r *Registry) lifecycleLock(workerID string) *sync.Mutex {
	r.mu.Lock()
	defer r.mu.Unlock()
	l, ok := r.lifecycle[workerID]
	if !ok {
		l = &sync.Mutex{}
		r.lifecycle[workerID] = l
	}
	return l
}

// Admit runs open and then Register, one connection of the worker at a
// time, so connections register in the order their sessions were opened.
// The gateway opens the worker's session in open (ending the previous one
// as superseded); without this an older, slower connection could register
// after a newer one and retire it, leaving the registry pointing at a
// session the store has ended. If open fails, nothing is registered.
//
// This is a separate lock from the lifecycle lock that Register and
// unregister's gone take, so a connection's welcome is not held up while an
// earlier connection is still announcing that it has gone; only its
// registration waits for that, as with Register.
func (r *Registry) Admit(workerID string, o *Outbound, open func() error) (unregister func(gone func()), err error) {
	a := r.admissionLock(workerID)
	a.Lock()
	defer a.Unlock()
	if err := open(); err != nil {
		return nil, err
	}
	return r.Register(workerID, o), nil
}

// Register makes o the worker's live connection and retires the one it
// replaces. It waits while an earlier connection of the worker is routing a
// message or announcing that it has gone.
//
// The returned unregister removes the entry only if it still points at o:
// a reconnect registers its new connection before the old one has finished
// closing. When o was still the live connection, unregister runs gone (if
// non-nil) under the lifecycle lock, before any newer connection can
// register.
func (r *Registry) Register(workerID string, o *Outbound) (unregister func(gone func())) {
	l := r.lifecycleLock(workerID)
	l.Lock()
	r.mu.Lock()
	old := r.conns[workerID]
	r.conns[workerID] = o
	r.mu.Unlock()
	if old != nil && old != o {
		close(old.retired)
	}
	l.Unlock()

	return func(gone func()) {
		l.Lock()
		defer l.Unlock()
		r.mu.Lock()
		current := r.conns[workerID] == o
		if current {
			delete(r.conns, workerID)
		}
		r.mu.Unlock()
		if current && gone != nil {
			gone()
		}
	}
}

// route runs fn only while o is the worker's live connection, holding the
// worker's lifecycle lock so no replacement can register during the call. It
// reports whether fn ran.
func (r *Registry) route(workerID string, o *Outbound, fn func()) bool {
	l := r.lifecycleLock(workerID)
	l.Lock()
	defer l.Unlock()
	r.mu.Lock()
	current := r.conns[workerID] == o
	r.mu.Unlock()
	if !current {
		return false
	}
	fn()
	return true
}

// Disconnect closes the worker's live connection, if it has one, because its
// credential was revoked. Calling it again, or for a worker that is not
// connected, does nothing.
func (r *Registry) Disconnect(workerID string) {
	r.mu.Lock()
	o, ok := r.conns[workerID]
	r.mu.Unlock()
	if ok {
		o.revoke()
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
