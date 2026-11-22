package updates

import (
	"context"
	"errors"
	"log/slog"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
)

// Install CodeBurn from the dashboard (D-088). The owner asks; the worker
// answers at once whether it took the request (it checks npm and the
// installed version first), runs npm on its own, and reports the end. The
// worker's status is held in memory, like its update status, and forgotten
// with its connection; the worker reports again on the next one.

// ErrReaderNotSupported: the worker's connection did not negotiate
// usage_reader_install (an older worker, or one that does not read plan
// windows with CodeBurn).
var ErrReaderNotSupported = errors.New("this worker cannot install CodeBurn from the dashboard; update it, or install CodeBurn on its machine")

// ReaderInstallRefusedError is a worker's refusal to install CodeBurn, with
// its reason, such as "npm is not on this machine's PATH".
type ReaderInstallRefusedError struct{ Reason string }

func (e *ReaderInstallRefusedError) Error() string {
	return "the worker did not install CodeBurn: " + e.Reason
}

// readerAnswerTimeout bounds the wait for the worker's answer: it runs
// `codeburn --version` (at most 15 s) before it answers.
const readerAnswerTimeout = 25 * time.Second

// readerAccountTTL bounds how long the account behind an install is kept
// for the event that records its end.
const readerAccountTTL = time.Hour

// ReaderState is where the worker stands on installing CodeBurn.
type ReaderState string

// The states the API shows.
const (
	ReaderIdle       ReaderState = "idle"
	ReaderInstalling ReaderState = "installing"
	ReaderInstalled  ReaderState = "installed"
	ReaderFailed     ReaderState = "failed"
	ReaderUnknown    ReaderState = "unknown"
)

// ReaderInfo is the worker read model's usage_reader (D-088).
type ReaderInfo struct {
	State            ReaderState
	InstalledVersion string
	OfferedVersion   string
	NpmAvailable     bool
	Reason           string
	ReportedAt       time.Time
}

type readerReported struct {
	conn gateway.ConnID
	info ReaderInfo
}

type readerWaiter struct {
	workerID string
	conn     gateway.ConnID
	answer   chan *workerv1.UsageReaderStatus
}

type readerAccount struct {
	accountID string
	at        time.Time
}

// UsageReaderStatus takes where a worker stands on CodeBurn, sent on
// connection conn (the gateway's UpdatesHandler). An answer goes to the
// request waiting for it; the end of an install asked for since this control
// plane started is recorded in the ledger, once.
func (s *Service) UsageReaderStatus(_ context.Context, conn gateway.ConnID, workerID string, st *workerv1.UsageReaderStatus) {
	info := readerInfoOf(st, s.now())
	id := st.GetRequestId()
	s.mu.Lock()
	var w *readerWaiter
	var ended *readerAccount
	if cand := s.readerWaiting[id]; id != "" && cand != nil && cand.workerID == workerID {
		w = cand
		delete(s.readerWaiting, id)
	}
	// A refusal answers its request and changes nothing on the worker: its
	// reason goes to the owner who asked, not into the status.
	if w == nil || st.GetAccepted() {
		s.readerLatest[workerID] = readerReported{conn: conn, info: info}
	}
	if id != "" && w == nil {
		if info.State == ReaderInstalled || info.State == ReaderFailed {
			if a, ok := s.readerAccounts[id]; ok {
				ended = &a
				delete(s.readerAccounts, id)
			}
		}
	}
	s.mu.Unlock()
	if w != nil {
		w.answer <- st // buffered: never blocks
	}
	if ended != nil {
		// Called from the connection's read loop: the ledger write must not
		// hold it up.
		go s.recordReaderEnd(workerID, ended.accountID, id, info.State)
	}
}

// Reader is the worker's CodeBurn status for its read model; nil while the
// worker is offline or when its connection cannot install CodeBurn. A
// connected worker that has not reported yet is ReaderUnknown.
func (s *Service) Reader(workerID string) *ReaderInfo {
	connected, c := s.conns.Controls(workerID)
	if !connected || !c.UsageReaderInstall {
		return nil
	}
	s.mu.Lock()
	r, ok := s.readerLatest[workerID]
	s.mu.Unlock()
	if !ok {
		return &ReaderInfo{State: ReaderUnknown}
	}
	info := r.info
	return &info
}

