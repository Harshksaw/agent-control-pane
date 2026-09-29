// Package workerws is the WebSocket binding of the orchestrator.worker.v1
// protocol, shared by the control-plane gateway and the ro-worker client so
// neither has to import the other.
//
// Binding rules:
//   - The worker dials Path on the control plane (http→ws, https→wss).
//   - Each WebSocket message is one binary frame holding one protobuf
//     message: WorkerMessage from worker, ControlPlaneMessage from control
//     plane.
//   - The first worker frame must be a WorkerHello; the first control-plane
//     frame is a WorkerWelcome or a WorkerRejected.
//   - Application close codes are listed below.
package workerws

import (
	"context"
	"errors"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"
)

// Path is where the control plane accepts worker connections.
const Path = "/worker/v1/connect"

// MaxFrameBytes bounds a single frame.
const MaxFrameBytes = 64 << 10

// Application close codes (RFC 6455 reserves 4000-4999 for applications).
const (
	// CloseProtocolViolation: bad frame, missing hello, or wrong session id.
	// Reconnecting without fixing the client will fail again.
	CloseProtocolViolation websocket.StatusCode = 4400
	// CloseRejected: the hello was refused; a WorkerRejected frame preceded it.
	CloseRejected websocket.StatusCode = 4401
	// CloseSessionEnded: the session was superseded or timed out. The worker
	// should reconnect and open a new session.
	CloseSessionEnded websocket.StatusCode = 4409
)

// ErrBadFrame means a frame was not a binary protobuf message of the
// expected type.
var ErrBadFrame = errors.New("workerws: malformed frame")

// ErrTimeout means no frame arrived within the read timeout.
var ErrTimeout = errors.New("workerws: read timeout")

const writeTimeout = 5 * time.Second

// Read reads one frame into msg, waiting at most timeout.
func Read(ctx context.Context, conn *websocket.Conn, timeout time.Duration, msg proto.Message) error {
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	typ, data, err := conn.Read(rctx)
	if err != nil {
		if ctx.Err() == nil && rctx.Err() == context.DeadlineExceeded {
			return ErrTimeout
		}
		return err
	}
	if typ != websocket.MessageBinary {
		return ErrBadFrame
	}
	if err := proto.Unmarshal(data, msg); err != nil {
		return ErrBadFrame
	}
	return nil
}

// Write sends msg as one binary frame.
func Write(ctx context.Context, conn *websocket.Conn, msg proto.Message) error {
	data, err := proto.Marshal(msg)
	if err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return conn.Write(wctx, websocket.MessageBinary, data)
}
