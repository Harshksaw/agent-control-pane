// Package gateway carries the orchestrator.worker.v1 protocol over WebSocket.
//
// Each connection has one writer goroutine draining an outbound queue. The
// read loop, and the rest of the control plane through Registry, only ever
// enqueue, so no two goroutines write to one connection and a slow worker
// never blocks a caller.
//
// It is the only place that knows about the transport or the generated
// protobuf types; it translates frames into calls on workers.Service. Workers
// dial in (ADR 0003); the control plane never connects out to a worker.
//
// Connection lifecycle:
//
//	worker                       control plane
//	  | -- WorkerHello --------->  |  validate, open session (supersedes old)
//	  | <-------- WorkerWelcome -- |
//	  | -- WorkerHeartbeat ------> |  record liveness
//	  | <---- WorkerHeartbeatAck - |
//	  | -- SessionAnnounce ------> |  SessionHandler.Announce
//	  | <------ SessionAssigned -- |
//	  | -- Session{Output,...} --> |  SessionHandler.FromWorker
//	  | <-- Session{Input,...} --- |  Registry.Send, from elsewhere
//	  |           ...              |
//	  | -- close / silence ------> |  end session (closed_by_worker,
//	                                   disconnected, or heartbeat_timeout)
package gateway

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/version"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

// Path is where workers connect.
const Path = workerws.Path

const helloTimeout = 10 * time.Second

// SessionHandler receives a worker's session messages. Methods are called
// from the connection's read loop and must not block on the network.
type SessionHandler interface {
	// Announce answers SessionAnnounce. The gateway queues the reply.
	Announce(ctx context.Context, workerID string, a *workerv1.SessionAnnounce) *workerv1.SessionAssigned
	// Assigned runs after the reply is queued, so anything it sends through
	// the registry (such as re-attaching waiting viewers) arrives after it.
	Assigned(ctx context.Context, workerID, sessionID string)
	// FromWorker receives SessionOutput, SessionSnapshot and SessionStatus.
	FromWorker(ctx context.Context, workerID string, msg *workerv1.WorkerMessage)
	// WorkerGone runs once when the worker's connection ends. It does not run
	// for a connection that a newer one from the same worker replaced, since
	// the worker is still connected.
	WorkerGone(ctx context.Context, workerID string)
}

// Handler accepts worker connections.
type Handler struct {
	// mu orders conns.Add before Drain's conns.Wait: once draining is set,
	// no connection is added, as sync.WaitGroup requires.
	mu             sync.Mutex
	draining       bool
	conns          sync.WaitGroup
	svc            *workers.Service
	reg            *Registry
	sessions       SessionHandler
	sessionTimeout time.Duration
	log            *slog.Logger
}

// New returns a Handler. Each live connection is registered in reg.
// sessions receives session messages; nil means no terminal support, and the
// welcome then lists no feature. sessionTimeout bounds how long a connection
// may stay silent before it is dropped.
func New(svc *workers.Service, reg *Registry, sessions SessionHandler, sessionTimeout time.Duration, log *slog.Logger) *Handler {
	return &Handler{svc: svc, reg: reg, sessions: sessions, sessionTimeout: sessionTimeout, log: log}
}

// ServeHTTP authenticates the worker before the upgrade: the request must
// carry a live credential as "Authorization: Bearer rowk_…", or it is a 401
// and never becomes a WebSocket (D-009).
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	secret, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	credWorkerID, err := h.svc.AuthenticateWorker(r.Context(), secret)
	if errors.Is(err, workers.ErrWorkerUnauthenticated) {
		h.log.Info("worker connection refused: no live credential", slog.String("remote_addr", r.RemoteAddr))
		w.Header().Set("WWW-Authenticate", `Bearer realm="ro-worker"`)
		http.Error(w, "worker credential refused; run ro-worker join again", http.StatusUnauthorized)
		return
	}
	if err != nil {
		h.log.Error("authenticate worker", slog.Any("error", err))
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	if !h.track() {
		http.Error(w, "control plane shutting down", http.StatusServiceUnavailable)
		return
	}
	defer h.conns.Done()
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		h.log.Warn("worker websocket upgrade failed", slog.Any("error", err))
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(workerws.MaxFrameBytes)

	// r.Context() is cancelled when the server shuts down. Reads use a
	// connection-scoped context instead so that shutdown can send a proper
	// close frame rather than dropping the socket.
	connCtx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	defer cancel()
	stopShutdownWatch := context.AfterFunc(r.Context(), func() {
		_ = conn.Close(websocket.StatusGoingAway, "control plane shutting down")
	})
	defer stopShutdownWatch()

	h.serve(connCtx, r.Context(), conn, credWorkerID, secret)
}

