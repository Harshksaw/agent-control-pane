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
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/sync/errgroup"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/heartbeat"
)

// ErrRejected means the control plane refused the hello, for a reason other
// than another instance's connection. Run retries it at its longest backoff
// (the control plane may be rolled back, or the worker updated); only the
// REASON_UNAUTHORIZED refusal, which also wraps ErrCredentialRefused, stops
// it.
var ErrRejected = errors.New("control plane rejected worker hello")

// ErrAnotherInstance means the control plane refused the hello because
// another ro-worker process with this worker's identity holds its
// connection: a second copy, such as a copied state directory on another
// machine, or this machine's previous process whose connection has not
// timed out yet. Retryable: Run keeps retrying with its normal backoff and
// gets in once that connection ends. It never exits for this.
var ErrAnotherInstance = errors.New("another instance of this worker is connected to the control plane")

// ErrCredentialRefused means the control plane answered 401: the worker's
// secret was revoked or never valid. Retrying cannot help; the worker must
// join again, so Run stops.
var ErrCredentialRefused = errors.New("worker credential refused; run ro-worker join again")

// Config configures the connection.
type Config struct {
	// ControlPlaneURL is the control plane's base URL (http, https, ws or wss).
	ControlPlaneURL string
	// Secret is the worker's credential (rowk_…), sent as a bearer token on
	// every dial. The control plane refuses a connection without a live one.
	Secret string
	Hello  *workerv1.WorkerHello
	Log    *slog.Logger
	// MinBackoff and MaxBackoff bound the reconnect delay. Zero values use
	// defaults (500ms, 30s).
	MinBackoff, MaxBackoff time.Duration
	// InstanceRetry is the delay before a hello refused because another
	// instance holds the connection is sent again, jittered between half
	// and all of it, for the first InstanceWindow of such refusals in a row;
	// after that they are retried on the backoff. Zero values use the
	// defaults (2s, 1m: twice the control plane's default heartbeat
	// timeout, after which the other connection has ended unless it is
	// alive).
	InstanceRetry, InstanceWindow time.Duration
	// RejectedRetry is the delay before any other refused hello is sent
	// again, jittered between half and all of it and at most MaxBackoff.
	// Zero uses the default (10s).
	RejectedRetry time.Duration
	// OnWelcome, if set, is called after each successful handshake.
	OnWelcome func(*workerv1.WorkerWelcome)
	// Session, if set, follows each connection and receives the control
	// plane's session messages. Nil means the worker has no terminal support.
	Session Hooks
	// Executions, if set, runs supervised executions. It follows only the
	// connections whose welcome lists managed_runs, and receives the control
	// plane's execution messages on them; on any other connection it is
	// never handed a send function, so it cannot send one. The hello should
	// list managed_runs exactly when this is set.
	Executions Hooks
	// Files, if set, answers the file browser's requests (D-047). Like
	// Executions, it follows only the connections whose welcome lists
	// file_browser, and receives FilesRequest frames on them. The hello
	// should list file_browser exactly when this is set.
	Files Hooks
	// Updates, if set, answers the dashboard's update commands and reports
	// the worker's update status (D-056). Like Files, it follows only the
	// connections whose welcome lists update_control. The hello should list
	// update_control exactly when this is set.
	Updates Hooks
	// Usage, if set, sends the worker's AI usage reports (D-053). Like Files,
	// it follows only the connections whose welcome lists usage. The hello
	// should list usage exactly when this is set.
	Usage Hooks
	// UsageInstall, if set, installs CodeBurn when the owner asks from the
	// dashboard and reports where it stands (D-089). Like Files, it follows
	// only the connections whose welcome lists usage_reader_install. The
	// hello should list usage_reader_install exactly when this is set.
	UsageInstall Hooks
	// Restart, if set, answers the dashboard's Restart worker (D-057). Like
	// Files, it follows only the connections whose welcome lists
	// worker_restart. The hello should list worker_restart exactly when
	// this is set.
	Restart RestartHooks
	// Home, if set, sends the Home agent's commands and receives their
	// answers (D-046). Like Files, it follows only the connections whose
	// welcome lists home_agent. The hello should list home_agent exactly
	// when this is set.
	Home Hooks
	// Diffs, if set, answers the control plane's DiffRequest for ended
	// executions (plan task A10). It follows only the connections whose
	// welcome lists both managed_runs and run_diffs. The hello should list
	// run_diffs exactly when this is set, with managed_runs.
	Diffs Hooks
	// Context, if set, takes files for a project's context slot (D-069). It
	// follows only the connections whose welcome lists context_slot. The
	// hello should list context_slot exactly when this is set.
	Context Hooks
}

