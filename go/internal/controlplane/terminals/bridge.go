package terminals

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"

	"github.com/coder/websocket"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
)

// ErrSessionEnded means the session's agent has exited, so input has nowhere
// to go.
var ErrSessionEnded = errors.New("terminal session has ended")

// errAssignmentPending means the worker has announced the session but has
// not yet been told its id.
var errAssignmentPending = errors.New("terminal session assignment is pending")

// maxInputChunk caps the payload of one SessionInput, like output chunks, so
// a large paste still fits in workerws.MaxFrameBytes.
const maxInputChunk = 32 << 10

// Bridge joins browser viewers to workers. As the gateway's SessionHandler it
// receives each worker's session messages and fans them out through the hub;
// the stream endpoint calls it to send attach, input and resize to a worker.
//
// It remembers which worker each session was assigned to on that worker's
// current connection. Only that worker's messages reach the session's
// viewers, and input is forwarded only while the session is assigned.
//
// An assignment is pending from a successful Announce until Assigned runs.
// The gateway queues the SessionAssigned reply in between, so a tab that
// opens in that gap (discovery already lists the session) must neither be
// told the worker is offline nor be attached ahead of the reply, which the
// worker would ignore; it waits, and Assigned attaches it.
//
// The gap starts before Announce returns: the session's row is written, and
// listed, while the store call is still running. A tab that opens while its
// worker is announcing also waits. When the worker's last announce settles,
// each such tab whose session was not assigned to it is told it is offline.
type Bridge struct {
	svc      *Service
	hub      *Hub
	reg      *gateway.Registry
	log      *slog.Logger
	commands *Commands

	// mu guards the maps. Lock order: mu, then the hub's lock. Sends to
	// the registry never block, so they are safe while holding it.
	mu       sync.Mutex
	assigned map[string]assignment // session id -> holder, while its connection is live
	ended    map[string]struct{}   // sessions whose agent exited while this process ran

	announcing map[string]int                 // worker id -> announces in progress
	waiting    map[string]map[string]struct{} // worker id -> sessions with tabs that joined meanwhile
}

// assignment is the worker holding a session. ready is false while the
// SessionAssigned reply is still on its way to the worker.
type assignment struct {
	workerID string
	ready    bool
}

var _ gateway.SessionHandler = (*Bridge)(nil)

// NewBridge returns a Bridge.
func NewBridge(svc *Service, hub *Hub, reg *gateway.Registry, log *slog.Logger) *Bridge {
	return &Bridge{
		svc: svc, hub: hub, reg: reg, log: log, commands: newCommands(svc, reg, log),
		assigned: make(map[string]assignment), ended: make(map[string]struct{}),
		announcing: make(map[string]int), waiting: make(map[string]map[string]struct{}),
	}
}

// Commands starts and ends terminal sessions from the browser (D-035).
func (b *Bridge) Commands() *Commands { return b.commands }

// Announce answers a worker's SessionAnnounce. A session id in the reply
// makes the assignment pending until Assigned. Tabs that joined while it
// ran and are left without an assignment are told the worker is offline.
func (b *Bridge) Announce(ctx context.Context, workerID string, a *workerv1.SessionAnnounce) *workerv1.SessionAssigned {
	b.mu.Lock()
	b.announcing[workerID]++
	b.mu.Unlock()

	reply, replaced := b.svc.announce(ctx, workerID, a)

	// A session that this announce ended has ended, whether or not its own
	// exit report arrives: its viewers are told now. Only the service knows
	// which one it ended; the announce's claim alone decides nothing.
	if reply.GetSessionId() != "" {
		b.commands.announced(workerID, a.GetStartRequestId(), reply.GetSessionId())
	}
	if replaced != "" {
		b.commands.exited(workerID, replaced)
	}

	b.mu.Lock()
	if id := reply.GetSessionId(); id != "" {
		b.assigned[id] = assignment{workerID: workerID}
		delete(b.ended, id)
	}
	if replaced != "" {
		delete(b.assigned, replaced)
		b.ended[replaced] = struct{}{}
	}
	var offline []string
	if b.announcing[workerID]--; b.announcing[workerID] == 0 {
		delete(b.announcing, workerID)
		for id := range b.waiting[workerID] {
			if a, ok := b.assigned[id]; !ok || a.workerID != workerID {
				offline = append(offline, id)
			}
		}
		delete(b.waiting, workerID)
	}
	b.mu.Unlock()

	for _, id := range offline {
		b.hub.Broadcast(id, EncodeOffline())
	}
	if replaced != "" {
		if j, err := json.Marshal(statusJSON{State: stateExited}); err == nil {
			b.hub.Broadcast(replaced, EncodeStatus(j))
		}
	}
	return reply
}

