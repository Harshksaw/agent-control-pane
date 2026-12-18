package gateway

import (
	"errors"
	"hash/fnv"
	"sync"
	"sync/atomic"
	"time"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

// ErrWorkerOffline means the worker has no live connection.
var ErrWorkerOffline = errors.New("worker is not connected")

// ErrQueueFull means the worker's connection is not keeping up. The message
// was not queued; the caller decides whether to drop it or retry.
var ErrQueueFull = errors.New("worker outbound queue is full")

// ErrAnotherInstance means a different instance of the worker (another
// ro-worker process with the same identity) holds the worker's live
// connection. Nothing was opened or replaced. The hello may be retried; it
// is admitted once that connection ends (failure model F12).
var ErrAnotherInstance = errors.New("another instance of this worker is connected")

// ErrFeatureNotNegotiated means the message needs a feature the worker's
// connection did not negotiate, such as an execution message for a worker
// without managed_runs. It was not queued.
var ErrFeatureNotNegotiated = errors.New("the worker's connection did not negotiate the feature this message needs")

// ConnID names one worker connection. IDs are never reused within a
// process, so a reply can be matched to the connection its request went on.
type ConnID uint64

var lastConnID atomic.Uint64

// outboundCapacity is how many frames may wait for a connection's writer.
const outboundCapacity = 256

// Outbound is one connection's queue of frames for the worker. A single
// writer goroutine drains it, so nothing else ever writes to the connection.
// It also stands for the connection's generation in the Registry: only the
// worker's current Outbound may route session messages or receive sends.
type Outbound struct {
	id      ConnID
	ch      chan *workerv1.ControlPlaneMessage
	retired chan struct{} // closed when a newer connection replaces this one

	revokeOnce sync.Once
	revoked    chan struct{} // closed when the worker's credential is revoked

	// Set before the connection is admitted, and never changed after.
	instanceID  string // the hello's instance_id; "" from older workers
	managedRuns bool   // both sides listed managed_runs
	// runUser: managed runs, and the worker listed isolation_run_user
	// (D-049).
	runUser bool
	// runDiffs: managed runs, and both sides listed run_diffs (plan task
	// A10).
	runDiffs bool
	// parallel: both sides listed parallel_terminals (D-035), with the
	// worker's max_terminal_sessions.
	parallel     bool
	maxTerminals uint32
	files        bool // both sides listed file_browser (D-047)
	contextSlot  bool // both sides listed context_slot (D-069)
	updates      bool // both sides listed update_control (D-056)
	// autoUpdateSetting: both sides listed update_control and
	// auto_update_setting; restart: both listed worker_restart (D-057).
	autoUpdateSetting bool
	restart           bool
	usage             bool // both sides listed usage (D-053)
	// usageInstall: both listed usage_reader_install (D-089).
	usageInstall bool
	// home: both listed parallel_terminals and home_agent (D-046).
	home bool
	// agents are the agent_type values the hello listed, which a usage
	// report may be about.
	agents []string
}

func newOutbound(n int) *Outbound {
	return &Outbound{id: ConnID(lastConnID.Add(1)), ch: make(chan *workerv1.ControlPlaneMessage, n), retired: make(chan struct{}), revoked: make(chan struct{})}
}

// ID names the connection behind o.
func (o *Outbound) ID() ConnID { return o.id }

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
	// conflicts records hellos refused because another instance holds the
	// live connection, until that connection ends. Only authenticated
	// workers reach admission, so it holds at most one entry per worker.
	conflicts map[string]InstanceConflict
	// admission serialises Admit per worker. It is a fixed set of striped
	// locks, not a map, so a client sending hellos for endless invented
	// worker IDs cannot grow it; workers sharing a stripe only wait for each
	// other's admission, which is short.
	admission [admissionStripes]sync.Mutex
	// counters feed the metrics (D-070); they are never read for decisions.
	counters registryCounters
}

const admissionStripes = 64

func (r *Registry) admissionLock(workerID string) *sync.Mutex {
	h := fnv.New32a()
	_, _ = h.Write([]byte(workerID))
	return &r.admission[h.Sum32()%admissionStripes]
}