// BulkHooks are Hooks that send bulk frames (run diff parts) and wait for
// room when the bulk queue is full: BulkRoom, called before Connected,
// hands them a channel that receives a value each time the writer takes a
// bulk frame. Signals coalesce, so a waiter should still offer again now
// and then.
type BulkHooks interface {
	Hooks
	BulkRoom(room <-chan struct{})
}

// RestartHooks are Hooks that also hear when a WorkerRestartReply has been
// written to the connection, so an accepted restart can wait until the
// control plane is sure to read the acceptance.
type RestartHooks interface {
	Hooks
	// Written runs on the writer goroutine after reply is on the wire. It
	// must not block.
	Written(reply *workerv1.WorkerRestartReply)
}

// Hooks lets a long-lived session runtime follow each connection. All
// methods are called from the connection's goroutines and must not block.
type Hooks interface {
	// Connected runs after each welcome, with the features the control
	// plane listed and the queue to send through.
	Connected(features []string, send func(*workerv1.WorkerMessage) bool)
	// Disconnected runs when the connection ends, before any reconnect.
	Disconnected()
	// Handle receives every session message from the control plane.
	Handle(msg *workerv1.ControlPlaneMessage)
}

// Queue sizes for the single writer. Control frames (heartbeats and session
// announces) have their own small queue, which the writer always drains
// first, so a backlog of terminal output can delay them by at most the one
// frame being written. Bulk frames (run diff parts, plan task A10) have a
// small queue of their own, which the writer drains only when neither of
// the others has a frame waiting: their sender waits for room instead of
// filling the data queue, so a 20 MiB diff never crowds out terminal
// output, nor delays a heartbeat by more than the one frame being written.
const (
	outboundQueue = 256
	controlQueue  = 16
	bulkQueue     = 8
)

// unsentLimit is how many bytes of a connection's writes the kernel may hold
// unsent (see limitUnsent): two maximum frames.
const unsentLimit = 2 * workerws.MaxFrameBytes

const handshakeTimeout = 10 * time.Second

// Run keeps a session open until ctx ends. It returns nil on shutdown, and
// ErrCredentialRefused if the control plane refuses the worker's secret or
// its identity (REASON_UNAUTHORIZED), the only refusals retrying cannot
// mend. Every other refusal is retried, and so the worker keeps running
// without a service manager to restart it (review A4-2):
//   - another instance holds the worker's connection (ErrAnotherInstance):
//     every InstanceRetry for the first InstanceWindow of refusals in a
//     row, since that connection ends at its goodbye or the heartbeat
//     timeout and the worker should get in soon after (review A4-1); then
//     on the growing backoff, since each refusal costs the control plane a
//     credential check and a write, and a copy that never goes away (a
//     cloned state directory) must not hammer it;
//   - any other refusal (ErrRejected: a protocol version this control plane
//     does not speak, an invalid hello, a reason this worker does not
//     know): every RejectedRetry, logged as an error when it first happens
//     or its reason changes, until the control plane or the worker changes.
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
	instanceRetry := orDefault(cfg.InstanceRetry, 2*time.Second)
	instanceWindow := orDefault(cfg.InstanceWindow, time.Minute)
	rejectedRetry := min(orDefault(cfg.RejectedRetry, 10*time.Second), maxB)
	backoff := minB
	var instanceSince time.Time // the first of the current run of instance refusals
	var lastRejection string    // the last ErrRejected, to log a change as an error
	for {
		established, err := session(ctx, endpoint, cfg)
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, ErrCredentialRefused) {
			return err
		}
		if established {
			backoff = minB
		}
		if !errors.Is(err, ErrAnotherInstance) {
			instanceSince = time.Time{}
		}
		if !errors.Is(err, ErrRejected) {
			lastRejection = ""
		}
		var delay time.Duration
		switch {
		case errors.Is(err, ErrAnotherInstance) && (instanceSince.IsZero() || time.Since(instanceSince) < instanceWindow):
			if instanceSince.IsZero() {
				instanceSince = time.Now()
			}
			delay = halfJitter(instanceRetry)
			cfg.Log.Warn("another copy of this worker is connected to the control plane; retrying until its connection ends",
				slog.String("instance_id", cfg.Hello.GetInstanceId()), slog.Any("error", err), slog.Duration("retry_in", delay))
		case errors.Is(err, ErrRejected):
			delay = halfJitter(rejectedRetry)
			level := slog.LevelWarn
			if err.Error() != lastRejection {
				level, lastRejection = slog.LevelError, err.Error()
			}
			cfg.Log.Log(ctx, level, "the control plane refused this worker's hello; retrying",
				slog.Any("error", err), slog.Duration("retry_in", delay))
		default:
			// Full jitter keeps a fleet from reconnecting in lockstep after a
			// control-plane restart.
			delay = max(time.Duration(rand.Int64N(int64(backoff))+1), time.Millisecond)
			if errors.Is(err, ErrAnotherInstance) {
				cfg.Log.Warn("another copy of this worker is still connected to the control plane; retrying with backoff",
					slog.String("instance_id", cfg.Hello.GetInstanceId()), slog.Any("error", err), slog.Duration("retry_in", delay))
			} else {
				cfg.Log.Warn("control plane connection lost; reconnecting",
					slog.Any("error", err), slog.Duration("retry_in", delay))
			}
			backoff = min(backoff*2, maxB)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
	}
}