// track counts a new connection for Drain, unless Drain has started.
func (h *Handler) track() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.draining {
		return false
	}
	h.conns.Add(1)
	return true
}

// Drain waits until every connection has finished and recorded its session
// end, or ctx expires. http.Server.Shutdown does not wait for WebSockets
// (they are hijacked), so the control plane calls this after it.
// A connection that arrives once Drain has started is refused with 503.
func (h *Handler) Drain(ctx context.Context) error {
	h.mu.Lock()
	h.draining = true
	h.mu.Unlock()
	done := make(chan struct{})
	go func() { h.conns.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// serve runs one connection. serverCtx reports control-plane shutdown.
// credWorkerID is the worker the connection's credential, secret, belongs
// to; the hello must name the same worker.
func (h *Handler) serve(ctx, serverCtx context.Context, conn *websocket.Conn, credWorkerID, secret string) {
	wd := workerws.NewWatchdog(conn, helloTimeout, workerws.CloseProtocolViolation, "expected WorkerHello")
	defer wd.Stop()

	var first workerv1.WorkerMessage
	err := workerws.Read(ctx, conn, &first)
	if err == nil && first.GetHello() == nil {
		err = workerws.ErrBadFrame
	}
	if err != nil {
		h.log.Info("worker connection closed before hello", slog.Any("error", err))
		_ = conn.Close(workerws.CloseProtocolViolation, "expected WorkerHello")
		return
	}
	hello := first.GetHello()
	wd.Stop()

	if hello.GetWorkerId() != credWorkerID {
		h.reject(ctx, conn, errWrongWorker)
		return
	}
	// Check again before Open: a credential revoked while the hello was on
	// its way must not get to replace the worker's current connection.
	if err := h.svc.CheckWorkerCredential(ctx, secret); err != nil {
		if errors.Is(err, workers.ErrWorkerUnauthenticated) {
			err = errCredentialRevoked
		}
		h.reject(ctx, conn, err)
		return
	}
	workerID := hello.GetWorkerId()

	// From here on only the writer goroutine writes to conn, except reject
	// below, which runs while nothing has been queued.
	out := newOutbound(outboundCapacity)
	writerCtx, stopWriter := context.WithCancel(ctx)
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		for {
			select {
			case <-writerCtx.Done():
				return
			case msg := <-out.ch:
				if err := workerws.Write(writerCtx, conn, msg); err != nil {
					// The read loop sees the closed connection and ends.
					_ = conn.CloseNow()
					return
				}
			}
		}
	}()

	var features []string
	if h.sessions != nil {
		features = []string{workerws.FeatureTerminalSessions}
	}
	// Opening the session and registering the connection are admitted as
	// one step per worker, so registration follows the order sessions were
	// opened in. A fresh queue always has room, and the welcome is queued
	// before the connection is registered, so it is the first frame the
	// worker reads.
	var welcome workers.Welcome
	unregister, err := h.reg.Admit(workerID, out, func() error {
		var err error
		if welcome, err = h.svc.Open(ctx, helloFromProto(hello)); err != nil {
			return err
		}
		out.enqueue(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_Welcome{Welcome: &workerv1.WorkerWelcome{
			WorkerSessionId:          welcome.SessionID,
			ServerVersion:            version.Version,
			SelectedProtocolVersion:  welcome.ProtocolVersion,
			HeartbeatIntervalSeconds: uint32(welcome.HeartbeatInterval / time.Second),
			Features:                 features,
		}}})
		return nil
	})
	if err != nil {
		stopWriter()
		<-writerDone
		h.reject(ctx, conn, err)
		return
	}
	log := h.log.With(slog.String(logging.WorkerID, workerID), slog.String(logging.WorkerSessionID, welcome.SessionID))

	// A newer connection from the same worker retires this one, and revoking
	// the worker's credential disconnects it. Close it so the read loop ends;
	// a superseded session was already ended when the newer one opened.
	go func() {
		select {
		case <-out.Retired():
			log.Info("worker connection replaced by a newer one; closing")
			_ = conn.Close(workerws.CloseSessionEnded, "superseded by a newer connection")
		case <-out.Revoked():
			log.Info("worker credential revoked; closing")
			_ = conn.Close(workerws.CloseSessionEnded, "worker credential revoked")
		case <-writerCtx.Done():
		}
	}()

	// A revoke that committed after the check before Open found no
	// connection to disconnect. Revoke commits before it disconnects, so
	// checking again once registered catches it whichever comes first. If
	// the check cannot be made, the connection closes: nothing checks the
	// credential again for its lifetime, and the worker reconnects.
	switch err := h.svc.CheckWorkerCredential(ctx, secret); {
	case errors.Is(err, workers.ErrWorkerUnauthenticated):
		out.revoke()
	case err != nil:
		log.Warn("re-check worker credential; closing", slog.Any("error", err))
		_ = conn.Close(websocket.StatusInternalError, "credential check failed; reconnect")
	}

	reason := h.loop(ctx, serverCtx, conn, workerID, welcome.SessionID, out, log)

	stopWriter()
	<-writerDone
	unregister(func() {
		if h.sessions == nil {
			return
		}
		// Like closeSession, this must run even during shutdown.
		goneCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		h.sessions.WorkerGone(goneCtx, workerID)
	})
	h.closeSession(log, welcome.SessionID, reason)
}

