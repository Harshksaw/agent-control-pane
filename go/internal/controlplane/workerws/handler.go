// Package workerws serves the orchestrator.worker.v1 protocol over WebSocket.
//
// Each connection carries binary frames: WorkerMessage from the worker,
// ControlPlaneMessage from the control plane. The first frame must be a
// WorkerHello; after the WorkerWelcome the worker heartbeats and the control
// plane acknowledges each heartbeat. This package only translates between the
// wire and workers.Service; it holds no state of its own beyond the socket.
package workerws

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/version"
)

// Subprotocol is the WebSocket subprotocol a worker must request.
const Subprotocol = worker.ProtocolV1

const (
	maxFrameBytes = 64 << 10
	helloTimeout  = 10 * time.Second
	// ioTimeout bounds a single frame write, and the store write that ends a
	// session after its connection is gone.
	ioTimeout = 5 * time.Second
)

// Handler accepts worker connections.
type Handler struct {
	Service *workers.Service
	Log     *slog.Logger
	// HeartbeatInterval is sent to workers in the welcome.
	HeartbeatInterval time.Duration
	// Shutdown, when cancelled, closes every connection and ends its session
	// as control_plane_restart. http.Server.Shutdown does not reach hijacked
	// connections, so this is how they learn about it.
	Shutdown context.Context

	wg sync.WaitGroup
}

// Wait blocks until every connection handler has returned.
func (h *Handler) Wait() { h.wg.Wait() }

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.wg.Add(1)
	defer h.wg.Done()

	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{Subprotocol}})
	if err != nil {
		h.Log.Debug("websocket accept failed", slog.Any("error", err))
		return // Accept has already written the HTTP error.
	}
	defer c.CloseNow()
	if c.Subprotocol() != Subprotocol {
		c.Close(websocket.StatusPolicyViolation, "subprotocol "+Subprotocol+" is required")
		return
	}
	c.SetReadLimit(maxFrameBytes)

	ctx, cancel := context.WithCancel(h.Shutdown)
	defer cancel()
	conn{h: h, c: c, log: h.Log.With(slog.String("remote_addr", r.RemoteAddr))}.run(ctx)
}

type conn struct {
	h   *Handler
	c   *websocket.Conn
	log *slog.Logger
}

func (cn conn) run(ctx context.Context) {
	hello, err := cn.readHello(ctx)
	if err != nil {
		cn.log.Info("worker connection dropped before hello", slog.Any("error", err))
		cn.c.Close(websocket.StatusPolicyViolation, "first frame must be a WorkerHello")
		return
	}

	sess, err := cn.h.Service.Open(ctx, hello)
	if err != nil {
		var he *workers.HelloError
		if !errors.As(err, &he) {
			cn.log.Error("open worker session", slog.Any("error", err))
			cn.c.Close(websocket.StatusInternalError, "internal error")
			return
		}
		reason := workerv1.WorkerRejected_REASON_INVALID_HELLO
		if errors.Is(err, worker.ErrUnsupportedProtocol) {
			reason = workerv1.WorkerRejected_REASON_UNSUPPORTED_PROTOCOL_VERSION
		}
		cn.log.Info("worker hello rejected", slog.String(logging.WorkerID, hello.WorkerID), slog.Any("error", err))
		_ = cn.write(ctx, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_Rejected{
			Rejected: &workerv1.WorkerRejected{Reason: reason, Detail: he.Err.Error()},
		}})
		cn.c.Close(websocket.StatusPolicyViolation, "hello rejected")
		return
	}
	cn.log = cn.log.With(slog.String(logging.WorkerID, sess.WorkerID), slog.String(logging.WorkerSessionID, sess.ID))

	err = cn.write(ctx, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_Welcome{
		Welcome: &workerv1.WorkerWelcome{
			WorkerSessionId:          sess.ID,
			ServerVersion:            version.Version,
			SelectedProtocolVersion:  sess.ProtocolVersion,
			HeartbeatIntervalSeconds: uint32(cn.h.HeartbeatInterval / time.Second),
		},
	}})
	if err != nil {
		cn.end(ctx, sess.ID, worker.EndDisconnected)
		return
	}

	reason, detail := cn.heartbeatLoop(ctx, sess.ID)
	cn.end(ctx, sess.ID, reason)
	switch {
	case reason == worker.EndControlPlaneRestart:
		cn.c.Close(websocket.StatusGoingAway, "control plane shutting down")
	case reason == worker.EndHeartbeatTimeout:
		cn.c.Close(websocket.StatusPolicyViolation, "heartbeat timeout")
	case detail != "":
		cn.c.Close(websocket.StatusPolicyViolation, detail)
	}
	// Otherwise the peer has gone or is going; the deferred CloseNow suffices.
}

