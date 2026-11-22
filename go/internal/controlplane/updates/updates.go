// Package updates lets the owner ask a worker, from the dashboard, to look
// for an update or to install one (D-056). The control plane relays one small
// command and shows the worker's own report; it never sends a binary, a URL or
// a version. The worker updates only to the release the control plane
// offers in its welcome, verifies the signature itself, and still refuses a
// downgrade, a development build and a release that failed here (D-033).
//
// The same relay turns a worker's auto-update on and off and asks it to
// restart (D-057). The setting lives on the worker; RO_AUTO_UPDATE=off on
// the machine locks it off, and the worker says so. A restart re-execs the
// binary already on the worker's disk, at most once a minute per worker.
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
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
)

// Errors from Command. A store.ErrNotFound means an unknown worker, or
// another account's.
var (
	ErrWorkerOffline = errors.New("the worker is not connected")
	ErrNotSupported  = errors.New("this worker cannot be updated from the dashboard; update it on its machine once, and it can after that")
	ErrBusy          = errors.New("an update request to this worker is already waiting for its answer")
	ErrTimeout       = errors.New("the worker did not answer in time")
	ErrQueueFull     = errors.New("the worker's connection is not keeping up; try again")
	// ErrSettingNotSupported: the worker predates the auto-update switch.
	ErrSettingNotSupported = errors.New("this worker cannot change auto-update from the dashboard; update this worker first")
	// ErrLocked: RO_AUTO_UPDATE=off on the machine, which the dashboard
	// cannot override.
	ErrLocked = errors.New("auto-update is turned off on the machine (RO_AUTO_UPDATE=off), which the dashboard cannot change")
	// ErrNotSaved: the worker answered with its setting unchanged; it could
	// not save it, and its log says why.
	ErrNotSaved = errors.New("the worker could not save the auto-update setting; its log says why")
	// ErrRestartNotSupported: the worker cannot restart itself (an older
	// worker, or one where the service manager must restart it).
	ErrRestartNotSupported = errors.New("this worker cannot be restarted from the dashboard; update it, or restart it on its machine")
	// ErrTooSoon: a restart was asked for less than RestartEvery ago.
	ErrTooSoon = errors.New("this worker was asked to restart less than a minute ago; wait a moment")
)

// RefusedError is a worker's refusal to restart, with its reason, such as "a
// run is active".
type RefusedError struct{ Reason string }

func (e *RefusedError) Error() string { return "the worker refused to restart: " + e.Reason }

// DefaultTimeout bounds a command, from sending it to the worker's answer.
const DefaultTimeout = 10 * time.Second

// RestartEvery is the least time between two restarts of one worker, so a
// script or a double-click cannot put a worker into a loop (D-057).
const RestartEvery = time.Minute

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
	// AutoUpdateOn and AutoUpdateOff change the worker's own setting
	// (D-057).
	AutoUpdateOn
	AutoUpdateOff
	// Restart asks the worker to restart (D-057). It is not an
	// UpdateCommand; Recorder records it like one.
	Restart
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
	// AutoUpdateLocked is true when RO_AUTO_UPDATE=off is set on the
	// machine, so the switch cannot turn auto-update on (D-057).
	AutoUpdateLocked bool
	// CanSetAutoUpdate and CanRestart say whether the worker's connection
	// negotiated the auto-update switch and Restart worker (D-057). Set by
	// Info, from the connection, not by the worker's report.
	CanSetAutoUpdate bool
	CanRestart       bool
	// ReportedAt is when the worker last said so; zero if it has not.
	ReportedAt time.Time
}

// Conns reaches workers' live connections: *gateway.Registry.
type Conns interface {
	// Controls reports whether the worker is connected and which worker
	// controls its connection negotiated.
	Controls(workerID string) (connected bool, c gateway.Controls)
	// SendConn queues msg and names the connection it went on.
	SendConn(workerID string, msg *workerv1.ControlPlaneMessage) (gateway.ConnID, error)
}

// OwnerCheck returns an error wrapping store.ErrNotFound unless the worker
// belongs to the account.
type OwnerCheck func(ctx context.Context, workerID, accountID string) error

// Recorder appends a ledger event about a worker, with the account and the
// request id and extra in its payload: workers.Service.RecordWorkerControl.
type Recorder func(ctx context.Context, workerID, accountID, requestID string, typ events.Type, extra map[string]any) error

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
	// restarting holds the restart waiters, by request id; restarted when
	// each worker was last asked to restart, for RestartEvery.
	restarting map[string]*restartWaiter
	restarted  map[string]time.Time
	// Install CodeBurn (D-088): each connected worker's latest status, the
	// requests waiting for an answer, and who asked for each install, for
	// the event that records its end.
	readerLatest   map[string]readerReported
	readerWaiting  map[string]*readerWaiter
	readerAccounts map[string]readerAccount
}