// Assigned records that the worker's current connection holds the session,
// then re-attaches every viewer already waiting on it, each at its last
// size. A tab left open across a worker reconnect therefore redraws from a
// fresh snapshot with no action from the user.
func (b *Bridge) Assigned(_ context.Context, workerID, sessionID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.assigned[sessionID] = assignment{workerID: workerID, ready: true}
	delete(b.ended, sessionID)

	for _, v := range b.hub.Viewers(sessionID) {
		if err := b.attach(workerID, sessionID, v.ViewerID, v.Cols, v.Rows); err != nil {
			b.log.Warn("re-attach viewer", slog.String(logging.WorkerID, workerID),
				slog.String(logging.TerminalSessionID, sessionID), slog.Any("error", err))
		}
	}
}

// FromWorker routes SessionOutput, SessionSnapshot and SessionStatus to the
// session's viewers. A message about a session the worker does not hold is
// dropped. Commands takes refusals, project lists and Home commands.
func (b *Bridge) FromWorker(ctx context.Context, workerID string, msg *workerv1.WorkerMessage) {
	switch body := msg.GetBody().(type) {
	case *workerv1.WorkerMessage_SessionOutput:
		o := body.SessionOutput
		if b.holds(workerID, o.GetSessionId()) {
			b.hub.Broadcast(o.GetSessionId(), EncodeOutput(o.GetSeq(), o.GetData()))
		}
	case *workerv1.WorkerMessage_SessionSnapshot:
		s := body.SessionSnapshot
		// A snapshot goes only to the viewer that asked for it, and only if
		// that viewer watches this session.
		if b.holds(workerID, s.GetSessionId()) {
			b.hub.sendTo(s.GetSessionId(), s.GetViewerId(), EncodeSnapshot(s.GetData(), s.GetFinal()))
		}
	case *workerv1.WorkerMessage_SessionStatus:
		b.status(ctx, workerID, body.SessionStatus)
	case *workerv1.WorkerMessage_SessionCommandRefused:
		b.commands.refused(ctx, workerID, body.SessionCommandRefused)
	case *workerv1.WorkerMessage_ProjectsReport:
		b.commands.reported(workerID, body.ProjectsReport)
	case *workerv1.WorkerMessage_HomeCommand:
		b.commands.homeCommand(ctx, workerID, body.HomeCommand)
	}
}

// stateExited is the status frame's state for an agent that has exited.
var stateExited = workerv1.SessionStatus_STATE_EXITED.String()

// statusJSON is the payload of the 0x04 status frame.
type statusJSON struct {
	State            string `json:"state"`
	LastOutputUnixMs int64  `json:"lastOutputUnixMs"`
}

func (b *Bridge) status(ctx context.Context, workerID string, s *workerv1.SessionStatus) {
	id := s.GetSessionId()
	if !b.holds(workerID, id) {
		return
	}
	if s.GetState() == workerv1.SessionStatus_STATE_EXITED {
		if err := b.svc.RecordExit(ctx, id); err != nil {
			b.log.Error("record terminal session exit", slog.String(logging.WorkerID, workerID),
				slog.String(logging.TerminalSessionID, id), slog.Any("error", err))
		}
		b.mu.Lock()
		delete(b.assigned, id)
		b.ended[id] = struct{}{}
		b.mu.Unlock()
		b.commands.exited(workerID, id)
	}
	j, err := json.Marshal(statusJSON{State: s.GetState().String(), LastOutputUnixMs: s.GetLastOutputUnixMs()})
	if err != nil {
		return // cannot happen for this struct
	}
	b.hub.Broadcast(id, EncodeStatus(j))
}

// WorkerGone tells every viewer of the worker's live sessions that it is
// offline. The viewers stay in the hub, so Assigned re-attaches them when the
// worker returns.
func (b *Bridge) WorkerGone(ctx context.Context, workerID string) {
	b.commands.gone(workerID)
	b.mu.Lock()
	for id, a := range b.assigned {
		if a.workerID == workerID {
			delete(b.assigned, id)
		}
	}
	b.mu.Unlock()

	sessions, err := b.svc.List(ctx, workerID)
	if err != nil {
		b.log.Error("list sessions of a departed worker", slog.String(logging.WorkerID, workerID), slog.Any("error", err))
		return
	}
	for _, s := range sessions {
		if s.Live() {
			b.hub.Broadcast(s.ID, EncodeOffline())
		}
	}
}

// holds reports whether the session is assigned to the worker's current
// connection and the worker has been told.
func (b *Bridge) holds(workerID, sessionID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.assigned[sessionID] == assignment{workerID: workerID, ready: true}
}

