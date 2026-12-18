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
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Path is where the control plane accepts worker connections.
const Path = "/worker/v1/connect"

// FeatureTerminalSessions is listed in WorkerWelcome.features by a control
// plane that handles SessionAnnounce and the other session messages.
const FeatureTerminalSessions = "terminal_sessions"

// FeatureManagedRuns names supervised runs (orchestrator.execution.v1). A
// worker lists it in WorkerCapabilities.features when it can run
// executions; a control plane lists it in WorkerWelcome.features when it
// handles them. Execution messages flow only on a connection where both did.
const FeatureManagedRuns = "managed_runs"

// FeatureIsolationRunUser says a worker can run supervised agents as its run
// user (ISOLATION_RUN_USER, D-049): its self-check passed. A worker lists it
// in WorkerCapabilities.features, with managed_runs only; a control plane
// sends that isolation only to a worker listing it (credential boundary
// CB4).
const FeatureIsolationRunUser = "isolation_run_user"

// FeatureRunDiffs names run diffs (plan task A10): the control plane asks
// for an ended execution's diff with DiffRequest and the worker streams it
// back in DiffReply parts. It rides on managed_runs: a worker lists it with
// managed_runs only, a control plane lists it with managed_runs in
// WorkerWelcome.features, and DiffRequest and DiffReply flow only on a
// connection where both sides listed both.
const FeatureRunDiffs = "run_diffs"

// MaxDiffBytes is the most diff bytes a worker sends for one DiffRequest,
// and its default (design §10's 20 MiB cap). A longer diff is cut and
// marked truncated.
const MaxDiffBytes = 20 << 20

// FeatureParallelTerminals names parallel terminal sessions (D-035): several
// agents at once, each in its own tmux session and folder, started and
// ended by SessionStart and SessionEnd. A worker lists it in
// WorkerCapabilities.features with max_terminal_sessions; a control plane
// lists it in WorkerWelcome.features. SessionStart, SessionEnd,
// SessionCommandRefused and ProjectsReport flow only on a connection where
// both did.
const FeatureParallelTerminals = "parallel_terminals"

// FeatureFileBrowser names the read-only file browser (D-047). A worker lists
// it in WorkerCapabilities.features; a control plane lists it in
// WorkerWelcome.features. FilesRequest and FilesReply flow only on a
// connection where both did.
const FeatureFileBrowser = "file_browser"

// FeatureUpdateControl names update control (D-056): the owner can ask a
// worker to check for an update or to install one. A worker lists it in
// WorkerCapabilities.features; a control plane lists it in
// WorkerWelcome.features. UpdateCommand and UpdateStatus flow only on a
// connection where both did.
const FeatureUpdateControl = "update_control"

// FeatureAutoUpdateSetting names the dashboard's auto-update switch (D-057):
// UpdateCommand's MODE_AUTO_UPDATE_ON and MODE_AUTO_UPDATE_OFF, and
// UpdateStatus.auto_update_locked. A worker lists it with update_control; a
// control plane lists it in WorkerWelcome.features. The two modes are sent
// only on a connection where both did.
const FeatureAutoUpdateSetting = "auto_update_setting"

// FeatureWorkerRestart names the dashboard's Restart worker (D-057). A worker
// lists it in WorkerCapabilities.features only where it can re-execute
// itself (unix, with its binary's path); a control plane lists it in
// WorkerWelcome.features. WorkerRestart and WorkerRestartReply flow only on a
// connection where both did.
const FeatureWorkerRestart = "worker_restart"

// FeatureUsage names AI usage reports (D-053). A worker lists it in
// WorkerCapabilities.features; a control plane lists it in
// WorkerWelcome.features. UsageReport flows only on a connection where both
// did.
const FeatureUsage = "usage"

// FeatureUsageReaderInstall names Install CodeBurn from the dashboard
// (D-089). A worker lists it in WorkerCapabilities.features when it reads
// plan windows with CodeBurn (RO_USAGE_READER auto or codeburn, usage and
// plan windows on); a control plane lists it in WorkerWelcome.features.
// UsageReaderInstall and UsageReaderStatus flow only on a connection where
// both did.
const FeatureUsageReaderInstall = "usage_reader_install"

// FeatureHomeAgent names the Home agent (D-046). A worker lists it in
// WorkerCapabilities.features once it can run the Home slot and its tools;
// a control plane lists it in WorkerWelcome.features once it handles Home
// commands. SessionStart and SessionAnnounce carry a role, and HomeCommand
// and HomeCommandResult flow, only on a connection where both did. A worker
// lists it on Linux, with its Home socket listening (H2b); no control plane
// lists it before H3.
const FeatureHomeAgent = "home_agent"

// FeatureContextSlot names the context slot (D-069): the owner can add a file
// to a project's .ro-context/ folder from the browser. A worker lists it in
// WorkerCapabilities.features; a control plane lists it in
// WorkerWelcome.features. ContextRequest and ContextReply flow only on a
// connection where both did. A worker lists it when it has folders to serve;
// a control plane lists it when it relays context slot requests (always, since
// C3).
const FeatureContextSlot = "context_slot"