func orDefault(d, def time.Duration) time.Duration {
	if d <= 0 {
		return def
	}
	return d
}

// halfJitter is a delay between half and all of d, and at least 1 ms.
func halfJitter(d time.Duration) time.Duration {
	return max(d/2+time.Duration(rand.Int64N(int64(d/2)+1)), time.Millisecond)
}

// session runs one connection. established reports whether the handshake
// completed, which resets the backoff.
func session(ctx context.Context, endpoint string, cfg Config) (established bool, err error) {
	dctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	opts := &websocket.DialOptions{HTTPClient: dialClient}
	if cfg.Secret != "" {
		opts.HTTPHeader = http.Header{"Authorization": []string{"Bearer " + cfg.Secret}}
	}
	conn, resp, err := websocket.Dial(dctx, endpoint, opts)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			return false, ErrCredentialRefused
		}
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
		slog.String("worker_release", welcome.GetWorkerRelease()),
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

	// Only the writer goroutine below touches conn. Every outbound frame
	// reaches it through one of two queues: control for heartbeats and
	// announces, out for everything else.
	control := make(chan *workerv1.WorkerMessage, controlQueue)
	out := make(chan *workerv1.WorkerMessage, outboundQueue)
	bulk := make(chan *workerv1.WorkerMessage, bulkQueue)
	// bulkRoom is signalled each time the writer takes a bulk frame.
	bulkRoom := make(chan struct{}, 1)

	// send enqueues msg, reporting whether it was accepted. A full queue means
	// the connection cannot keep up; the caller decides what to drop. Never
	// block here: blocking would stall whatever produced the message, and for
	// terminal output that means stalling the agent itself.
	send := func(msg *workerv1.WorkerMessage) bool {
		q := out
		switch {
		case controlFrame(msg):
			q = control
		case bulkFrame(msg):
			q = bulk
		}
		select {
		case q <- msg:
			return true
		default:
			return false
		}
	}

	// Restart requests flow only when the control plane listed
	// worker_restart. Decided before the writer starts, which tells the
	// hook when its reply is written.
	restart := cfg.Restart
	if restart != nil && !slices.Contains(welcome.GetFeatures(), workerws.FeatureWorkerRestart) {
		restart = nil
	}

	g, gctx := errgroup.WithContext(connCtx)
	g.Go(func() error {
		for {
			var msg *workerv1.WorkerMessage
			// Control frames first, whenever any are waiting; bulk frames
			// only when nothing else is.
			select {
			case msg = <-control:
			default:
				select {
				case msg = <-control:
				case msg = <-out:
				default:
					select {
					case <-gctx.Done():
						return gctx.Err()
					case msg = <-control:
					case msg = <-out:
					case msg = <-bulk:
						// A bulk sender waiting for room may go on.
						select {
						case bulkRoom <- struct{}{}:
						default:
						}
					}
				}
			}
			if err := workerws.Write(gctx, conn, msg); err != nil {
				if errors.Is(err, workerws.ErrUnencodable) {
					// A bug upstream, never the content: say which body.
					log.Error("dropped a frame that cannot be encoded",
						slog.String("body", fmt.Sprintf("%T", msg.GetBody())), slog.Any("error", err))
					continue
				}
				return err
			}
			if r := msg.GetWorkerRestartReply(); r != nil && restart != nil {
				restart.Written(r)
			}
		}
	})
	g.Go(func() error {
		return heartbeat.Run(gctx, interval, func(_ context.Context, seq uint64) error {
			ok := send(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_Heartbeat{
				Heartbeat: &workerv1.WorkerHeartbeat{WorkerSessionId: welcome.GetWorkerSessionId(), Sequence: seq},
			}})
			if !ok {
				// The control queue only fills if the writer is stuck, and the
				// session timeout spans several intervals, so skipping one beat
				// is safe. Ending the connection here would be worse.
				log.Warn("outbound queue full; heartbeat skipped", slog.Uint64("sequence", seq))
				return nil
			}
			log.Debug("heartbeat queued", slog.Uint64("sequence", seq))
			return nil
		})
	})
	if cfg.Session != nil {
		cfg.Session.Connected(welcome.GetFeatures(), send)
		defer cfg.Session.Disconnected()
	}
	// Execution messages flow only when the control plane listed
	// managed_runs; otherwise the executor is not told of this connection.
	executions := cfg.Executions
	if executions != nil && !slices.Contains(welcome.GetFeatures(), workerws.FeatureManagedRuns) {
		executions = nil
	}
	if executions != nil {
		executions.Connected(welcome.GetFeatures(), send)
		defer executions.Disconnected()
	}
	// File requests flow only when the control plane listed file_browser.
	files := cfg.Files
	if files != nil && !slices.Contains(welcome.GetFeatures(), workerws.FeatureFileBrowser) {
		files = nil
	}
	if files != nil {
		files.Connected(welcome.GetFeatures(), send)
		defer files.Disconnected()
	}
	// Update commands flow only when the control plane listed update_control.
	updates := cfg.Updates
	if updates != nil && !slices.Contains(welcome.GetFeatures(), workerws.FeatureUpdateControl) {
		updates = nil
	}
	if updates != nil {
		updates.Connected(welcome.GetFeatures(), send)
		defer updates.Disconnected()
	}
	// Usage reports flow only when the control plane listed usage.
	usage := cfg.Usage
	if usage != nil && !slices.Contains(welcome.GetFeatures(), workerws.FeatureUsage) {
		usage = nil
	}
	if usage != nil {
		usage.Connected(welcome.GetFeatures(), send)
		defer usage.Disconnected()
	}
	// CodeBurn installs flow only when the control plane listed them.
	usageInstall := cfg.UsageInstall
	if usageInstall != nil && !slices.Contains(welcome.GetFeatures(), workerws.FeatureUsageReaderInstall) {
		usageInstall = nil
	}
	if usageInstall != nil {
		usageInstall.Connected(welcome.GetFeatures(), send)
		defer usageInstall.Disconnected()
	}
	if restart != nil {
		restart.Connected(welcome.GetFeatures(), send)
		defer restart.Disconnected()
	}
	// Home commands flow only when the control plane listed home_agent.
	home := cfg.Home
	if home != nil && !slices.Contains(welcome.GetFeatures(), workerws.FeatureHomeAgent) {
		home = nil
	}
	if home != nil {
		home.Connected(welcome.GetFeatures(), send)
		defer home.Disconnected()
	}
	// Diff requests flow only when the control plane listed managed_runs
	// and run_diffs.
	diffs := cfg.Diffs
	if diffs != nil && (!slices.Contains(welcome.GetFeatures(), workerws.FeatureManagedRuns) ||
		!slices.Contains(welcome.GetFeatures(), workerws.FeatureRunDiffs)) {
		diffs = nil
	}
	if diffs != nil {
		if b, ok := diffs.(BulkHooks); ok {
			b.BulkRoom(bulkRoom)
		}
		diffs.Connected(welcome.GetFeatures(), send)
		defer diffs.Disconnected()
	}
	// Context slot requests flow only when the control plane listed
	// context_slot.
	contextSlot := cfg.Context
	if contextSlot != nil && !slices.Contains(welcome.GetFeatures(), workerws.FeatureContextSlot) {
		contextSlot = nil
	}
	if contextSlot != nil {
		contextSlot.Connected(welcome.GetFeatures(), send)
		defer contextSlot.Disconnected()
	}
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
			if workerws.IsExecutionMessage(&msg) {
				// Like session traffic, not an ack.
				if executions != nil {
					executions.Handle(&msg)
				}
				continue
			}
			switch msg.GetBody().(type) {
			case *workerv1.ControlPlaneMessage_HeartbeatAck:
				wd.Kick()
			case *workerv1.ControlPlaneMessage_SessionAssigned,
				*workerv1.ControlPlaneMessage_SessionAttach,
				*workerv1.ControlPlaneMessage_SessionInput,
				*workerv1.ControlPlaneMessage_SessionResize,
				*workerv1.ControlPlaneMessage_SessionStart,
				*workerv1.ControlPlaneMessage_SessionEnd:
				// Not an ack: only HeartbeatAck proves the control plane is
				// reading what this worker writes, so session traffic leaves
				// the watchdog alone.
				if cfg.Session != nil {
					cfg.Session.Handle(&msg)
				}
			case *workerv1.ControlPlaneMessage_FilesRequest:
				// Not an ack either. Unanswered without the feature, as a
				// body this worker did not negotiate.
				if files != nil {
					files.Handle(&msg)
				}
			case *workerv1.ControlPlaneMessage_UpdateCommand:
				// Not an ack either. Unanswered without the feature.
				if updates != nil {
					updates.Handle(&msg)
				}
			case *workerv1.ControlPlaneMessage_WorkerRestart:
				// Not an ack either. Unanswered without the feature.
				if restart != nil {
					restart.Handle(&msg)
				}
			case *workerv1.ControlPlaneMessage_UsageReaderInstall:
				// Not an ack either. Unanswered without the feature.
				if usageInstall != nil {
					usageInstall.Handle(&msg)
				}
			case *workerv1.ControlPlaneMessage_DiffRequest:
				// Not an ack either. Unanswered without the feature.
				if diffs != nil {
					diffs.Handle(&msg)
				}
			case *workerv1.ControlPlaneMessage_ContextRequest:
				// Not an ack either. Unanswered without the feature.
				if contextSlot != nil {
					contextSlot.Handle(&msg)
				}
			case *workerv1.ControlPlaneMessage_HomeCommandResult:
				// Not an ack either. Dropped without the feature.
				if home != nil {
					home.Handle(&msg)
				}
			default:
				// A body this worker does not know: a newer control plane, or a
				// nil body from an unknown oneof field. Never a reason to drop
				// the connection.
				log.Debug("ignoring unknown frame from control plane",
					slog.String("body", fmt.Sprintf("%T", msg.GetBody())))
			}
		}
	})
	err = g.Wait()
	if ctx.Err() != nil {
		log.Info("disconnected from control plane")
		return true, nil
	}
	return true, err
}

