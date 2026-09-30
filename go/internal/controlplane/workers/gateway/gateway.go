// Package gateway carries the orchestrator.worker.v1 protocol over WebSocket.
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
//	  |           ...              |
//	  | -- close / silence ------> |  end session (closed_by_worker,
//	                                   disconnected, or heartbeat_timeout)
package gateway

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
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

// Handler accepts worker connections.
type Handler struct {
	conns          sync.WaitGroup
	svc            *workers.Service
	sessionTimeout time.Duration
	log            *slog.Logger
}

// New returns a Handler. sessionTimeout bounds how long a connection may stay
// silent before it is dropped.
func New(svc *workers.Service, sessionTimeout time.Duration, log *slog.Logger) *Handler {
	return &Handler{svc: svc, sessionTimeout: sessionTimeout, log: log}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// TODO(auth): authenticate the worker before accepting. Until enrollment
	// exists, any client that can reach this port can register a worker; the
	// control plane therefore binds to localhost by default.
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		h.log.Warn("worker websocket upgrade failed", slog.Any("error", err))
		return
	}
	h.conns.Add(1)
	defer h.conns.Done()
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

	h.serve(connCtx, r.Context(), conn)
}

// Drain waits until every connection has finished and recorded its session
// end, or ctx expires. http.Server.Shutdown does not wait for WebSockets
// (they are hijacked), so the control plane calls this after it.
func (h *Handler) Drain(ctx context.Context) error {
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
func (h *Handler) serve(ctx, serverCtx context.Context, conn *websocket.Conn) {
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

	welcome, err := h.svc.Open(ctx, helloFromProto(hello))
	if err != nil {
		h.reject(ctx, conn, err)
		return
	}
	log := h.log.With(slog.String(logging.WorkerID, hello.GetWorkerId()), slog.String(logging.WorkerSessionID, welcome.SessionID))
	if err := workerws.Write(ctx, conn, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_Welcome{Welcome: &workerv1.WorkerWelcome{
		WorkerSessionId:          welcome.SessionID,
		ServerVersion:            version.Version,
		SelectedProtocolVersion:  welcome.ProtocolVersion,
		HeartbeatIntervalSeconds: uint32(welcome.HeartbeatInterval / time.Second),
	}}}); err != nil {
		h.closeSession(log, welcome.SessionID, worker.EndDisconnected)
		return
	}

	reason := h.loop(ctx, serverCtx, conn, welcome.SessionID, log)
	h.closeSession(log, welcome.SessionID, reason)
}

// loop handles frames until the connection ends and says why it ended.
func (h *Handler) loop(ctx, serverCtx context.Context, conn *websocket.Conn, sessionID string, log *slog.Logger) worker.EndReason {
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

		hb := msg.GetHeartbeat()
		if hb == nil {
			_ = conn.Close(workerws.CloseProtocolViolation, "expected WorkerHeartbeat")
			return worker.EndDisconnected
		}
		if hb.GetWorkerSessionId() != sessionID {
			_ = conn.Close(workerws.CloseProtocolViolation, "heartbeat for a different session")
			return worker.EndDisconnected
		}
		switch err := h.svc.Heartbeat(ctx, sessionID, hb.GetSequence()); {
		case errors.Is(err, workers.ErrSessionEnded):
			_ = conn.Close(workerws.CloseSessionEnded, "session ended; reconnect")
			return worker.EndDisconnected // already ended; closeSession is a no-op
		case err != nil:
			log.Error("record heartbeat", slog.Any("error", err))
			_ = conn.Close(websocket.StatusInternalError, "internal error")
			return worker.EndDisconnected
		}
		wd.Kick()
		log.Debug("heartbeat received", slog.Uint64("sequence", hb.GetSequence()))
		if err := workerws.Write(ctx, conn, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_HeartbeatAck{
			HeartbeatAck: &workerv1.WorkerHeartbeatAck{Sequence: hb.GetSequence()},
		}}); err != nil {
			return worker.EndDisconnected
		}
	}
}

func (h *Handler) closeSession(log *slog.Logger, sessionID string, reason worker.EndReason) {
	// Recording the end must happen even during shutdown.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.svc.Close(ctx, sessionID, reason); err != nil {
		log.Error("record worker session end", slog.Any("error", err))
	}
}

func (h *Handler) reject(ctx context.Context, conn *websocket.Conn, err error) {
	reason := workerv1.WorkerRejected_REASON_INVALID_HELLO
	switch {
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
