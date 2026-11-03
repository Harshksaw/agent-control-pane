package connection_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/connection"
)

// featureControlPlane refuses the first refusals hellos as another
// instance's, as the gateway does, then welcomes with features and sends
// after on the connection.
func featureControlPlane(t *testing.T, refusals int32, features []string, after ...*workerv1.ControlPlaneMessage) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hellos atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		ctx := r.Context()
		var hello workerv1.WorkerMessage
		if err := workerws.Read(ctx, conn, &hello); err != nil {
			return
		}
		if hellos.Add(1) <= refusals {
			_ = workerws.Write(ctx, conn, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_Rejected{
				Rejected: &workerv1.WorkerRejected{Reason: workerv1.WorkerRejected_REASON_ANOTHER_INSTANCE_CONNECTED, Detail: "another instance of this worker is connected"},
			}})
			_ = conn.Close(workerws.CloseRejected, "hello rejected")
			return
		}
		msgs := append([]*workerv1.ControlPlaneMessage{{Body: &workerv1.ControlPlaneMessage_Welcome{Welcome: &workerv1.WorkerWelcome{
			WorkerSessionId: "wsess_test", SelectedProtocolVersion: "v1", HeartbeatIntervalSeconds: 1, Features: features,
		}}}}, after...)
		for _, m := range msgs {
			if workerws.Write(ctx, conn, m) != nil {
				return
			}
		}
		for {
			var msg workerv1.WorkerMessage
			if err := workerws.Read(ctx, conn, &msg); err != nil {
				return
			}
			if hb := msg.GetHeartbeat(); hb != nil {
				_ = workerws.Write(ctx, conn, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_HeartbeatAck{
					HeartbeatAck: &workerv1.WorkerHeartbeatAck{Sequence: hb.GetSequence()}}})
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &hellos
}

func runUntilDone(t *testing.T, cfg connection.Config) <-chan error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- connection.Run(ctx, cfg) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("Run did not stop")
		}
	})
	return done
}

func baseConfig(url string) connection.Config {
	return connection.Config{
		ControlPlaneURL: url,
		Hello:           &workerv1.WorkerHello{WorkerId: "wrk_test", InstanceId: "inst_b", SupportedProtocolVersions: []string{"v1"}},
		Log:             slog.New(slog.NewTextHandler(io.Discard, nil)),
		MinBackoff:      10 * time.Millisecond,
		MaxBackoff:      50 * time.Millisecond,
		InstanceRetry:   20 * time.Millisecond,
	}
}

// A refusal because another instance holds the connection is retried with
// backoff, never a reason to exit, and the worker gets in when it is let in.
func TestAnotherInstanceRefusalIsRetried(t *testing.T) {
	srv, hellos := featureControlPlane(t, 3, testFeatures)
	hooks := newRecordingHooks()
	cfg := baseConfig(srv.URL)
	cfg.Session = hooks
	done := runUntilDone(t, cfg)

	select {
	case <-hooks.connected:
	case err := <-done:
		t.Fatalf("Run returned %v after the refusal, want it to keep retrying", err)
	case <-time.After(5 * time.Second):
		t.Fatal("never connected after the refusals")
	}
	if n := hellos.Load(); n != 4 {
		t.Fatalf("sent %d hellos, want 3 refused and 1 welcomed", n)
	}
}

// The retry after another instance's refusal does not grow with the
// backoff (review A4-1): with a 10 s backoff cap, ten refusals in a row are
// still retried within a couple of seconds.
func TestAnotherInstanceRetryDoesNotGrow(t *testing.T) {
	srv, hellos := featureControlPlane(t, 10, testFeatures)
	hooks := newRecordingHooks()
	cfg := baseConfig(srv.URL)
	cfg.Session = hooks
	// On the old growing backoff, ten refusals from 200 ms would take
	// seconds; at InstanceRetry (20 ms) they take a fraction of one.
	cfg.MinBackoff, cfg.MaxBackoff = 200*time.Millisecond, 10*time.Second
	done := runUntilDone(t, cfg)

	select {
	case <-hooks.connected:
	case err := <-done:
		t.Fatalf("Run returned %v after the refusals, want it to keep retrying", err)
	case <-time.After(3 * time.Second):
		t.Fatalf("not connected after %d hellos: the retry grew with the backoff", hellos.Load())
	}
}

// rejectingControlPlane refuses every hello with reason.
func rejectingControlPlane(t *testing.T, reason workerv1.WorkerRejected_Reason) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hellos atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		var hello workerv1.WorkerMessage
		if err := workerws.Read(r.Context(), conn, &hello); err != nil {
			return
		}
		hellos.Add(1)
		_ = workerws.Write(r.Context(), conn, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_Rejected{
			Rejected: &workerv1.WorkerRejected{Reason: reason, Detail: "refused"},
		}})
		_ = conn.Close(workerws.CloseRejected, "hello rejected")
	}))
	t.Cleanup(srv.Close)
	return srv, &hellos
}