// controlFrame reports whether msg goes on the control queue, which the
// writer drains first: heartbeats, session announces, restart replies
// (D-057, which the control plane waits 10 s for) and context slot replies
// (D-069: few and small, and a lost one stalls an upload or reports a stored
// file as failed) only. Everything else waits on the data queue, terminal
// output and file browser replies included, so a 512 KiB preview cannot
// delay a heartbeat (D-047).
func controlFrame(msg *workerv1.WorkerMessage) bool {
	switch msg.GetBody().(type) {
	case *workerv1.WorkerMessage_Heartbeat, *workerv1.WorkerMessage_SessionAnnounce, *workerv1.WorkerMessage_WorkerRestartReply,
		*workerv1.WorkerMessage_ContextReply:
		return true
	}
	return false
}

// bulkFrame reports whether msg goes on the bulk queue, which the writer
// drains only when the other two are empty: run diff parts (plan task A10).
func bulkFrame(msg *workerv1.WorkerMessage) bool {
	_, ok := msg.GetBody().(*workerv1.WorkerMessage_DiffReply)
	return ok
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
		switch b.Rejected.GetReason() {
		case workerv1.WorkerRejected_REASON_ANOTHER_INSTANCE_CONNECTED:
			// Not ErrRejected: the other instance's connection will end.
			return nil, fmt.Errorf("%w: %s", ErrAnotherInstance, b.Rejected.GetDetail())
		case workerv1.WorkerRejected_REASON_UNAUTHORIZED:
			// The secret belongs to another worker: as hopeless as a 401.
			err := fmt.Errorf("%w: %s: %s", ErrRejected, b.Rejected.GetReason(), b.Rejected.GetDetail())
			return nil, fmt.Errorf("%w (%w)", ErrCredentialRefused, err)
		}
		return nil, fmt.Errorf("%w: %s: %s", ErrRejected, b.Rejected.GetReason(), b.Rejected.GetDetail())
	default:
		return nil, fmt.Errorf("unexpected handshake reply %T", b)
	}
}

// dialClient dials the control plane with the unsent-bytes cap applied to
// every connection, and never follows a redirect: the handshake carries the
// worker's secret, which Go would resend to the same host on another scheme
// or port. Otherwise it behaves like http.DefaultClient (proxy from the
// environment, TLS defaults).
var dialClient = func() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	d := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(_, _ string, c syscall.RawConn) error {
			return limitUnsent(c)
		},
	}
	tr.DialContext = d.DialContext
	return &http.Client{Transport: tr, CheckRedirect: noRedirects}
}()

// noRedirects makes a client return a redirect as the response instead of
// following it.
func noRedirects(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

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