// heartbeatLoop runs until the connection should end and says why. detail is
// sent to the worker in the close frame when the reason is not self-evident.
func (cn conn) heartbeatLoop(ctx context.Context, sessionID string) (reason worker.EndReason, detail string) {
	for {
		readCtx, cancel := context.WithTimeout(ctx, cn.h.Service.SessionTimeout)
		msg, err := cn.read(readCtx)
		timedOut := errors.Is(readCtx.Err(), context.DeadlineExceeded)
		cancel()
		switch {
		case ctx.Err() != nil:
			return worker.EndControlPlaneRestart, ""
		case timedOut:
			return worker.EndHeartbeatTimeout, ""
		case err != nil:
			switch websocket.CloseStatus(err) {
			case websocket.StatusNormalClosure, websocket.StatusGoingAway:
				return worker.EndClosedByWorker, ""
			}
			if errors.As(err, new(protoError)) {
				return worker.EndDisconnected, "malformed frame"
			}
			return worker.EndDisconnected, ""
		}

		hb := msg.GetHeartbeat()
		if hb == nil {
			return worker.EndDisconnected, "expected WorkerHeartbeat"
		}
		if hb.GetWorkerSessionId() != sessionID {
			return worker.EndDisconnected, "heartbeat for a different session"
		}
		switch err := cn.h.Service.Heartbeat(ctx, sessionID, hb.GetSequence()); {
		case errors.Is(err, workers.ErrSessionEnded):
			// Superseded by a newer connection, or swept. The session already
			// records why, so the End that follows is a no-op.
			return worker.EndSuperseded, "session has ended"
		case errors.Is(err, workers.ErrStaleSequence):
			return worker.EndDisconnected, "heartbeat sequence must increase"
		case err != nil:
			cn.log.Error("record heartbeat", slog.Any("error", err))
			return worker.EndDisconnected, "internal error"
		}
		err = cn.write(ctx, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_HeartbeatAck{
			HeartbeatAck: &workerv1.WorkerHeartbeatAck{Sequence: hb.GetSequence()},
		}})
		if err != nil {
			return worker.EndDisconnected, ""
		}
	}
}

func (cn conn) readHello(ctx context.Context) (worker.Hello, error) {
	ctx, cancel := context.WithTimeout(ctx, helloTimeout)
	defer cancel()
	msg, err := cn.read(ctx)
	if err != nil {
		return worker.Hello{}, err
	}
	h := msg.GetHello()
	if h == nil {
		return worker.Hello{}, errors.New("first frame is not a WorkerHello")
	}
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
	}, nil
}

// end ends the session even when ctx is already cancelled (shutdown).
func (cn conn) end(ctx context.Context, sessionID string, reason worker.EndReason) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ioTimeout)
	defer cancel()
	if err := cn.h.Service.End(ctx, sessionID, reason); err != nil {
		// The sweeper will end it as heartbeat_timeout instead.
		cn.log.Error("end worker session", slog.Any("error", err))
	}
}

type protoError struct{ error }

func (cn conn) read(ctx context.Context) (*workerv1.WorkerMessage, error) {
	typ, data, err := cn.c.Read(ctx)
	if err != nil {
		return nil, err
	}
	if typ != websocket.MessageBinary {
		return nil, protoError{errors.New("text frame")}
	}
	var msg workerv1.WorkerMessage
	if err := proto.Unmarshal(data, &msg); err != nil {
		return nil, protoError{err}
	}
	return &msg, nil
}

func (cn conn) write(ctx context.Context, msg *workerv1.ControlPlaneMessage) error {
	data, err := proto.Marshal(msg)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, ioTimeout)
	defer cancel()
	return cn.c.Write(ctx, websocket.MessageBinary, data)
}
