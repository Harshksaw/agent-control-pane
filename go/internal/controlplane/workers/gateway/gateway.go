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
	conn.SetReadLimit(workerws.MaxFrameBytes)
	// The request context ends when the handler returns; the connection is
	// ours until then.
	h.serve(r.Context(), conn)
}

func (h *Handler) serve(ctx context.Context, conn *websocket.Conn) {
	hello, err := h.readHello(ctx, conn)
	if err != nil {
		h.log.Info("worker connection closed before hello", slog.Any("error", err))
		_ = conn.Close(workerws.CloseProtocolViolation, "expected WorkerHello")
		return
	}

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

	reason := h.loop(ctx, conn, welcome.SessionID, log)
	h.closeSession(log, welcome.SessionID, reason)
}

// loop handles frames until the connection ends and says why it ended.
func (h *Handler) loop(ctx context.Context, conn *websocket.Conn, sessionID string, log *slog.Logger) worker.EndReason {
	for {
		var msg workerv1.WorkerMessage
		err := workerws.Read(ctx, conn, h.sessionTimeout, &msg)
		switch {
		case err == nil:
		case websocket.CloseStatus(err) == websocket.StatusNormalClosure || websocket.CloseStatus(err) == websocket.StatusGoingAway:
			return worker.EndClosedByWorker
		case errors.Is(err, workerws.ErrTimeout):
			_ = conn.Close(workerws.CloseSessionEnded, "heartbeat timeout")
			return worker.EndHeartbeatTimeout
		case errors.Is(err, workerws.ErrBadFrame):
			_ = conn.Close(workerws.CloseProtocolViolation, "malformed frame")
			return worker.EndDisconnected
		case ctx.Err() != nil:
			_ = conn.Close(websocket.StatusGoingAway, "control plane shutting down")
			return worker.EndControlPlaneRestart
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
			return worker.EndDisconnected // already ended; Close below is a no-op
		case err != nil:
			log.Error("record heartbeat", slog.Any("error", err))
			_ = conn.Close(websocket.StatusInternalError, "internal error")
			return worker.EndDisconnected
		}
		log.Debug("heartbeat received", slog.Uint64("sequence", hb.GetSequence()))
		if err := workerws.Write(ctx, conn, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_HeartbeatAck{
			HeartbeatAck: &workerv1.WorkerHeartbeatAck{Sequence: hb.GetSequence()},
		}}); err != nil {
			return worker.EndDisconnected
		}
	}
}

func (h *Handler) closeSession(log *slog.Logger, sessionID string, reason worker.EndReason) {
	// The request context may already be cancelled; recording the end must
	// still happen.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.svc.Close(ctx, sessionID, reason); err != nil {
		log.Error("record worker session end", slog.Any("error", err))
	}
}

func (h *Handler) readHello(ctx context.Context, conn *websocket.Conn) (*workerv1.WorkerHello, error) {
	var msg workerv1.WorkerMessage
	if err := workerws.Read(ctx, conn, helloTimeout, &msg); err != nil {
		return nil, err
	}
	hello := msg.GetHello()
	if hello == nil {
		return nil, workerws.ErrBadFrame
	}
	return hello, nil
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