// A refusal Run cannot mend by itself, such as a protocol version the
// control plane does not speak, is retried every RejectedRetry rather
// than ending Run (review A4-2): a worker without a service manager would
// otherwise stay down after the control plane is fixed.
func TestOtherRefusalsAreRetriedSlowly(t *testing.T) {
	for _, reason := range []workerv1.WorkerRejected_Reason{
		workerv1.WorkerRejected_REASON_UNSUPPORTED_PROTOCOL_VERSION,
		workerv1.WorkerRejected_REASON_INVALID_HELLO,
		workerv1.WorkerRejected_REASON_UNSPECIFIED,
	} {
		t.Run(reason.String(), func(t *testing.T) {
			srv, hellos := rejectingControlPlane(t, reason)
			cfg := baseConfig(srv.URL)
			cfg.MinBackoff, cfg.MaxBackoff, cfg.RejectedRetry = time.Millisecond, time.Second, 100*time.Millisecond
			ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
			defer cancel()
			if err := connection.Run(ctx, cfg); err != nil {
				t.Fatalf("Run = %v, want nil at shutdown after retrying", err)
			}
			// Every RejectedRetry (50-100 ms), not the shortest backoff (1 ms):
			// a handful of hellos in 700 ms, not hundreds.
			if n := hellos.Load(); n < 3 || n > 16 {
				t.Fatalf("sent %d hellos in 700 ms, want about one per 50-100 ms", n)
			}
		})
	}
}

// After InstanceWindow of refusals in a row, a copy that is still refused
// falls back to the growing backoff, so a cloned state directory that never
// goes away does not cost the control plane a credential check every
// InstanceRetry forever.
func TestAnotherInstanceFallsBackToBackoffAfterTheWindow(t *testing.T) {
	srv, hellos := featureControlPlane(t, 1000, testFeatures)
	cfg := baseConfig(srv.URL)
	cfg.InstanceRetry, cfg.InstanceWindow = 10*time.Millisecond, 100*time.Millisecond
	cfg.MinBackoff, cfg.MaxBackoff = 400*time.Millisecond, 400*time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	if err := connection.Run(ctx, cfg); err != nil {
		t.Fatalf("Run = %v, want nil at shutdown", err)
	}
	// About 100 ms of 5-10 ms retries (10-20 hellos), then one per
	// 0-400 ms for the remaining 1.4 s: far fewer than 150 retries at
	// InstanceRetry would make.
	if n := hellos.Load(); n < 5 || n > 60 {
		t.Fatalf("sent %d hellos in 1.5 s, want the fast retries to stop after the window", n)
	}
}

var cancelMsg = &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_ExecutionCancel{
	ExecutionCancel: &executionv1.ExecutionCancel{ExecutionId: "exec_x"},
}}

// The executor follows a connection only when the welcome lists
// managed_runs, and receives execution messages, which never reach the
// terminal session.
func TestExecutionsFollowManagedRunsConnections(t *testing.T) {
	srv, _ := featureControlPlane(t, 0, []string{workerws.FeatureTerminalSessions, workerws.FeatureManagedRuns}, cancelMsg)
	session, executions := newRecordingHooks(), newRecordingHooks()
	cfg := baseConfig(srv.URL)
	cfg.Session, cfg.Executions = session, executions
	runUntilDone(t, cfg)

	waitConnected(t, executions)
	select {
	case m := <-executions.handled:
		if m.GetExecutionCancel().GetExecutionId() != "exec_x" {
			t.Fatalf("Handle got %v, want the cancel", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the cancel never reached the executor")
	}
	select {
	case m := <-session.handled:
		t.Fatalf("the terminal session got %v", m)
	case <-time.After(100 * time.Millisecond):
	}
}

// Without managed_runs in the welcome the executor is never told of the
// connection, so it has no way to send, and execution messages are dropped.
func TestExecutionsIgnoreConnectionsWithoutManagedRuns(t *testing.T) {
	srv, _ := featureControlPlane(t, 0, testFeatures, cancelMsg)
	session, executions := newRecordingHooks(), newRecordingHooks()
	cfg := baseConfig(srv.URL)
	cfg.Session, cfg.Executions = session, executions
	runUntilDone(t, cfg)

	waitConnected(t, session)
	select {
	case <-executions.connected:
		t.Fatal("the executor followed a connection without managed_runs")
	case m := <-executions.handled:
		t.Fatalf("the executor got %v without managed_runs", m)
	case m := <-session.handled:
		t.Fatalf("the terminal session got %v", m)
	case <-time.After(300 * time.Millisecond):
	}
}
