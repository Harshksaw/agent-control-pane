// Package connection maintains the worker's outbound connection to the
// control plane: dial, hello/welcome handshake, heartbeats, and reconnection
// with capped exponential backoff and jitter.
//
// The worker only ever dials out (ADR 0003). Each successful handshake is a
// new worker session; the worker never resumes an old session, because the
// control plane may already have ended it and moved its work elsewhere.
package connection

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/sync/errgroup"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/heartbeat"
)

// ErrRejected means the control plane refused the hello. Retrying with the
// same hello will fail again, so Run stops.
var ErrRejected = errors.New("control plane rejected worker hello")

// Config configures the connection.
type Config struct {
	// ControlPlaneURL is the control plane's base URL (http, https, ws or wss).
	ControlPlaneURL string
	Hello           *workerv1.WorkerHello
	Log             *slog.Logger
	// MinBackoff and MaxBackoff bound the reconnect delay. Zero values use
	// defaults (500ms, 30s).
	MinBackoff, MaxBackoff time.Duration
	// OnWelcome, if set, is called after each successful handshake.
	OnWelcome func(*workerv1.WorkerWelcome)
}

const handshakeTimeout = 10 * time.Second

// Run keeps a session open until ctx ends. It returns nil on shutdown and a
// wrapped ErrRejected if the control plane refuses the worker.
func Run(ctx context.Context, cfg Config) error {
	endpoint, err := endpointURL(cfg.ControlPlaneURL)
	if err != nil {
		return err
	}
	minB, maxB := cfg.MinBackoff, cfg.MaxBackoff
	if minB <= 0 {
		minB = 500 * time.Millisecond
	}
	if maxB <= 0 {
		maxB = 30 * time.Second
	}
	backoff := minB
	for {
		established, err := session(ctx, endpoint, cfg)
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, ErrRejected) {
			return err
		}
		if established {
			backoff = minB
		}
		// Full jitter keeps a fleet from reconnecting in lockstep after a
		// control-plane restart.
		delay := time.Duration(rand.Int64N(int64(backoff)) + 1)
		cfg.Log.Warn("control plane connection lost; reconnecting",
			slog.Any("error", err), slog.Duration("retry_in", delay))
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
		backoff = min(backoff*2, maxB)
	}
}

// session runs one connection. established reports whether the handshake
// completed, which resets the backoff.
func session(ctx context.Context, endpoint string, cfg Config) (established bool, err error) {
	dctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	conn, _, err := websocket.Dial(dctx, endpoint, nil)
	if err != nil {
		return false, fmt.Errorf("dial %s: %w", endpoint, err)
	}
	defer conn.CloseNow()
	conn.SetReadLimit(workerws.MaxFrameBytes)

	// Reads and writes use a connection-scoped context; shutdown is signalled
	// by closing the connection with a normal close frame, so the control
	// plane records a clean exit instead of a dropped connection.
	connCtx, cancelConn := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelConn()
	stopShutdownWatch := context.AfterFunc(ctx, func() {
		_ = conn.Close(websocket.StatusNormalClosure, "worker shutting down")
	})
	defer stopShutdownWatch()

	welcome, err := handshake(connCtx, conn, cfg.Hello)
	if err != nil {
		return false, err
	}
	log := cfg.Log.With(slog.String(logging.WorkerSessionID, welcome.GetWorkerSessionId()))
	log.Info("registered with control plane",
		slog.String("protocol_version", welcome.GetSelectedProtocolVersion()),
		slog.String("server_version", welcome.GetServerVersion()),
		slog.Uint64("heartbeat_interval_seconds", uint64(welcome.GetHeartbeatIntervalSeconds())))
	if cfg.OnWelcome != nil {
		cfg.OnWelcome(welcome)
	}

	interval := time.Duration(welcome.GetHeartbeatIntervalSeconds()) * time.Second
	if interval <= 0 {
		return true, errors.New("control plane sent a zero heartbeat interval")
	}
	// Three missed acks means the connection is dead even if TCP has not
	// noticed yet.
	wd := workerws.NewWatchdog(conn, 3*interval, websocket.StatusGoingAway, "no heartbeat ack")
	defer wd.Stop()

	g, gctx := errgroup.WithContext(connCtx)
	g.Go(func() error {
		return heartbeat.Run(gctx, interval, func(ctx context.Context, seq uint64) error {
			err := workerws.Write(ctx, conn, &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_Heartbeat{
				Heartbeat: &workerv1.WorkerHeartbeat{WorkerSessionId: welcome.GetWorkerSessionId(), Sequence: seq},
			}})
			if err == nil {
				log.Debug("heartbeat sent", slog.Uint64("sequence", seq))
			}
			return err
		})
	})
	g.Go(func() error {
		for {
			var msg workerv1.ControlPlaneMessage
			if err := workerws.Read(gctx, conn, &msg); err != nil {
				switch {
				case wd.Fired():
					return errors.New("no heartbeat ack from control plane")
				case websocket.CloseStatus(err) == workerws.CloseSessionEnded:
					return errors.New("control plane ended the session")
				}
				return err
			}
			if msg.GetHeartbeatAck() == nil {
				return fmt.Errorf("unexpected frame from control plane: %T", msg.GetBody())
			}
			wd.Kick()
		}
	})
	err = g.Wait()
	if ctx.Err() != nil {
		log.Info("disconnected from control plane")
		return true, nil
	}
	return true, err
}

func handshake(ctx context.Context, conn *websocket.Conn, hello *workerv1.WorkerHello) (*workerv1.WorkerWelcome, error) {
	if err := workerws.Write(ctx, conn, &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_Hello{Hello: hello}}); err != nil {
		return nil, fmt.Errorf("send hello: %w", err)
	}
	wd := workerws.NewWatchdog(conn, handshakeTimeout, websocket.StatusGoingAway, "no welcome")
	defer wd.Stop()
	var reply workerv1.ControlPlaneMessage
	if err := workerws.Read(ctx, conn, &reply); err != nil {
		return nil, fmt.Errorf("await welcome: %w", err)
	}
	switch b := reply.GetBody().(type) {
	case *workerv1.ControlPlaneMessage_Welcome:
		return b.Welcome, nil
	case *workerv1.ControlPlaneMessage_Rejected:
		return nil, fmt.Errorf("%w: %s: %s", ErrRejected, b.Rejected.GetReason(), b.Rejected.GetDetail())
	default:
		return nil, fmt.Errorf("unexpected handshake reply %T", b)
	}
}

// endpointURL turns a control-plane base URL into the worker WebSocket URL.
func endpointURL(base string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("parse control plane url: %w", err)
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("control plane url %q: scheme must be http, https, ws or wss", base)
	}
	u.Path = strings.TrimRight(u.Path, "/") + workerws.Path
	return u.String(), nil
}