type restartWaiter struct {
	workerID string
	conn     gateway.ConnID
	answer   chan *workerv1.WorkerRestartReply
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
		restarting: map[string]*restartWaiter{}, restarted: map[string]time.Time{},
		readerLatest: map[string]readerReported{}, readerWaiting: map[string]*readerWaiter{},
		readerAccounts: map[string]readerAccount{},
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
	for id, w := range s.restarting {
		if w.conn == conn {
			delete(s.restarting, id)
			close(w.answer)
		}
	}
	s.readerGone(conn)
}

// RestartReply takes a worker's answer to a restart request, sent on
// connection conn (the gateway's UpdatesHandler).
func (s *Service) RestartReply(_ context.Context, conn gateway.ConnID, workerID string, r *workerv1.WorkerRestartReply) {
	s.mu.Lock()
	w := s.restarting[r.GetRequestId()]
	if w != nil && w.workerID == workerID && w.conn == conn {
		delete(s.restarting, r.GetRequestId())
	} else {
		w = nil
	}
	s.mu.Unlock()
	if w != nil {
		w.answer <- r // buffered: never blocks
	}
}

// Info is the worker's update state; nil while the worker is offline. A
// connected worker that has not reported, or that cannot, is StateUnknown.
func (s *Service) Info(workerID string) *Info {
	connected, c := s.conns.Controls(workerID)
	if !connected {
		return nil
	}
	if !c.Updates {
		return withControls(Info{Supported: false, State: StateUnknown}, c)
	}
	s.mu.Lock()
	r, ok := s.latest[workerID]
	s.mu.Unlock()
	if !ok {
		return withControls(Info{Supported: true, State: StateUnknown}, c)
	}
	return withControls(r.st, c)
}

func withControls(i Info, c gateway.Controls) *Info {
	i.CanSetAutoUpdate, i.CanRestart = c.AutoUpdateSetting, c.Restart
	return &i
}

// Command asks the worker to check, install, or turn auto-update on or off,
// and returns what the worker answers. The owner is checked first, the
// ledger records the command before it is sent (and, for the switch, the
// worker's answer once it comes), and one command per worker waits at a
// time. The switch answers ErrLocked when RO_AUTO_UPDATE=off
// holds the worker, with the worker's state.
func (s *Service) Command(ctx context.Context, accountID, workerID string, mode Mode) (Info, error) {
	if mode == Restart {
		return Info{}, errors.New("updates: a restart is not an update command; use Restart")
	}
	if err := s.owner(ctx, workerID, accountID); err != nil {
		return Info{}, err
	}
	connected, c := s.conns.Controls(workerID)
	setting := mode == AutoUpdateOn || mode == AutoUpdateOff
	switch {
	case !connected:
		return Info{}, ErrWorkerOffline
	case !c.Updates:
		return Info{}, ErrNotSupported
	case setting && !c.AutoUpdateSetting:
		return Info{}, ErrSettingNotSupported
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
	if err := s.recordRequest(ctx, workerID, accountID, id, mode); err != nil {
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
		case errors.Is(err, gateway.ErrFeatureNotNegotiated) && setting:
			return Info{}, ErrSettingNotSupported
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
		info := *withControls(infoOf(st, s.now()), c)
		if setting {
			s.recordSwitch(ctx, workerID, accountID, id, mode == AutoUpdateOn, st)
		}
		switch {
		case !setting:
		case st.GetAutoUpdateLocked():
			return info, ErrLocked
		case st.GetAutoUpdate() != (mode == AutoUpdateOn):
			return info, ErrNotSaved
		}
		return info, nil
	case <-timer.C:
		drop()
		return Info{}, ErrTimeout
	case <-ctx.Done():
		drop()
		return Info{}, ctx.Err()
	}
}

// Restart asks the worker to restart, and returns the request id once the
// worker has accepted (D-057). The owner is checked first, and the ledger
// records the request before it is sent. A worker refuses during a
// supervised run (a *RefusedError with its reason). A worker is asked at
// most once per RestartEvery (ErrTooSoon); a refusal, or a request that
// never reached the worker, does not count.
func (s *Service) Restart(ctx context.Context, accountID, workerID string) (string, error) {
	if err := s.owner(ctx, workerID, accountID); err != nil {
		return "", err
	}
	connected, c := s.conns.Controls(workerID)
	switch {
	case !connected:
		return "", ErrWorkerOffline
	case !c.Restart:
		return "", ErrRestartNotSupported
	}
	// The slot is taken before anything is sent, so two clicks cannot both
	// get through; giveBack returns it when this request did not restart
	// the worker.
	now := s.now()
	s.mu.Lock()
	for id, at := range s.restarted {
		if now.Sub(at) >= RestartEvery {
			delete(s.restarted, id)
		}
	}
	if _, recent := s.restarted[workerID]; recent {
		s.mu.Unlock()
		return "", ErrTooSoon
	}
	s.restarted[workerID] = now
	s.mu.Unlock()
	giveBack := func() {
		s.mu.Lock()
		if s.restarted[workerID].Equal(now) {
			delete(s.restarted, workerID)
		}
		s.mu.Unlock()
	}

	id := ids.New(ids.UpdateRequest)
	if err := s.recordRequest(ctx, workerID, accountID, id, Restart); err != nil {
		giveBack()
		return "", err
	}
	// Sent and registered in one step, as in Command.
	w := &restartWaiter{workerID: workerID, answer: make(chan *workerv1.WorkerRestartReply, 1)}
	s.mu.Lock()
	conn, err := s.conns.SendConn(workerID, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_WorkerRestart{
		WorkerRestart: &workerv1.WorkerRestart{RequestId: id},
	}})
	if err == nil {
		w.conn = conn
		s.restarting[id] = w
	}
	s.mu.Unlock()
	if err != nil {
		giveBack()
		switch {
		case errors.Is(err, gateway.ErrWorkerOffline):
			return "", ErrWorkerOffline
		case errors.Is(err, gateway.ErrFeatureNotNegotiated):
			return "", ErrRestartNotSupported
		case errors.Is(err, gateway.ErrQueueFull):
			return "", ErrQueueFull
		}
		return "", err
	}
	drop := func() {
		s.mu.Lock()
		delete(s.restarting, id)
		s.mu.Unlock()
	}

	// A timeout or a browser that went away keeps the slot taken: the
	// worker may be restarting all the same.
	timer := time.NewTimer(s.timeout)
	defer timer.Stop()
	select {
	case r, ok := <-w.answer:
		switch {
		case !ok:
			giveBack()
			return "", ErrWorkerOffline // the connection ended without an answer
		case !r.GetAccepted():
			giveBack()
			return "", &RefusedError{Reason: clip(r.GetReason(), maxReasonRunes)}
		}
		s.log.Info("worker accepted a restart", slog.String(logging.WorkerID, workerID), slog.String("request_id", id))
		return id, nil
	case <-timer.C:
		drop()
		return "", ErrTimeout
	case <-ctx.Done():
		drop()
		return "", ctx.Err()
	}
}

