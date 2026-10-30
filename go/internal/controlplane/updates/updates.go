// Package updates lets the owner ask a worker, from the dashboard, to look
// for an update or to install one (D-056). The control plane relays one small
// command and shows the worker's own report; it never sends a binary, a URL or
// a version. The worker updates only to the release the control plane
// offers in its welcome, verifies the signature itself, and still refuses a
// downgrade, a development build and a release that failed here (D-033).
//
// Nothing is stored: a worker's latest status lives in memory for as long as
// its connection does.
package updates

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
	"unicode/utf8"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// Errors from Command. A store.ErrNotFound means an unknown worker, or
// another account's.
var (
	ErrWorkerOffline = errors.New("the worker is not connected")
	ErrNotSupported  = errors.New("this worker cannot be updated from the dashboard; update it on its machine once, and it can after that")
	ErrBusy          = errors.New("an update request to this worker is already waiting for its answer")
	ErrTimeout       = errors.New("the worker did not answer in time")
	ErrQueueFull     = errors.New("the worker's connection is not keeping up; try again")
)

// DefaultTimeout bounds a command, from sending it to the worker's answer.
const DefaultTimeout = 10 * time.Second

// maxReasonRunes bounds the worker's reason as shown: it is the worker's own
// words, so it is capped like any other text a worker sends.
const maxReasonRunes = 300

// Mode is what the owner asked for.
type Mode int

const (
	// Check asks the worker to look at the offered release now.
	Check Mode = iota + 1
	// Install asks it to install a newer offered release even with
	// auto-update off.
	Install
)

// State is where a worker stands on updating, as the worker reported it.
type State string

// The states a worker reports, and Unknown for one that has not.
const (
	StateUnknown       State = "unknown"
	StateUpToDate      State = "up_to_date"
	StatePending       State = "pending"
	StateWaitingForRun State = "waiting_for_run"
	StateAutoUpdateOff State = "auto_update_off"
	StateNotWritable   State = "not_writable"
	StateFailedHere    State = "failed_here"
	StateDownloading   State = "downloading"
	StateRestarting    State = "restarting"
	StateDevBuild      State = "dev_build"
	StateNoReleaseKey  State = "no_release_key"
	StateError         State = "error"
)

// Info is what the dashboard shows about one connected worker.
type Info struct {
	// Supported is false for a worker that did not negotiate update_control,
	// such as one older than this feature.
	Supported      bool
	State          State
	CurrentVersion string
	OfferedVersion string
	Reason         string
	AutoUpdate     bool
	// ReportedAt is when the worker last said so; zero if it has not.
	ReportedAt time.Time
}

// Conns reaches workers' live connections: *gateway.Registry.
type Conns interface {
	Updates(workerID string) (connected, supported bool)
	// SendConn queues msg and names the connection it went on.
	SendConn(workerID string, msg *workerv1.ControlPlaneMessage) (gateway.ConnID, error)
}

// OwnerCheck returns an error wrapping store.ErrNotFound unless the worker
// belongs to the account.
type OwnerCheck func(ctx context.Context, workerID, accountID string) error

// Recorder appends the ledger event for a command the owner gave, before it
// is sent. A failure means nothing was sent.
type Recorder func(ctx context.Context, workerID, accountID, requestID string, mode Mode) error

// Service relays update commands and remembers each connected worker's latest
// status.
type Service struct {
	conns   Conns
	owner   OwnerCheck
	record  Recorder
	timeout time.Duration
	now     func() time.Time
	log     *slog.Logger

	mu      sync.Mutex
	latest  map[string]reported // by worker
	waiting map[string]*waiter  // by request id
	busy    map[string]struct{} // workers with a command waiting
}

type reported struct {
	conn gateway.ConnID
	st   Info
}

type waiter struct {
	workerID string
	conn     gateway.ConnID
	answer   chan *workerv1.UpdateStatus
}

// New returns a Service. timeout zero means DefaultTimeout.
func New(owner OwnerCheck, record Recorder, conns Conns, timeout time.Duration, log *slog.Logger) *Service {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &Service{
		conns: conns, owner: owner, record: record, timeout: timeout, now: time.Now, log: log,
		latest: map[string]reported{}, waiting: map[string]*waiter{}, busy: map[string]struct{}{},
	}
}

// FromWorker takes a status a worker sent on connection conn (the gateway's
// UpdatesHandler).
func (s *Service) FromWorker(_ context.Context, conn gateway.ConnID, workerID string, st *workerv1.UpdateStatus) {
	info := infoOf(st, s.now())
	s.mu.Lock()
	s.latest[workerID] = reported{conn: conn, st: info}
	w := s.waiting[st.GetRequestId()]
	// The gateway routes only the worker's current connection, so a worker
	// match is enough.
	if st.GetRequestId() != "" && w != nil && w.workerID == workerID {
		delete(s.waiting, st.GetRequestId())
	} else {
		w = nil
	}
	s.mu.Unlock()
	if w != nil {
		w.answer <- st // buffered: never blocks
	}
}

// ConnGone forgets what connection conn reported and ends the commands that
// were waiting on it (the gateway's UpdatesHandler).
func (s *Service) ConnGone(_ context.Context, conn gateway.ConnID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, r := range s.latest {
		if r.conn == conn {
			delete(s.latest, id)
		}
	}
	for id, w := range s.waiting {
		if w.conn == conn {
			delete(s.waiting, id)
			close(w.answer)
		}
	}
}