// NewRegistry returns an empty Registry.
func NewRegistry() *Registry {
	return &Registry{
		conns: make(map[string]*Outbound), lifecycle: make(map[string]*sync.Mutex),
		conflicts: make(map[string]InstanceConflict),
	}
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
//
// A connection whose instance differs from the live connection's is refused
// with ErrAnotherInstance before open runs, so it neither ends the live
// session nor replaces the connection; the refusal is recorded for
// InstanceConflict. The same instance is a reconnect and is admitted, and
// replaces the live connection, as before.
func (r *Registry) Admit(workerID string, o *Outbound, open func() error) (unregister func(gone func()), err error) {
	a := r.admissionLock(workerID)
	a.Lock()
	defer a.Unlock()
	r.mu.Lock()
	if live, ok := r.conns[workerID]; ok && live.instanceID != o.instanceID {
		c := r.conflicts[workerID]
		c.ConnectedInstanceID = live.instanceID
		c.RefusedInstanceID = o.instanceID
		c.Refusals++
		c.LastRefusedAt = time.Now()
		r.conflicts[workerID] = c
		r.mu.Unlock()
		r.counters.refused.Add(1)
		return nil, ErrAnotherInstance
	}
	r.mu.Unlock()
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
		r.counters.replaced.Add(1)
	}
	l.Unlock()
	r.counters.connects.Add(1)

	return func(gone func()) {
		l.Lock()
		defer l.Unlock()
		r.mu.Lock()
		current := r.conns[workerID] == o
		if current {
			delete(r.conns, workerID)
			// The conflict was with this connection; whoever was refused
			// can now get in.
			delete(r.conflicts, workerID)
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

// Send queues msg for the worker's live connection. It never blocks. An
// execution message (orchestrator.execution.v1) is queued only for a
// connection that negotiated managed_runs, so a worker without the feature,
// such as an older ro-worker, is never sent a run: ErrFeatureNotNegotiated.
func (r *Registry) Send(workerID string, msg *workerv1.ControlPlaneMessage) error {
	_, err := r.SendConn(workerID, msg)
	return err
}

// SendConn is Send, and also names the connection msg was queued on.
func (r *Registry) SendConn(workerID string, msg *workerv1.ControlPlaneMessage) (ConnID, error) {
	r.mu.Lock()
	o, ok := r.conns[workerID]
	r.mu.Unlock()
	if !ok {
		return 0, ErrWorkerOffline
	}
	if !o.managedRuns && workerws.IsExecutionMessage(msg) {
		return 0, ErrFeatureNotNegotiated
	}
	switch msg.GetBody().(type) {
	case *workerv1.ControlPlaneMessage_ExecutionDispatch:
		// Only a worker whose run user's self-check passed runs an agent as
		// it; any other would refuse, or not know the value (D-049).
		if msg.GetExecutionDispatch().GetIsolation() == executionv1.Isolation_ISOLATION_RUN_USER && !o.runUser {
			return 0, ErrFeatureNotNegotiated
		}
	case *workerv1.ControlPlaneMessage_SessionStart, *workerv1.ControlPlaneMessage_SessionEnd:
		if !o.parallel {
			return 0, ErrFeatureNotNegotiated
		}
		// An older worker would start an extra slot (D-046).
		if msg.GetSessionStart().GetRole() != workerv1.SessionRole_SESSION_ROLE_UNSPECIFIED && !o.home {
			return 0, ErrFeatureNotNegotiated
		}
	case *workerv1.ControlPlaneMessage_HomeCommandResult:
		if !o.home {
			return 0, ErrFeatureNotNegotiated
		}
	case *workerv1.ControlPlaneMessage_FilesRequest:
		if !o.files {
			return 0, ErrFeatureNotNegotiated
		}
	case *workerv1.ControlPlaneMessage_ContextRequest:
		if !o.contextSlot {
			return 0, ErrFeatureNotNegotiated
		}
	case *workerv1.ControlPlaneMessage_DiffRequest:
		if !o.runDiffs {
			return 0, ErrFeatureNotNegotiated
		}
	case *workerv1.ControlPlaneMessage_UpdateCommand:
		if !o.updates {
			return 0, ErrFeatureNotNegotiated
		}
		switch msg.GetUpdateCommand().GetMode() {
		case workerv1.UpdateCommand_MODE_AUTO_UPDATE_ON, workerv1.UpdateCommand_MODE_AUTO_UPDATE_OFF:
			// An older worker would read an unknown mode as a check.
			if !o.autoUpdateSetting {
				return 0, ErrFeatureNotNegotiated
			}
		}
	case *workerv1.ControlPlaneMessage_WorkerRestart:
		if !o.restart {
			return 0, ErrFeatureNotNegotiated
		}
	case *workerv1.ControlPlaneMessage_UsageReaderInstall:
		if !o.usageInstall {
			return 0, ErrFeatureNotNegotiated
		}
	}
	if !o.enqueue(msg) {
		r.counters.queueFull.Add(1)
		return 0, ErrQueueFull
	}
	return o.id, nil
}

// Terminals reports whether the worker is connected and negotiated parallel
// terminals (D-035), and how many terminal sessions it runs at most.
func (r *Registry) Terminals(workerID string) (connected, parallel bool, max uint32) {
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.conns[workerID]
	if !ok {
		return false, false, 0
	}
	return true, o.parallel, o.maxTerminals
}

// ManagedRuns reports whether the worker is connected and its connection
// negotiated managed_runs, so it can be sent supervised runs.
func (r *Registry) ManagedRuns(workerID string) (connected, supported bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.conns[workerID]
	if !ok {
		return false, false
	}
	return true, o.managedRuns
}

// RunUser reports whether the worker is connected and can run supervised
// agents as its run user: it negotiated managed_runs and listed
// isolation_run_user (D-049).
func (r *Registry) RunUser(workerID string) (connected, supported bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.conns[workerID]
	if !ok {
		return false, false
	}
	return true, o.runUser
}

// RunDiffs reports whether the worker is connected and its connection
// negotiated run diffs (plan task A10).
func (r *Registry) RunDiffs(workerID string) (connected, supported bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.conns[workerID]
	if !ok {
		return false, false
	}
	return true, o.runDiffs
}

// Home reports whether the worker is connected and negotiated home_agent
// (D-046).
func (r *Registry) Home(workerID string) (connected, supported bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.conns[workerID]
	if !ok {
		return false, false
	}
	return true, o.home
}

// Files reports whether the worker is connected and negotiated the file
// browser (D-047).
func (r *Registry) Files(workerID string) (connected, supported bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.conns[workerID]
	if !ok {
		return false, false
	}
	return true, o.files
}

// ContextSlot reports whether the worker is connected and negotiated the
// context slot (D-069).
func (r *Registry) ContextSlot(workerID string) (connected, supported bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.conns[workerID]
	if !ok {
		return false, false
	}
	return true, o.contextSlot
}

// Updates reports whether the worker is connected and negotiated update
// control (D-056).
func (r *Registry) Updates(workerID string) (connected, supported bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.conns[workerID]
	if !ok {
		return false, false
	}
	return true, o.updates
}

// Controls is what a connected worker lets the owner do from the dashboard
// (D-056, D-057).
type Controls struct {
	// Updates: Check for update and Update now (update_control).
	Updates bool
	// AutoUpdateSetting: the auto-update switch (auto_update_setting).
	AutoUpdateSetting bool
	// Restart: Restart worker (worker_restart).
	Restart bool
	// UsageReaderInstall: Install CodeBurn (usage_reader_install, D-089).
	UsageReaderInstall bool
}

// Controls reports whether the worker is connected and what its connection
// negotiated of the dashboard's worker controls.
func (r *Registry) Controls(workerID string) (connected bool, c Controls) {
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.conns[workerID]
	if !ok {
		return false, Controls{}
	}
	return true, Controls{Updates: o.updates, AutoUpdateSetting: o.autoUpdateSetting, Restart: o.restart, UsageReaderInstall: o.usageInstall}
}

// InstanceConflict describes hellos from a second instance of a worker,
// refused while its live connection stood: two ro-worker processes are
// running with one identity, for example from a copied state directory.
type InstanceConflict struct {
	// ConnectedInstanceID is the live connection's instance.
	ConnectedInstanceID string
	// RefusedInstanceID is the instance most recently refused.
	RefusedInstanceID string
	// Refusals counts refused hellos since the live connection was admitted
	// or the first refusal, whichever is later.
	Refusals      uint64
	LastRefusedAt time.Time
}

// InstanceConflict reports whether a second instance of the worker has been
// refused while its live connection stands, so the worker page can say "a
// second copy of this worker is trying to connect". It is cleared when the
// live connection ends.
func (r *Registry) InstanceConflict(workerID string) (InstanceConflict, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.conflicts[workerID]
	return c, ok
}

// Instance returns the instance_id of the worker's live connection.
func (r *Registry) Instance(workerID string) (instanceID string, connected bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.conns[workerID]
	if !ok {
		return "", false
	}
	return o.instanceID, true
}