// loop handles frames until the connection ends and says why it ended.
func (h *Handler) loop(ctx, serverCtx context.Context, conn *websocket.Conn, workerID, sessionID string, out *Outbound, log *slog.Logger) worker.EndReason {
	wd := workerws.NewWatchdog(conn, h.sessionTimeout, workerws.CloseSessionEnded, "heartbeat timeout")
	defer wd.Stop()
	for {
		var msg workerv1.WorkerMessage
		err := workerws.Read(ctx, conn, &msg)
		switch {
		case err == nil:
		case wd.Fired():
			return worker.EndHeartbeatTimeout
		case serverCtx.Err() != nil:
			return worker.EndControlPlaneRestart
		case websocket.CloseStatus(err) == websocket.StatusNormalClosure || websocket.CloseStatus(err) == websocket.StatusGoingAway:
			return worker.EndClosedByWorker
		case errors.Is(err, workerws.ErrBadFrame):
			_ = conn.Close(workerws.CloseProtocolViolation, "malformed frame")
			return worker.EndDisconnected
		default:
			return worker.EndDisconnected
		}

		switch b := msg.GetBody().(type) {
		case *workerv1.WorkerMessage_Heartbeat:
			if reason, ok := h.heartbeat(ctx, conn, sessionID, b.Heartbeat, out, log); !ok {
				return reason
			}
			wd.Kick()
		case *workerv1.WorkerMessage_SessionAnnounce:
			wd.Kick()
			if h.sessions == nil {
				continue
			}
			queued := true
			if !h.reg.route(workerID, out, func() {
				reply := h.sessions.Announce(ctx, workerID, b.SessionAnnounce)
				queued = out.enqueue(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionAssigned{SessionAssigned: reply}})
				if queued && reply.GetSessionId() != "" {
					h.sessions.Assigned(ctx, workerID, reply.GetSessionId())
				}
			}) {
				return h.retired(log)
			}
			if !queued {
				return h.queueFull(conn, log)
			}
		case *workerv1.WorkerMessage_SessionOutput,
			*workerv1.WorkerMessage_SessionSnapshot,
			*workerv1.WorkerMessage_SessionStatus:
			wd.Kick()
			if h.sessions == nil {
				continue
			}
			if !h.reg.route(workerID, out, func() { h.sessions.FromWorker(ctx, workerID, &msg) }) {
				return h.retired(log)
			}
		case *workerv1.WorkerMessage_Hello:
			_ = conn.Close(workerws.CloseProtocolViolation, "unexpected WorkerHello")
			return worker.EndDisconnected
		default:
			// A body this control plane does not know: a newer worker, or a
			// nil body from an unknown oneof field. Never a reason to drop the
			// connection.
			log.Debug("ignoring unknown frame from worker", slog.String("body", fmt.Sprintf("%T", msg.GetBody())))
		}
	}
}

