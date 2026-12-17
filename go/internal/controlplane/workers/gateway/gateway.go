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
//	  | <-------- WorkerWelcome -- |  (or WorkerRejected, then close 4401)
//	  | -- WorkerHeartbeat ------> |  ExecutionLiveness.Heard, then record
//	  |                            |  liveness (a store failure keeps the
//	  |                            |  connection: failure model F10)
//	  | <---- WorkerHeartbeatAck - |
//	  | -- SessionAnnounce ------> |  SessionHandler.Announce
//	  | <------ SessionAssigned -- |
//	  | -- Session{Output,...} --> |  SessionHandler.FromWorker
//	  | <-- Session{Input,...} --- |  Registry.Send, from elsewhere
//	  |           ...              |
//	  | -- Execution*, ... ------> |  ExecutionHandler.FromWorker, if both
//	  | <-- ExecutionDispatch, ... |  sides negotiated managed_runs
//	  | -- close / silence ------> |  end session (closed_by_worker,
//	                                   disconnected, or heartbeat_timeout)
//
// One process speaks for a worker at a time. Each ro-worker process sends a
// random instance_id in its hello. A hello from the live connection's
// instance is a reconnect: it opens a new session, which supersedes the old
// one, and replaces the connection. A hello from a different instance while
// the live connection stands is a second copy of the worker, on this machine
// or another (failure model F12). It is refused before any session is
// opened, with WorkerRejected{REASON_ANOTHER_INSTANCE_CONNECTED} and close
// code 4401 (workerws.CloseRejected), and the worker retries every few
// seconds for a minute, then with backoff (connection.Run). It
// gets in once the live connection ends: at once after a clean goodbye or
// when the connection closes (a killed process's kernel closes its socket),
// or after the heartbeat timeout when it goes silent without closing (the
// machine crashed or hung, or the network is partitioned). The cost: a worker
// restarted while its old connection is still open, as a new instance, waits
// up to the session timeout (30 s by default) before it reconnects, terminal
// sessions included.
package gateway

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/release"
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
	// FromWorker receives SessionOutput, SessionSnapshot and SessionStatus;
	// on a connection that negotiated parallel terminals,
	// SessionCommandRefused and ProjectsReport; and on one that negotiated
	// home_agent too, HomeCommand.
	FromWorker(ctx context.Context, workerID string, msg *workerv1.WorkerMessage)
	// WorkerGone runs once when the worker's connection ends. It does not run
	// for a connection that a newer one from the same worker replaced, since
	// the worker is still connected.
	WorkerGone(ctx context.Context, workerID string)
}

// Sender names who sent a message: the worker, the process (instance) that
// holds its connection, and the connection's worker session.
type Sender struct {
	WorkerID        string
	InstanceID      string
	WorkerSessionID string
}

// ExecutionHandler receives a worker's supervised-runs messages
// (orchestrator.execution.v1). The gateway calls it only for the worker's
// current connection, and only when that connection negotiated
// managed_runs. Which instance may report about which execution, including
// a restarted instance's one recovery end report, is the handler's to
// decide, not the gateway's: it routes every execution message from the
// current connection. Called from the connection's read loop; it must not
// block on the network.
type ExecutionHandler interface {
	FromWorker(ctx context.Context, from Sender, msg *workerv1.WorkerMessage)
}

// ExecutionLiveness is implemented by an ExecutionHandler that also follows
// a managed_runs connection's liveness, to keep each execution's "last
// heard" in memory (design §3). Both are called only for the worker's
// current connection, from its read loop, and must not block on the
// network.
type ExecutionLiveness interface {
	// Heard runs on every heartbeat, before the heartbeat is written to the
	// store, so a database outage never stops it (failure model F10).
	Heard(ctx context.Context, from Sender)
	// Gone runs once when the connection ends. Like
	// SessionHandler.WorkerGone, it does not run for a connection that a
	// newer one from the same worker replaced.
	Gone(ctx context.Context, from Sender)
}

