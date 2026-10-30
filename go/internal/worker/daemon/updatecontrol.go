package daemon

import (
	"errors"
	"log/slog"
	"sync"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/update"
)

// maxReasonBytes caps the words an UpdateStatus carries.
const maxReasonBytes = 512

// updateControl answers the dashboard's Check for update, Update now (D-056)
// and auto-update switch (D-057), and reports the updater's status on the
// connection. It follows only connections whose welcome lists
// update_control.
type updateControl struct {
	u   *update.Updater
	log *slog.Logger

	mu   sync.Mutex
	send func(*workerv1.WorkerMessage) bool
}

func newUpdateControl(u *update.Updater, log *slog.Logger) *updateControl {
	c := &updateControl{u: u, log: log}
	u.Watch(func(s update.Status) { c.push("", s) })
	return c
}

// Connected sends the current status once, so the dashboard is right
// without a click.
func (c *updateControl) Connected(_ []string, send func(*workerv1.WorkerMessage) bool) {
	c.mu.Lock()
	c.send = send
	c.mu.Unlock()
	c.push("", c.u.Status())
}

func (c *updateControl) Disconnected() {
	c.mu.Lock()
	c.send = nil
	c.mu.Unlock()
}

// Handle runs an UpdateCommand and answers it with the status that follows.
// It returns at once: an install runs in the background and reports its
// progress through the watcher. The auto-update switch (D-057) answers with
// the setting unchanged when RO_AUTO_UPDATE=off locks it, or when it cannot
// be saved; the status says which.
func (c *updateControl) Handle(msg *workerv1.ControlPlaneMessage) {
	cmd := msg.GetUpdateCommand()
	if cmd == nil {
		return
	}
	switch mode := cmd.GetMode(); mode {
	case workerv1.UpdateCommand_MODE_AUTO_UPDATE_ON, workerv1.UpdateCommand_MODE_AUTO_UPDATE_OFF:
		err := c.u.SetAutoUpdate(mode == workerv1.UpdateCommand_MODE_AUTO_UPDATE_ON)
		if err != nil && !errors.Is(err, update.ErrAutoUpdateLocked) {
			c.log.Error("auto-update setting not changed", slog.Any("error", err))
		}
	default:
		c.u.Recheck(mode == workerv1.UpdateCommand_MODE_INSTALL)
	}
	c.push(cmd.GetRequestId(), c.u.Status())
}

// push sends s on the current connection, if there is one. A full queue
// drops it: the next change or command reports again.
func (c *updateControl) push(requestID string, s update.Status) {
	c.mu.Lock()
	send := c.send
	c.mu.Unlock()
	if send == nil {
		return
	}
	send(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_UpdateStatus{UpdateStatus: statusProto(requestID, s)}})
}

func statusProto(requestID string, s update.Status) *workerv1.UpdateStatus {
	reason := s.Reason
	if len(reason) > maxReasonBytes {
		reason = reason[:maxReasonBytes]
	}
	return &workerv1.UpdateStatus{
		RequestId: requestID, State: stateProto(s.Phase),
		CurrentVersion: s.Current, OfferedVersion: s.Offered,
		Reason: reason, AutoUpdate: s.AutoUpdate, AutoUpdateLocked: s.AutoUpdateLocked,
	}
}

func stateProto(p update.Phase) workerv1.UpdateStatus_State {
	switch p {
	case update.PhaseUpToDate:
		return workerv1.UpdateStatus_STATE_UP_TO_DATE
	case update.PhasePending:
		return workerv1.UpdateStatus_STATE_PENDING
	case update.PhaseWaitingForRun:
		return workerv1.UpdateStatus_STATE_WAITING_FOR_RUN
	case update.PhaseAutoUpdateOff:
		return workerv1.UpdateStatus_STATE_AUTO_UPDATE_OFF
	case update.PhaseNotWritable:
		return workerv1.UpdateStatus_STATE_NOT_WRITABLE
	case update.PhaseFailedHere:
		return workerv1.UpdateStatus_STATE_FAILED_HERE
	case update.PhaseDownloading:
		return workerv1.UpdateStatus_STATE_DOWNLOADING
	case update.PhaseRestarting:
		return workerv1.UpdateStatus_STATE_RESTARTING
	case update.PhaseDevBuild:
		return workerv1.UpdateStatus_STATE_DEV_BUILD
	case update.PhaseNoReleaseKey:
		return workerv1.UpdateStatus_STATE_NO_RELEASE_KEY
	}
	return workerv1.UpdateStatus_STATE_ERROR
}