// InstallUsageReader asks the worker to install CodeBurn, and returns the
// request id once the worker has taken the request. The owner is checked
// first, and the ledger records the request before it is sent. The worker
// refuses (a *ReaderInstallRefusedError with its reason) when npm is
// missing, the version is already there, or an install is running.
func (s *Service) InstallUsageReader(ctx context.Context, accountID, workerID string) (string, error) {
	if err := s.owner(ctx, workerID, accountID); err != nil {
		return "", err
	}
	connected, c := s.conns.Controls(workerID)
	switch {
	case !connected:
		return "", ErrWorkerOffline
	case !c.UsageReaderInstall:
		return "", ErrReaderNotSupported
	}
	s.mu.Lock()
	offered := s.readerLatest[workerID].info.OfferedVersion
	s.mu.Unlock()

	id := ids.New(ids.UpdateRequest)
	extra := map[string]any{}
	if offered != "" {
		extra["version"] = offered
	}
	if err := s.record(ctx, workerID, accountID, id, events.WorkerUsageReaderInstallRequested, extra); err != nil {
		return "", err
	}
	// Sent and registered in one step, as in Restart.
	w := &readerWaiter{workerID: workerID, answer: make(chan *workerv1.UsageReaderStatus, 1)}
	s.mu.Lock()
	conn, err := s.conns.SendConn(workerID, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_UsageReaderInstall{
		UsageReaderInstall: &workerv1.UsageReaderInstall{RequestId: id},
	}})
	if err == nil {
		w.conn = conn
		s.readerWaiting[id] = w
		now := s.now()
		for k, a := range s.readerAccounts {
			if now.Sub(a.at) > readerAccountTTL {
				delete(s.readerAccounts, k)
			}
		}
		s.readerAccounts[id] = readerAccount{accountID: accountID, at: now}
	}
	s.mu.Unlock()
	if err != nil {
		switch {
		case errors.Is(err, gateway.ErrWorkerOffline):
			return "", ErrWorkerOffline
		case errors.Is(err, gateway.ErrFeatureNotNegotiated):
			return "", ErrReaderNotSupported
		case errors.Is(err, gateway.ErrQueueFull):
			return "", ErrQueueFull
		}
		return "", err
	}
	drop := func() {
		s.mu.Lock()
		delete(s.readerWaiting, id)
		s.mu.Unlock()
	}
	forget := func() {
		s.mu.Lock()
		delete(s.readerAccounts, id)
		s.mu.Unlock()
	}

	wait := max(s.timeout, readerAnswerTimeout)
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case st, ok := <-w.answer:
		switch {
		case !ok:
			forget()
			return "", ErrWorkerOffline // the connection ended without an answer
		case !st.GetAccepted():
			forget()
			return "", &ReaderInstallRefusedError{Reason: clip(st.GetReason(), maxReasonRunes)}
		}
		s.log.Info("worker started installing CodeBurn", slog.String(logging.WorkerID, workerID), slog.String("request_id", id))
		return id, nil
	case <-timer.C:
		drop()
		return "", ErrTimeout
	case <-ctx.Done():
		drop()
		return "", ctx.Err()
	}
}

// recordReaderEnd records worker.usage_reader_install_ended. The worker has
// acted whether or not the ledger takes it, so a failure is logged.
func (s *Service) recordReaderEnd(workerID, accountID, requestID string, state ReaderState) {
	ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
	defer cancel()
	err := s.record(ctx, workerID, accountID, requestID, events.WorkerUsageReaderInstallEnded, map[string]any{"outcome": string(state)})
	if err != nil {
		s.log.Error("the end of a CodeBurn install was not recorded", slog.String(logging.WorkerID, workerID),
			slog.String("request_id", requestID), slog.Any("error", err))
	}
}

// readerGone forgets what connection conn reported and ends the install
// requests waiting on it. Called with s.mu held, from ConnGone.
func (s *Service) readerGone(conn gateway.ConnID) {
	for id, r := range s.readerLatest {
		if r.conn == conn {
			delete(s.readerLatest, id)
		}
	}
	for id, w := range s.readerWaiting {
		if w.conn == conn {
			delete(s.readerWaiting, id)
			close(w.answer)
		}
	}
}

func readerInfoOf(st *workerv1.UsageReaderStatus, at time.Time) ReaderInfo {
	return ReaderInfo{
		State:            readerStateOf(st.GetState()),
		InstalledVersion: clip(st.GetInstalledVersion(), 64),
		OfferedVersion:   clip(st.GetOfferedVersion(), 64),
		NpmAvailable:     st.GetNpmAvailable(),
		Reason:           failedReason(st),
		ReportedAt:       at,
	}
}

// failedReason is the status's reason when the last install failed; any
// other state has none to show.
func failedReason(st *workerv1.UsageReaderStatus) string {
	if st.GetState() != workerv1.UsageReaderStatus_STATE_FAILED {
		return ""
	}
	return clip(st.GetReason(), maxReasonRunes)
}

func readerStateOf(s workerv1.UsageReaderStatus_State) ReaderState {
	switch s {
	case workerv1.UsageReaderStatus_STATE_IDLE:
		return ReaderIdle
	case workerv1.UsageReaderStatus_STATE_INSTALLING:
		return ReaderInstalling
	case workerv1.UsageReaderStatus_STATE_INSTALLED:
		return ReaderInstalled
	case workerv1.UsageReaderStatus_STATE_FAILED:
		return ReaderFailed
	}
	return ReaderUnknown // a state from a newer worker
}