// Info is the worker's update state; nil while the worker is offline. A
// connected worker that has not reported, or that cannot, is StateUnknown.
func (s *Service) Info(workerID string) *Info {
	connected, supported := s.conns.Updates(workerID)
	if !connected {
		return nil
	}
	if !supported {
		return &Info{Supported: false, State: StateUnknown}
	}
	s.mu.Lock()
	r, ok := s.latest[workerID]
	s.mu.Unlock()
	if !ok {
		return &Info{Supported: true, State: StateUnknown}
	}
	return &r.st
}

// Command asks the worker to check or install, and returns what the worker
// answers. The owner is checked first, the ledger records the command before
// it is sent, and one command per worker waits at a time.
func (s *Service) Command(ctx context.Context, accountID, workerID string, mode Mode) (Info, error) {
	if err := s.owner(ctx, workerID, accountID); err != nil {
		return Info{}, err
	}
	connected, supported := s.conns.Updates(workerID)
	switch {
	case !connected:
		return Info{}, ErrWorkerOffline
	case !supported:
		return Info{}, ErrNotSupported
	}
	s.mu.Lock()
	if _, taken := s.busy[workerID]; taken {
		s.mu.Unlock()
		return Info{}, ErrBusy
	}
	s.busy[workerID] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.busy, workerID)
		s.mu.Unlock()
	}()

	id := ids.New(ids.UpdateRequest)
	if err := s.record(ctx, workerID, accountID, id, mode); err != nil {
		return Info{}, err
	}
	// The command is sent and its waiter registered in one step under the
	// lock FromWorker and ConnGone take, so an answer cannot beat the waiter
	// and a connection that ends right after the send still ends the wait.
	// Sending only queues the frame; it does not wait on the network.
	w := &waiter{workerID: workerID, answer: make(chan *workerv1.UpdateStatus, 1)}
	s.mu.Lock()
	conn, err := s.conns.SendConn(workerID, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_UpdateCommand{
		UpdateCommand: &workerv1.UpdateCommand{RequestId: id, Mode: modeProto(mode)},
	}})
	if err == nil {
		w.conn = conn
		s.waiting[id] = w
	}
	s.mu.Unlock()
	drop := func() {
		s.mu.Lock()
		delete(s.waiting, id)
		s.mu.Unlock()
	}
	if err != nil {
		switch {
		case errors.Is(err, gateway.ErrWorkerOffline):
			return Info{}, ErrWorkerOffline
		case errors.Is(err, gateway.ErrFeatureNotNegotiated):
			return Info{}, ErrNotSupported
		case errors.Is(err, gateway.ErrQueueFull):
			return Info{}, ErrQueueFull
		}
		return Info{}, err
	}

	timer := time.NewTimer(s.timeout)
	defer timer.Stop()
	select {
	case st, ok := <-w.answer:
		if !ok {
			return Info{}, ErrWorkerOffline // the connection ended first
		}
		return infoOf(st, s.now()), nil
	case <-timer.C:
		drop()
		return Info{}, ErrTimeout
	case <-ctx.Done():
		drop()
		return Info{}, ctx.Err()
	}
}

func modeProto(m Mode) workerv1.UpdateCommand_Mode {
	if m == Install {
		return workerv1.UpdateCommand_MODE_INSTALL
	}
	return workerv1.UpdateCommand_MODE_CHECK
}

func infoOf(st *workerv1.UpdateStatus, at time.Time) Info {
	return Info{
		Supported: true, State: stateOf(st.GetState()),
		CurrentVersion: clip(st.GetCurrentVersion(), 64), OfferedVersion: clip(st.GetOfferedVersion(), 64),
		Reason: clip(st.GetReason(), maxReasonRunes), AutoUpdate: st.GetAutoUpdate(), ReportedAt: at,
	}
}

// clip keeps the first n runes of s, valid UTF-8.
func clip(s string, n int) string {
	if !utf8.ValidString(s) {
		s = string([]rune(s))
	}
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

func stateOf(s workerv1.UpdateStatus_State) State {
	switch s {
	case workerv1.UpdateStatus_STATE_UP_TO_DATE:
		return StateUpToDate
	case workerv1.UpdateStatus_STATE_PENDING:
		return StatePending
	case workerv1.UpdateStatus_STATE_WAITING_FOR_RUN:
		return StateWaitingForRun
	case workerv1.UpdateStatus_STATE_AUTO_UPDATE_OFF:
		return StateAutoUpdateOff
	case workerv1.UpdateStatus_STATE_NOT_WRITABLE:
		return StateNotWritable
	case workerv1.UpdateStatus_STATE_FAILED_HERE:
		return StateFailedHere
	case workerv1.UpdateStatus_STATE_DOWNLOADING:
		return StateDownloading
	case workerv1.UpdateStatus_STATE_RESTARTING:
		return StateRestarting
	case workerv1.UpdateStatus_STATE_DEV_BUILD:
		return StateDevBuild
	case workerv1.UpdateStatus_STATE_NO_RELEASE_KEY:
		return StateNoReleaseKey
	case workerv1.UpdateStatus_STATE_ERROR:
		return StateError
	}
	return StateUnknown // a state from a newer worker
}