// FilesHandler receives a worker's file browser replies (D-047). The gateway
// calls it only for the worker's current connection, and only when that
// connection negotiated file_browser. Called from the connection's read loop;
// it must not block.
type FilesHandler interface {
	// FromWorker takes a reply that arrived on connection conn.
	FromWorker(ctx context.Context, conn ConnID, workerID string, reply *workerv1.FilesReply)
	// ConnGone runs once for a connection that negotiated file_browser,
	// when a newer connection retires it or, failing that, when it ends: a
	// request sent on it can no longer be answered.
	ConnGone(ctx context.Context, conn ConnID)
}

// ContextHandler receives a worker's context slot replies (D-069). The gateway
// calls it only for the worker's current connection, and only when that
// connection negotiated context_slot. Called from the connection's read loop;
// it must not block.
type ContextHandler interface {
	// FromWorker takes a reply that arrived on connection conn.
	FromWorker(ctx context.Context, conn ConnID, workerID string, reply *workerv1.ContextReply)
	// ConnGone runs once for a connection that negotiated context_slot, when
	// a newer connection retires it or, failing that, when it ends.
	ConnGone(ctx context.Context, conn ConnID)
}

// DiffsHandler receives a worker's run diff parts (plan task A10). The
// gateway calls it only for the worker's current connection, and only when
// that connection negotiated managed_runs and run_diffs. Called from the
// connection's read loop; it must not block.
type DiffsHandler interface {
	// FromWorker takes a part that arrived on connection conn.
	FromWorker(ctx context.Context, conn ConnID, workerID string, reply *workerv1.DiffReply)
	// ConnGone runs once for a connection that negotiated run_diffs, when a
	// newer connection retires it or, failing that, when it ends.
	ConnGone(ctx context.Context, conn ConnID)
}

// UpdatesHandler receives a worker's update status (D-056) and its answers
// to Restart worker (D-057). The gateway calls it only for the worker's
// current connection, and only when that connection negotiated
// update_control, or worker_restart for RestartReply. Called from the
// connection's read loop; it must not block.
type UpdatesHandler interface {
	// FromWorker takes a status that arrived on connection conn.
	FromWorker(ctx context.Context, conn ConnID, workerID string, status *workerv1.UpdateStatus)
	// RestartReply takes a restart answer that arrived on connection conn.
	RestartReply(ctx context.Context, conn ConnID, workerID string, reply *workerv1.WorkerRestartReply)
	// UsageReaderStatus takes where the worker stands on CodeBurn, or its
	// answer to Install CodeBurn, that arrived on connection conn (D-089).
	UsageReaderStatus(ctx context.Context, conn ConnID, workerID string, status *workerv1.UsageReaderStatus)
	// ConnGone runs once for a connection that negotiated update_control,
	// worker_restart or usage_reader_install, when a newer connection retires it or, failing that,
	// when it ends: a command sent on it can no longer be answered, and its
	// status is stale.
	ConnGone(ctx context.Context, conn ConnID)
}