// heartbeat records one heartbeat and queues its ack. ok is false when the
// connection must end, with the reason to record.
func (h *Handler) heartbeat(ctx context.Context, conn *websocket.Conn, sessionID string, hb *workerv1.WorkerHeartbeat, out *Outbound, log *slog.Logger) (reason worker.EndReason, ok bool) {
	if hb.GetWorkerSessionId() != sessionID {
		_ = conn.Close(workerws.CloseProtocolViolation, "heartbeat for a different session")
		return worker.EndDisconnected, false
	}
	switch err := h.svc.Heartbeat(ctx, sessionID, hb.GetSequence()); {
	case errors.Is(err, workers.ErrSessionEnded):
		_ = conn.Close(workerws.CloseSessionEnded, "session ended; reconnect")
		return worker.EndDisconnected, false // already ended; closeSession is a no-op
	case err != nil:
		log.Error("record heartbeat", slog.Any("error", err))
		_ = conn.Close(websocket.StatusInternalError, "internal error")
		return worker.EndDisconnected, false
	}
	log.Debug("heartbeat received", slog.Uint64("sequence", hb.GetSequence()))
	if !out.enqueue(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_HeartbeatAck{
		HeartbeatAck: &workerv1.WorkerHeartbeatAck{Sequence: hb.GetSequence()},
	}}) {
		return h.queueFull(conn, log), false
	}
	return "", true
}

// retired ends a connection that a newer one from the same worker replaced.
// Its session messages are dropped: only the current connection speaks for
// the worker.
func (h *Handler) retired(log *slog.Logger) worker.EndReason {
	log.Info("dropping session message from a replaced connection")
	return worker.EndDisconnected
}

// queueFull ends a connection whose outbound queue has no room: the worker is
// not keeping up, and reconnecting gives it a fresh start.
func (h *Handler) queueFull(conn *websocket.Conn, log *slog.Logger) worker.EndReason {
	log.Warn("worker outbound queue full; closing the connection")
	_ = conn.Close(websocket.StatusTryAgainLater, "outbound queue full; reconnect")
	return worker.EndDisconnected
}

func (h *Handler) closeSession(log *slog.Logger, sessionID string, reason worker.EndReason) {
	// Recording the end must happen even during shutdown.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.svc.Close(ctx, sessionID, reason); err != nil {
		log.Error("record worker session end", slog.Any("error", err))
	}
}

// errWrongWorker means the hello named a worker other than the one the
// connection's credential belongs to.
var errWrongWorker = errors.New("hello worker_id does not match the credential")

// errCredentialRevoked means the credential was revoked after the check
// before the upgrade, while the hello was on its way.
var errCredentialRevoked = errors.New("worker credential revoked")

func (h *Handler) reject(ctx context.Context, conn *websocket.Conn, err error) {
	reason := workerv1.WorkerRejected_REASON_INVALID_HELLO
	switch {
	case errors.Is(err, errWrongWorker), errors.Is(err, errCredentialRevoked):
		reason = workerv1.WorkerRejected_REASON_UNAUTHORIZED
	case errors.Is(err, worker.ErrUnsupportedProtocol):
		reason = workerv1.WorkerRejected_REASON_UNSUPPORTED_PROTOCOL_VERSION
	case errors.Is(err, worker.ErrInvalidWorkerID), errors.Is(err, worker.ErrMissingPlatform), errors.Is(err, worker.ErrMissingVersion):
	default:
		h.log.Error("open worker session", slog.Any("error", err))
		_ = conn.Close(websocket.StatusInternalError, "internal error")
		return
	}
	h.log.Info("worker hello rejected", slog.String("reason", reason.String()), slog.String("detail", err.Error()))
	_ = workerws.Write(ctx, conn, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_Rejected{
		Rejected: &workerv1.WorkerRejected{Reason: reason, Detail: err.Error()},
	}})
	_ = conn.Close(workerws.CloseRejected, "hello rejected")
}

func helloFromProto(h *workerv1.WorkerHello) worker.Hello {
	caps := h.GetCapabilities()
	return worker.Hello{
		WorkerID:                  h.GetWorkerId(),
		WorkerVersion:             h.GetWorkerVersion(),
		SupportedProtocolVersions: h.GetSupportedProtocolVersions(),
		OS:                        h.GetOs(),
		Architecture:              h.GetArchitecture(),
		DisplayName:               h.GetDisplayName(),
		Capabilities: worker.Capabilities{
			Agents:      caps.GetAgents(),
			Features:    caps.GetFeatures(),
			CPUCount:    caps.GetResources().GetCpuCount(),
			MemoryBytes: caps.GetResources().GetMemoryBytes(),
		},
	}
}