// FeatureWorkerRelease is listed in WorkerWelcome.features by a control
// plane that sets WorkerWelcome.worker_release, the release its workers
// update to (D-040). A worker follows server_version only without it.
const FeatureWorkerRelease = "worker_release"

// executionPackage is the protobuf package of the supervised-runs messages.
const executionPackage protoreflect.FullName = "orchestrator.execution.v1"

// IsExecutionMessage reports whether msg (a WorkerMessage or a
// ControlPlaneMessage) carries a supervised-runs message in its body. It
// looks at the body's package rather than a list of types, so a message
// added to orchestrator.execution.v1 later is covered without a change here.
func IsExecutionMessage(msg proto.Message) bool {
	m := msg.ProtoReflect()
	body := m.Descriptor().Oneofs().ByName("body")
	if body == nil {
		return false
	}
	f := m.WhichOneof(body)
	if f == nil || f.Message() == nil {
		return false
	}
	return f.Message().ParentFile().Package() == executionPackage
}

// MaxFrameBytes bounds a single frame.
const MaxFrameBytes = 64 << 10

// MaxFilesPartBytes bounds one file browser reply part (D-047): proto.Size of
// the whole WorkerMessage that carries it. It leaves MaxFrameBytes room to
// spare, so a part never fails the frame limit.
const MaxFilesPartBytes = 48 << 10

// MaxContextChunkBytes bounds the data in one ContextChunk (D-069). It leaves
// MaxFrameBytes room to spare for the frame around it.
const MaxContextChunkBytes = 32 << 10

// ContextWindowChunks is the most ContextChunks of one upload that may be
// unacknowledged (D-069). Control plane to worker is one queue, shared with
// terminal input, and it refuses what does not fit rather than blocking. So an
// upload holds few of its places, and a keystroke waits behind at most this many
// chunks. A worker fails an upload that goes past it.
const ContextWindowChunks = 4

// MaxFilesEntries is the most entries one file browser listing holds, across
// its parts (D-047). The worker cuts a folder to it; the control plane
// refuses a listing with more.
const MaxFilesEntries = 2000

// Application close codes (RFC 6455 reserves 4000-4999 for applications).
const (
	// CloseProtocolViolation: bad frame, missing hello, or wrong session id.
	// Reconnecting without fixing the client will fail again.
	CloseProtocolViolation websocket.StatusCode = 4400
	// CloseRejected: the hello was refused; a WorkerRejected frame preceded it.
	// Its reason says whether retrying can help: only
	// REASON_ANOTHER_INSTANCE_CONNECTED is retryable, because another
	// process of the worker holds its connection and will let go of it.
	CloseRejected websocket.StatusCode = 4401
	// CloseSessionEnded: the session was superseded or timed out. The worker
	// should reconnect and open a new session.
	CloseSessionEnded websocket.StatusCode = 4409
)

// ErrBadFrame means a frame was not a binary protobuf message of the
// expected type.
var ErrBadFrame = errors.New("workerws: malformed frame")

const writeTimeout = 5 * time.Second

// Read reads one frame into msg.
//
// Read deliberately takes no timeout: cancelling a read context makes the
// websocket library drop the connection without a close frame, which would
// hide the reason from the peer. Use a Watchdog to bound silence instead, and
// pass a context that lives as long as the connection.
func Read(ctx context.Context, conn *websocket.Conn, msg proto.Message) error {
	typ, data, err := conn.Read(ctx)
	if err != nil {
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

// ErrUnencodable means a frame could not be encoded, for example because a
// string field holds bytes that are not UTF-8. Nothing was written and the
// connection is as it was: a writer drops the frame, not the connection,
// which the same frame would only drop again.
var ErrUnencodable = errors.New("the frame cannot be encoded")

// Write sends msg as one binary frame. An error wrapping ErrUnencodable
// means nothing was sent.
func Write(ctx context.Context, conn *websocket.Conn, msg proto.Message) error {
	data, err := proto.Marshal(msg)
	if err != nil {
		return errors.Join(ErrUnencodable, err)
	}
	wctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return conn.Write(wctx, websocket.MessageBinary, data)
}

// Watchdog closes a connection with a given code if it is not kicked within
// its timeout. Closing (rather than cancelling a read) sends a proper close
// frame, so the peer learns why.
type Watchdog struct {
	timer   *time.Timer
	timeout time.Duration
	fired   atomic.Bool
}

// NewWatchdog starts a watchdog on conn.
func NewWatchdog(conn *websocket.Conn, timeout time.Duration, code websocket.StatusCode, reason string) *Watchdog {
	w := &Watchdog{timeout: timeout}
	w.timer = time.AfterFunc(timeout, func() {
		w.fired.Store(true)
		_ = conn.Close(code, reason)
	})
	return w
}

// Kick restarts the timeout. It has no effect once the watchdog has fired.
func (w *Watchdog) Kick() {
	if !w.fired.Load() {
		w.timer.Reset(w.timeout)
	}
}

// Stop disarms the watchdog.
func (w *Watchdog) Stop() { w.timer.Stop() }

// Fired reports whether the watchdog closed the connection.
func (w *Watchdog) Fired() bool { return w.fired.Load() }