// UsageHandler receives a worker's AI usage reports (D-053). The gateway
// calls it only for the worker's current connection, and only when that
// connection negotiated usage, with the agent_type values the worker listed in
// its hello. Called from the connection's read loop; it must not block.
type UsageHandler interface {
	FromWorker(ctx context.Context, workerID string, agents []string, rep *workerv1.UsageReport)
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
	executions     ExecutionHandler
	files          FilesHandler
	contextSlot    ContextHandler
	diffs          DiffsHandler
	updates        UpdatesHandler
	usage          UsageHandler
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

// WithFiles makes h serve the file browser: its welcome lists file_browser,
// and file replies from a worker that listed it too go to f. Call it before
// h serves any connection.
func (h *Handler) WithFiles(f FilesHandler) *Handler {
	h.files = f
	return h
}

// WithContextSlot makes h relay context slot uploads (D-069): its welcome lists
// context_slot, and context replies from a worker that listed it too go to c.
// A worker that did not list it is sent no ContextRequest, and ignores the
// feature it does not know. Call it before h serves any connection.
func (h *Handler) WithContextSlot(c ContextHandler) *Handler {
	h.contextSlot = c
	return h
}

// WithDiffs makes h relay run diffs: with WithExecutions, its welcome lists
// run_diffs, and diff parts from a worker that listed managed_runs and
// run_diffs too go to d. Call it before h serves any connection.
func (h *Handler) WithDiffs(d DiffsHandler) *Handler {
	h.diffs = d
	return h
}

// WithUpdates makes h serve update control: its welcome lists
// update_control, auto_update_setting and worker_restart (D-057), and update
// statuses and restart answers from a worker that listed them too go to u.
// Call it before h serves any connection.
func (h *Handler) WithUpdates(u UpdatesHandler) *Handler {
	h.updates = u
	return h
}

// WithUsage makes h serve AI usage reports: its welcome lists usage, and
// reports from a worker that listed it too go to u. Call it before h serves
// any connection.
func (h *Handler) WithUsage(u UsageHandler) *Handler {
	h.usage = u
	return h
}

// WithExecutions makes h handle supervised runs: its welcome lists
// managed_runs, and execution messages from a worker that listed it too go
// to e. Call it before h serves any connection.
func (h *Handler) WithExecutions(e ExecutionHandler) *Handler {
	h.executions = e
	return h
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
	if len(hello.GetInstanceId()) > maxInstanceIDBytes {
		h.reject(ctx, conn, errInstanceIDTooLong)
		return
	}
	workerID := hello.GetWorkerId()

	// From here on only the writer goroutine writes to conn, except reject
	// below, which runs while nothing has been queued.
	out := newOutbound(outboundCapacity)
	out.instanceID = hello.GetInstanceId()
	out.managedRuns = h.executions != nil && slices.Contains(hello.GetCapabilities().GetFeatures(), workerws.FeatureManagedRuns)
	// The run user rides on managed runs (D-049): a worker lists it once its
	// self-check passed.
	out.runUser = out.managedRuns && slices.Contains(hello.GetCapabilities().GetFeatures(), workerws.FeatureIsolationRunUser)
	// So do run diffs (plan task A10).
	out.runDiffs = out.managedRuns && h.diffs != nil && slices.Contains(hello.GetCapabilities().GetFeatures(), workerws.FeatureRunDiffs)
	out.parallel = h.sessions != nil && slices.Contains(hello.GetCapabilities().GetFeatures(), workerws.FeatureParallelTerminals)
	out.maxTerminals = hello.GetCapabilities().GetMaxTerminalSessions()
	out.files = h.files != nil && slices.Contains(hello.GetCapabilities().GetFeatures(), workerws.FeatureFileBrowser)
	out.contextSlot = h.contextSlot != nil && slices.Contains(hello.GetCapabilities().GetFeatures(), workerws.FeatureContextSlot)
	out.updates = h.updates != nil && slices.Contains(hello.GetCapabilities().GetFeatures(), workerws.FeatureUpdateControl)
	// The auto-update switch rides on update control (D-057).
	out.autoUpdateSetting = out.updates && slices.Contains(hello.GetCapabilities().GetFeatures(), workerws.FeatureAutoUpdateSetting)
	out.restart = h.updates != nil && slices.Contains(hello.GetCapabilities().GetFeatures(), workerws.FeatureWorkerRestart)
	out.usage = h.usage != nil && slices.Contains(hello.GetCapabilities().GetFeatures(), workerws.FeatureUsage)
	// Install CodeBurn rides on usage and is a worker control (D-089).
	out.usageInstall = out.usage && h.updates != nil && slices.Contains(hello.GetCapabilities().GetFeatures(), workerws.FeatureUsageReaderInstall)
	// Home rides on parallel terminals: it starts and ends slots (D-046).
	out.home = out.parallel && slices.Contains(hello.GetCapabilities().GetFeatures(), workerws.FeatureHomeAgent)
	out.agents = slices.Clone(hello.GetCapabilities().GetAgents())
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
					if errors.Is(err, workerws.ErrUnencodable) {
						// A bug upstream, never the content: say which body.
						h.log.Error("dropped a frame that cannot be encoded", slog.String(logging.WorkerID, workerID),
							slog.String("body", fmt.Sprintf("%T", msg.GetBody())), slog.Any("error", err))
						continue
					}
					// The read loop sees the closed connection and ends.
					_ = conn.CloseNow()
					return
				}
			}
		}
	}()

	features := []string{workerws.FeatureWorkerRelease}
	if h.sessions != nil {
		features = append(features, workerws.FeatureTerminalSessions, workerws.FeatureParallelTerminals, workerws.FeatureHomeAgent)
	}
	if h.executions != nil {
		features = append(features, workerws.FeatureManagedRuns)
		if h.diffs != nil {
			features = append(features, workerws.FeatureRunDiffs)
		}
	}
	if h.files != nil {
		features = append(features, workerws.FeatureFileBrowser)
	}
	if h.contextSlot != nil {
		features = append(features, workerws.FeatureContextSlot)
	}
	if h.updates != nil {
		features = append(features, workerws.FeatureUpdateControl, workerws.FeatureAutoUpdateSetting, workerws.FeatureWorkerRestart)
	}
	if h.usage != nil {
		features = append(features, workerws.FeatureUsage)
		if h.updates != nil {
			features = append(features, workerws.FeatureUsageReaderInstall)
		}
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
			WorkerRelease:            offeredRelease(),
			SelectedProtocolVersion:  welcome.ProtocolVersion,
			HeartbeatIntervalSeconds: uint32(welcome.HeartbeatInterval / time.Second),
			Features:                 features,
		}}})
		return nil
	})
	if err != nil {
		stopWriter()
		<-writerDone
		if errors.Is(err, ErrAnotherInstance) {
			c, _ := h.reg.InstanceConflict(workerID)
			h.log.Warn("worker hello refused: a second copy of this worker is trying to connect",
				slog.String(logging.WorkerID, workerID),
				slog.String("instance_id", out.instanceID),
				slog.String("connected_instance_id", c.ConnectedInstanceID),
				slog.Uint64("refusals", c.Refusals))
		}
		h.reject(ctx, conn, err)
		return
	}
	log := h.log.With(slog.String(logging.WorkerID, workerID), slog.String(logging.WorkerSessionID, welcome.SessionID),
		slog.String("instance_id", out.instanceID))

	// The file browser hears this connection go once: when a newer one
	// retires it, or when it ends, whichever is first.
	filesGone := sync.OnceFunc(func() {
		if h.files == nil || !out.files {
			return
		}
		goneCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		h.files.ConnGone(goneCtx, out.id)
	})

	// The context slot hears this connection go once, like the file browser.
	contextGone := sync.OnceFunc(func() {
		if h.contextSlot == nil || !out.contextSlot {
			return
		}
		goneCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		h.contextSlot.ConnGone(goneCtx, out.id)
	})

	// Run diffs hear this connection go once, like the file browser.
	diffsGone := sync.OnceFunc(func() {
		if h.diffs == nil || !out.runDiffs {
			return
		}
		goneCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		h.diffs.ConnGone(goneCtx, out.id)
	})

	// Update control hears this connection go once, like the file browser.
	updatesGone := sync.OnceFunc(func() {
		if h.updates == nil || (!out.updates && !out.restart && !out.usageInstall) {
			return
		}
		goneCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		h.updates.ConnGone(goneCtx, out.id)
	})

	// A newer connection from the same worker retires this one, and revoking
	// the worker's credential disconnects it. Close it so the read loop ends;
	// a superseded session was already ended when the newer one opened.
	go func() {
		select {
		case <-out.Retired():
			// Nothing is sent on a retired connection, and its replies are
			// no longer routed, so its file calls fail now rather than after
			// the close handshake, which waits seconds for a worker that
			// stopped reading.
			filesGone()
			contextGone()
			diffsGone()
			updatesGone()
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

	from := Sender{WorkerID: workerID, InstanceID: out.instanceID, WorkerSessionID: welcome.SessionID}
	reason := h.loop(ctx, serverCtx, conn, from, out, log)

	stopWriter()
	<-writerDone
	unregister(func() {
		// Like closeSession, this must run even during shutdown.
		goneCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if h.sessions != nil {
			h.sessions.WorkerGone(goneCtx, workerID)
		}
		if live := h.liveness(out); live != nil {
			live.Gone(goneCtx, from)
		}
	})
	filesGone()
	contextGone()
	diffsGone()
	updatesGone()
	h.closeSession(log, welcome.SessionID, reason)
}

// loop handles frames until the connection ends and says why it ended.
func (h *Handler) loop(ctx, serverCtx context.Context, conn *websocket.Conn, from Sender, out *Outbound, log *slog.Logger) worker.EndReason {
	workerID, sessionID := from.WorkerID, from.WorkerSessionID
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

		if workerws.IsExecutionMessage(&msg) {
			wd.Kick()
			if !out.managedRuns {
				// Not negotiated: as unknown to this connection as a body
				// from a newer worker.
				log.Debug("ignoring execution message on a connection without managed_runs",
					slog.String("body", fmt.Sprintf("%T", msg.GetBody())))
				continue
			}
			if !h.reg.route(workerID, out, func() { h.executions.FromWorker(ctx, from, &msg) }) {
				return h.retired(log)
			}
			continue
		}

		switch b := msg.GetBody().(type) {
		case *workerv1.WorkerMessage_Heartbeat:
			if live := h.liveness(out); live != nil && b.Heartbeat.GetWorkerSessionId() == sessionID {
				if !h.reg.route(workerID, out, func() { live.Heard(ctx, from) }) {
					return h.retired(log)
				}
			}
			if reason, ok := h.heartbeat(ctx, conn, sessionID, b.Heartbeat, out, log); !ok {
				return reason
			}
			wd.Kick()
		case *workerv1.WorkerMessage_SessionAnnounce:
			wd.Kick()
			if h.sessions == nil {
				continue
			}
			if !out.home {
				// A role is read only where both sides listed home_agent.
				b.SessionAnnounce.Role = workerv1.SessionRole_SESSION_ROLE_UNSPECIFIED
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
		case *workerv1.WorkerMessage_SessionCommandRefused, *workerv1.WorkerMessage_ProjectsReport:
			wd.Kick()
			if h.sessions == nil || !out.parallel {
				log.Debug("ignoring a parallel terminals message on a connection without the feature",
					slog.String("body", fmt.Sprintf("%T", msg.GetBody())))
				continue
			}
			if !h.reg.route(workerID, out, func() { h.sessions.FromWorker(ctx, workerID, &msg) }) {
				return h.retired(log)
			}
		case *workerv1.WorkerMessage_HomeCommand:
			wd.Kick()
			if h.sessions == nil || !out.home {
				log.Debug("ignoring a Home command on a connection without the feature")
				continue
			}
			if !h.reg.route(workerID, out, func() { h.sessions.FromWorker(ctx, workerID, &msg) }) {
				return h.retired(log)
			}
		case *workerv1.WorkerMessage_FilesReply:
			wd.Kick()
			if h.files == nil || !out.files {
				log.Debug("ignoring a file browser reply on a connection without the feature")
				continue
			}
			if !h.reg.route(workerID, out, func() { h.files.FromWorker(ctx, out.id, workerID, b.FilesReply) }) {
				return h.retired(log)
			}
		case *workerv1.WorkerMessage_ContextReply:
			wd.Kick()
			if h.contextSlot == nil || !out.contextSlot {
				log.Debug("ignoring a context slot reply on a connection without the feature")
				continue
			}
			if !h.reg.route(workerID, out, func() { h.contextSlot.FromWorker(ctx, out.id, workerID, b.ContextReply) }) {
				return h.retired(log)
			}
		case *workerv1.WorkerMessage_DiffReply:
			wd.Kick()
			if h.diffs == nil || !out.runDiffs {
				log.Debug("ignoring a diff reply on a connection without run_diffs")
				continue
			}
			if !h.reg.route(workerID, out, func() { h.diffs.FromWorker(ctx, out.id, workerID, b.DiffReply) }) {
				return h.retired(log)
			}
		case *workerv1.WorkerMessage_UsageReport:
			wd.Kick()
			if h.usage == nil || !out.usage {
				log.Debug("ignoring a usage report on a connection without the feature")
				continue
			}
			if !h.reg.route(workerID, out, func() { h.usage.FromWorker(ctx, workerID, out.agents, b.UsageReport) }) {
				return h.retired(log)
			}
		case *workerv1.WorkerMessage_UpdateStatus:
			wd.Kick()
			if h.updates == nil || !out.updates {
				log.Debug("ignoring an update status on a connection without the feature")
				continue
			}
			if !h.reg.route(workerID, out, func() { h.updates.FromWorker(ctx, out.id, workerID, b.UpdateStatus) }) {
				return h.retired(log)
			}
		case *workerv1.WorkerMessage_WorkerRestartReply:
			wd.Kick()
			if h.updates == nil || !out.restart {
				log.Debug("ignoring a restart reply on a connection without the feature")
				continue
			}
			if !h.reg.route(workerID, out, func() { h.updates.RestartReply(ctx, out.id, workerID, b.WorkerRestartReply) }) {
				return h.retired(log)
			}
		case *workerv1.WorkerMessage_UsageReaderStatus:
			wd.Kick()
			if h.updates == nil || !out.usageInstall {
				log.Debug("ignoring a usage reader status on a connection without the feature")
				continue
			}
			if !h.reg.route(workerID, out, func() { h.updates.UsageReaderStatus(ctx, out.id, workerID, b.UsageReaderStatus) }) {
				return h.retired(log)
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

// liveness is the execution handler's liveness hook, for a connection that
// negotiated managed_runs.
func (h *Handler) liveness(out *Outbound) ExecutionLiveness {
	if !out.managedRuns {
		return nil
	}
	live, _ := h.executions.(ExecutionLiveness)
	return live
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
		// The store could not record it, most likely a database outage.
		// The worker is still here, so the connection stays and the beat is
		// acknowledged: a reconnect could not get in until the database
		// returns (opening a session needs it), and terminal bytes and
		// supervised runs do not need the database to keep going (failure
		// model F10). Once it returns, the next heartbeat finds the session
		// stale and ends it, and the worker reconnects.
		log.Error("record heartbeat; keeping the connection", slog.Any("error", err))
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
// Its session and execution messages are dropped: only the current connection speaks for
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

// maxInstanceIDBytes bounds WorkerHello.instance_id. ro-worker sends 32 hex
// characters; the bound only keeps a malformed hello out of the logs.
const maxInstanceIDBytes = 64

// errInstanceIDTooLong means the hello's instance_id exceeds
// maxInstanceIDBytes.
var errInstanceIDTooLong = errors.New("hello instance_id is too long")

// errCredentialRevoked means the credential was revoked after the check
// before the upgrade, while the hello was on its way.
var errCredentialRevoked = errors.New("worker credential revoked")

func (h *Handler) reject(ctx context.Context, conn *websocket.Conn, err error) {
	reason := workerv1.WorkerRejected_REASON_INVALID_HELLO
	switch {
	case errors.Is(err, errWrongWorker), errors.Is(err, errCredentialRevoked), errors.Is(err, worker.ErrRemoved):
		reason = workerv1.WorkerRejected_REASON_UNAUTHORIZED
	case errors.Is(err, worker.ErrUnsupportedProtocol):
		reason = workerv1.WorkerRejected_REASON_UNSUPPORTED_PROTOCOL_VERSION
	case errors.Is(err, ErrAnotherInstance):
		reason = workerv1.WorkerRejected_REASON_ANOTHER_INSTANCE_CONNECTED
	case errors.Is(err, errInstanceIDTooLong),
		errors.Is(err, worker.ErrInvalidWorkerID), errors.Is(err, worker.ErrMissingPlatform), errors.Is(err, worker.ErrMissingVersion):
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

// offeredRelease is the release workers are offered (D-033, D-040): the one
// stamped into this build if it is a final release, otherwise none. It is
// not Version: between releases that is a dev version, and the release it
// carries is what workers should run.
func offeredRelease() string {
	if v, ok := release.Parse(version.WorkerRelease); ok && v.Final() {
		return version.WorkerRelease
	}
	return ""
}
