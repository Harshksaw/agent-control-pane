package terminals

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/accounts"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
)

// firstFrameTimeout bounds how long a new tab may take to send its size.
const firstFrameTimeout = 10 * time.Second

// maxClientFrame bounds one browser frame. Input is forwarded in 32 KiB
// chunks, so a larger paste is fine; this only stops a runaway client.
const maxClientFrame = 1 << 20

// Endpoints serves the browser's terminal routes:
//
//	GET /api/v1/sessions/{id}/stream     WebSocket, binary frames (wire.go)
//	GET /api/v1/workers/{id}/sessions    discovery, JSON (routes.go)
//
// The API layer lets a request through only with a login session (D-009),
// and both routes answer 404 for a worker or session the caller does not own,
// the stream before it upgrades.
type Endpoints struct {
	streams        sync.WaitGroup
	svc            *Service
	hub            *Hub
	bridge         *Bridge
	originPatterns []string
	log            *slog.Logger
}

// NewEndpoints returns the browser endpoints. originPatterns lists the
// browser origins allowed to open a stream besides the control plane's own
// host (RO_WEB_ORIGINS): the dashboard is served from a different origin and
// proxies the stream, so its origin never matches the host seen here.
func NewEndpoints(svc *Service, hub *Hub, bridge *Bridge, originPatterns []string, log *slog.Logger) *Endpoints {
	return &Endpoints{svc: svc, hub: hub, bridge: bridge, originPatterns: originPatterns, log: log}
}

// ServeStream is one browser tab's WebSocket on a terminal session.
//
// The tab's first frame is a resize carrying its size. The tab is then added
// to the hub and the session's worker is asked to attach it, which brings a
// snapshot and then live output. When the worker is not connected the tab
// gets the offline frame and stays registered; the bridge re-attaches it when
// the worker returns.
func (e *Endpoints) ServeStream(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	rec, err := e.svc.GetOwned(r.Context(), sessionID, accountID(r))
	if errors.Is(err, store.ErrNotFound) {
		problem(w, http.StatusNotFound, "Not Found", "no terminal session with that id")
		return
	}
	if err != nil {
		e.log.Error("open terminal stream", slog.String(logging.TerminalSessionID, sessionID), slog.Any("error", err))
		problem(w, http.StatusInternalServerError, "Internal Server Error", "")
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: e.originPatterns})
	if err != nil {
		// Accept has already written the HTTP error, e.g. 403 for an origin
		// that is not allowed.
		e.log.Warn("terminal stream upgrade failed", slog.String(logging.TerminalSessionID, sessionID),
			slog.String("origin", r.Header.Get("Origin")), slog.Any("error", err))
		return
	}
	e.streams.Add(1)
	defer e.streams.Done()
	defer conn.CloseNow()
	conn.SetReadLimit(maxClientFrame)

	ctx := r.Context()
	// Once ctx ends the socket closes with a reason, and the handler waits
	// for that close handshake. Reads and writes on the socket use connCtx,
	// which ctx does not cancel: the library drops the connection when an
	// I/O context ends, which would beat the close and lose its reason.
	connCtx := context.WithoutCancel(ctx)
	closed := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(closed)
		if errors.Is(context.Cause(ctx), accounts.ErrUnauthenticated) {
			// The login session ended while the stream was open.
			_ = conn.Close(websocket.StatusPolicyViolation, "signed out")
			return
		}
		_ = conn.Close(websocket.StatusGoingAway, "control plane shutting down")
	})
	defer func() {
		if !stop() {
			<-closed
		}
	}()

	first, ok := e.firstResize(connCtx, conn)
	if !ok {
		return
	}
	log := e.log.With(slog.String(logging.WorkerID, rec.WorkerID), slog.String(logging.TerminalSessionID, sessionID))

	if !rec.Live() {
		// The agent has exited. Say so once and keep the socket open, so the
		// tab shows the stopped state instead of reconnecting in a loop.
		j, _ := json.Marshal(statusJSON{State: stateExited, LastOutputUnixMs: rec.EndedAt.UnixMilli()})
		_ = conn.Write(connCtx, websocket.MessageBinary, EncodeStatus(j))
		e.discard(connCtx, conn)
		return
	}

	viewerID, remove, err := e.bridge.Join(rec.WorkerID, sessionID, conn, first.Cols, first.Rows)
	defer remove()
	log = log.With(slog.String("viewer_id", viewerID))

	switch {
	case errors.Is(err, gateway.ErrWorkerOffline):
		e.hub.SendTo(viewerID, EncodeOffline())
	case err != nil:
		log.Warn("attach viewer", slog.Any("error", err))
		_ = conn.Close(websocket.StatusTryAgainLater, "worker busy; reconnect")
		return
	}

	for {
		typ, frame, err := conn.Read(connCtx)
		if err != nil {
			return
		}
		if ctx.Err() != nil {
			// Signed out or shutting down: the socket is closing, and a client
			// that ignores the close frame must not keep typing meanwhile.
			return
		}
		if typ != websocket.MessageBinary {
			_ = conn.Close(websocket.StatusUnsupportedData, "binary frames only")
			return
		}
		m, err := DecodeClient(frame)
		if err != nil {
			_ = conn.Close(websocket.StatusUnsupportedData, err.Error())
			return
		}
		switch m.Kind {
		case ClientInput:
			switch err := e.bridge.Input(ctx, rec.WorkerID, sessionID, m.Data); {
			case err == nil, errors.Is(err, ErrSessionEnded), errors.Is(err, errAssignmentPending):
			case errors.Is(err, gateway.ErrWorkerOffline):
				// Dropped, not queued: typing into a terminal you cannot see
				// is worse than retyping. The tab says so.
				e.hub.SendTo(viewerID, EncodeOffline())
			default:
				log.Warn("terminal input dropped", slog.Any("error", err))
			}
		case ClientResize:
			e.hub.SetSize(viewerID, m.Cols, m.Rows)
			if err := e.bridge.Resize(rec.WorkerID, sessionID, m.Cols, m.Rows); err != nil && !errors.Is(err, gateway.ErrWorkerOffline) {
				log.Warn("terminal resize dropped", slog.Any("error", err))
			}
		}
	}
}