func modeProto(m Mode) workerv1.UpdateCommand_Mode {
	switch m {
	case Install:
		return workerv1.UpdateCommand_MODE_INSTALL
	case AutoUpdateOn:
		return workerv1.UpdateCommand_MODE_AUTO_UPDATE_ON
	case AutoUpdateOff:
		return workerv1.UpdateCommand_MODE_AUTO_UPDATE_OFF
	}
	return workerv1.UpdateCommand_MODE_CHECK
}

// recordRequest records what the owner asked for, before it is sent. A
// failure means nothing is sent.
func (s *Service) recordRequest(ctx context.Context, workerID, accountID, requestID string, mode Mode) error {
	typ, extra := EventFor(mode)
	return s.record(ctx, workerID, accountID, requestID, typ, extra)
}

// recordSwitch records the worker's answer to the auto-update switch:
// worker.auto_update_changed with the setting the worker reports, what was
// asked, and whether the machine locked it. The worker has acted whether or
// not the ledger takes it, so a failure is logged and the answer stands.
func (s *Service) recordSwitch(ctx context.Context, workerID, accountID, requestID string, requested bool, st *workerv1.UpdateStatus) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.timeout)
	defer cancel()
	err := s.record(ctx, workerID, accountID, requestID, events.WorkerAutoUpdateChanged, map[string]any{
		"enabled": st.GetAutoUpdate(), "requested": requested, "locked": st.GetAutoUpdateLocked(),
	})
	if err != nil {
		s.log.Error("the worker's auto-update answer was not recorded", slog.String(logging.WorkerID, workerID),
			slog.String("request_id", requestID), slog.Any("error", err))
	}
}

// EventFor is the ledger event recorded for mode before the command is sent,
// and what its payload holds beyond the account and the request id:
// worker.update_checked, worker.update_requested (D-056),
// worker.auto_update_requested with requested, or worker.restart_requested
// (D-057). The switch's answer is recorded apart, as
// worker.auto_update_changed.
func EventFor(mode Mode) (events.Type, map[string]any) {
	switch mode {
	case Install:
		return events.WorkerUpdateRequested, nil
	case AutoUpdateOn, AutoUpdateOff:
		return events.WorkerAutoUpdateRequested, map[string]any{"requested": mode == AutoUpdateOn}
	case Restart:
		return events.WorkerRestartRequested, nil
	}
	return events.WorkerUpdateChecked, nil
}

func infoOf(st *workerv1.UpdateStatus, at time.Time) Info {
	return Info{
		Supported: true, State: stateOf(st.GetState()),
		CurrentVersion: clip(st.GetCurrentVersion(), 64), OfferedVersion: clip(st.GetOfferedVersion(), 64),
		Reason: clip(st.GetReason(), maxReasonRunes), AutoUpdate: st.GetAutoUpdate(),
		AutoUpdateLocked: st.GetAutoUpdateLocked(), ReportedAt: at,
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
