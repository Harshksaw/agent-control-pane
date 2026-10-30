package daemon

import (
	"log/slog"
	"sync"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
)

// Why a restart is refused, in words for the owner (D-057).
const (
	reasonRunActive = "a run is active"
	reasonUpdating  = "an update is being installed"
)

// restartControl answers the dashboard's Restart worker (D-057). It refuses
// while a supervised run is active or an update is being put in place, and
// otherwise accepts. The restart begins only once the acceptance is on the
// wire (Written), so the control plane hears it before the connection
// closes. It follows only connections whose welcome lists worker_restart.
type restartControl struct {
	// busy reports a supervised run; updating an update being downloaded or
	// swapped in. Either may be nil.
	busy, updating func() bool
	// restart stops the worker so that main re-execs it.
	restart func()
	log     *slog.Logger

	mu   sync.Mutex
	send func(*workerv1.WorkerMessage) bool
	// accepted is the request whose acceptance is waiting to be written.
	accepted string
}

func (c *restartControl) Connected(_ []string, send func(*workerv1.WorkerMessage) bool) {
	c.mu.Lock()
	c.send = send
	c.mu.Unlock()
}

// Disconnected forgets an acceptance not yet written: the control plane
// never heard it, so the worker does not restart.
func (c *restartControl) Disconnected() {
	c.mu.Lock()
	c.send, c.accepted = nil, ""
	c.mu.Unlock()
}

// Handle answers a WorkerRestart. It never restarts by itself: Written does,
// once the acceptance has been sent.
func (c *restartControl) Handle(msg *workerv1.ControlPlaneMessage) {
	req := msg.GetWorkerRestart()
	if req == nil {
		return
	}
	reply := &workerv1.WorkerRestartReply{RequestId: req.GetRequestId(), Accepted: true}
	switch {
	case c.busy != nil && c.busy():
		reply.Accepted, reply.Reason = false, reasonRunActive
	case c.updating != nil && c.updating():
		reply.Accepted, reply.Reason = false, reasonUpdating
	}
	c.mu.Lock()
	send := c.send
	if send != nil && reply.Accepted {
		// Before the send: the writer may finish with it before send returns.
		c.accepted = reply.GetRequestId()
	}
	c.mu.Unlock()
	if send == nil {
		return
	}
	if !send(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_WorkerRestartReply{WorkerRestartReply: reply}}) {
		// Never queued, so never written: the control plane times out and
		// the owner may ask again.
		c.mu.Lock()
		if c.accepted == reply.GetRequestId() {
			c.accepted = ""
		}
		c.mu.Unlock()
		c.log.Warn("restart request not answered: the outbound queue is full", slog.String("request_id", reply.GetRequestId()))
		return
	}
	if !reply.Accepted {
		c.log.Info("restart refused", slog.String("request_id", reply.GetRequestId()), slog.String("reason", reply.GetReason()))
	}
}

// Written runs after the connection has written reply. An acceptance it is
// waiting for starts the restart.
func (c *restartControl) Written(reply *workerv1.WorkerRestartReply) {
	c.mu.Lock()
	start := reply.GetAccepted() && c.accepted != "" && reply.GetRequestId() == c.accepted
	if start {
		c.accepted = ""
	}
	c.mu.Unlock()
	if start {
		c.log.Info("restarting at the owner's request; agents keep running in tmux", slog.String("request_id", reply.GetRequestId()))
		c.restart()
	}
}