// Drain waits until every stream has ended, or ctx expires.
// http.Server.Shutdown does not wait for WebSockets (they are hijacked), and
// a stream may still be recording input, so the control plane calls this
// before it closes the store.
func (e *Endpoints) Drain(ctx context.Context) error {
	done := make(chan struct{})
	go func() { e.streams.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// firstResize reads the tab's first frame, which must be a resize. It closes
// the connection and reports false otherwise.
func (e *Endpoints) firstResize(ctx context.Context, conn *websocket.Conn) (ClientMsg, bool) {
	readCtx, cancel := context.WithTimeout(ctx, firstFrameTimeout)
	defer cancel()
	typ, frame, err := conn.Read(readCtx)
	if err != nil {
		_ = conn.Close(websocket.StatusPolicyViolation, "expected a resize frame first")
		return ClientMsg{}, false
	}
	m, err := DecodeClient(frame)
	if typ != websocket.MessageBinary || err != nil || m.Kind != ClientResize {
		_ = conn.Close(websocket.StatusPolicyViolation, "expected a resize frame first")
		return ClientMsg{}, false
	}
	return m, true
}

// discard reads and ignores frames until the tab goes away.
func (e *Endpoints) discard(ctx context.Context, conn *websocket.Conn) {
	for {
		if _, _, err := conn.Read(ctx); err != nil {
			return
		}
	}
}

// problem writes an RFC 9457 problem details response, like the rest of the
// public API.
func problem(w http.ResponseWriter, code int, title, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"type": "about:blank", "title": title, "status": code, "detail": detail})
}