// Join adds a browser tab to the hub as a viewer of the session and, if the
// session is assigned to workerID, asks the worker to attach it. While the
// assignment is pending, or the worker is announcing, it does nothing more:
// Assigned attaches the tab, or Announce tells it the worker is offline. It
// returns gateway.ErrWorkerOffline when the session is not assigned at all
// (the worker is offline or has not announced); the viewer stays in the hub
// either way, and Assigned attaches it when the worker returns.
//
// Joining, Announce and Assigned all hold the bridge's lock, so a tab that
// opens while its worker announces is attached exactly once: either Join
// sees the ready assignment, or Assigned sees the viewer.
func (b *Bridge) Join(workerID, sessionID string, c *websocket.Conn, cols, rows uint16) (viewerID string, remove func(), err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	viewerID, remove = b.hub.Add(sessionID, c, cols, rows)
	switch a, ok := b.assigned[sessionID]; {
	case (!ok || a.workerID != workerID) && b.announcing[workerID] > 0:
		if b.waiting[workerID] == nil {
			b.waiting[workerID] = make(map[string]struct{})
		}
		b.waiting[workerID][sessionID] = struct{}{}
		return viewerID, remove, nil
	case !ok || a.workerID != workerID:
		return viewerID, remove, gateway.ErrWorkerOffline
	case !a.ready:
		return viewerID, remove, nil
	}
	return viewerID, remove, b.attach(workerID, sessionID, viewerID, cols, rows)
}

// attach asks the worker to send one viewer a snapshot and resize to it.
func (b *Bridge) attach(workerID, sessionID, viewerID string, cols, rows uint16) error {
	return b.reg.Send(workerID, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionAttach{
		SessionAttach: &workerv1.SessionAttach{SessionId: sessionID, ViewerId: viewerID, Cols: uint32(cols), Rows: uint32(rows)},
	}})
}

// Resize applies a viewer's new size to the worker's terminal. Like input,
// it goes only to the worker that holds the session.
func (b *Bridge) Resize(workerID, sessionID string, cols, rows uint16) error {
	if !b.holds(workerID, sessionID) {
		return gateway.ErrWorkerOffline
	}
	return b.reg.Send(workerID, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionResize{
		SessionResize: &workerv1.SessionResize{SessionId: sessionID, Cols: uint32(cols), Rows: uint32(rows)},
	}})
}

// Input forwards a viewer's keystrokes to the worker unchanged, split into
// chunks of at most 32 KiB, and records how many bytes were sent. The bytes
// themselves are never stored.
//
// Input goes only to a session that is assigned to workerID on the worker's
// current connection; otherwise it is dropped with gateway.ErrWorkerOffline,
// or ErrSessionEnded once the agent has exited. That gate is also what makes
// it safe to call Service.RecordInput, which does not itself check that the
// session exists or is live: the stream resolves the session and its worker
// from the store (Service.Get, the same lookup as WorkerOf) before it calls
// Input, and only a session the control plane assigned to that worker on its
// current connection reaches RecordInput. If input is ever recorded on
// another path, add that check to RecordInput.
func (b *Bridge) Input(ctx context.Context, workerID, sessionID string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err // the viewer's request has ended; send nothing
	}
	// Bytes that are sent are counted even if ctx ends meanwhile.
	ctx = context.WithoutCancel(ctx)
	b.mu.Lock()
	_, ended := b.ended[sessionID]
	a, ok := b.assigned[sessionID]
	announcing := b.announcing[workerID] > 0
	b.mu.Unlock()
	switch {
	case ended:
		return ErrSessionEnded
	case (!ok || a.workerID != workerID) && !announcing:
		return gateway.ErrWorkerOffline
	case !ok || a.workerID != workerID, !a.ready:
		// The worker is connected and about to learn the session id; the tab
		// has not drawn anything yet. Drop the bytes quietly.
		return errAssignmentPending
	}

	sent := 0
	for len(data) > 0 {
		n := min(len(data), maxInputChunk)
		err := b.reg.Send(workerID, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionInput{
			SessionInput: &workerv1.SessionInput{SessionId: sessionID, Data: data[:n]},
		}})
		if err != nil {
			b.recordInput(ctx, sessionID, sent)
			return err
		}
		sent += n
		data = data[n:]
	}
	b.recordInput(ctx, sessionID, sent)
	return nil
}

func (b *Bridge) recordInput(ctx context.Context, sessionID string, n int) {
	if n == 0 {
		return
	}
	if err := b.svc.RecordInput(ctx, sessionID, n); err != nil {
		b.log.Warn("record terminal input", slog.String(logging.TerminalSessionID, sessionID), slog.Any("error", err))
	}
}
