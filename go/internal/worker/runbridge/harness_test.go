//go:build unix

package runbridge_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/coder/websocket"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/connection"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor/acptest"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git/gittest"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/runbridge"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor"
)

// TestMain lets the test binary double as the mock ACP agent.
func TestMain(m *testing.M) {
	acptest.MaybeRunAgent()
	os.Exit(m.Run())
}

const instanceID = "inst_a"

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// mockAgents runs the mock agent from this test binary. The task
// "unknown-agent" is refused the way an adapter the worker lacks is.
func mockAgents(t *testing.T) executor.AgentResolver {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return func(d executor.Dispatch) (executor.AgentSpec, error) {
		if d.Task == "unknown-agent" {
			return executor.AgentSpec{}, errors.New("no such adapter")
		}
		return executor.AgentSpec{
			Path: self,
			// The agent is this race-built binary: without this its race
			// runtime sleeps a second at exit.
			Env:          []string{acptest.AgentEnv + "=1", "GORACE=atexit_sleep_ms=0"},
			ConfigDirEnv: "ACPTEST_CONFIG_DIR",
			Mode:         "default",
		}, nil
	}
}

// env is a bridge over a real executor (the mock agent, process-group
// containment, temp directories and a throwaway repository).
type env struct {
	t    *testing.T
	repo string
	cfg  executor.Config
	opts runbridge.Options
	b    *runbridge.Bridge
}

func newEnv(t *testing.T, o runbridge.Options) *env {
	t.Helper()
	e := &env{t: t, repo: gittest.NewRepo(t)}
	e.cfg = executor.Config{
		StateDir:      t.TempDir(),
		WorkspaceRoot: t.TempDir(),
		InstanceID:    instanceID,
		Agents:        mockAgents(t),
		Containment:   supervisor.NewProcessGroup(supervisor.StopTimings{TermGrace: time.Second, KillWait: time.Second}),
		Host:          executor.HostIDs{MachineID: "machine-a", BootID: "boot-1"},
		ExitGrace:     2 * time.Second,
		CancelGrace:   time.Second,
	}
	if o.Log == nil {
		o.Log = quietLog()
	}
	e.opts = o
	e.open()
	return e
}

func (e *env) open() {
	e.t.Helper()
	b, err := runbridge.Open(e.cfg, e.opts)
	if err != nil {
		e.t.Fatal(err)
	}
	e.b = b
	e.t.Cleanup(func() { _ = b.Close() })
}

// restartAs closes the bridge and opens a new one on the same state, as a
// worker process restarted with a new instance id does.
func (e *env) restartAs(instance string) {
	e.t.Helper()
	if err := e.b.Close(); err != nil {
		e.t.Fatal(err)
	}
	e.cfg.InstanceID = instance
	e.open()
}

func (e *env) ex() *executor.Executor { return e.b.Executor() }

// wait waits for the execution to end and returns its record.
func (e *env) wait(id string) executor.Record {
	e.t.Helper()
	done, err := e.ex().Done(id)
	if err != nil {
		e.t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		e.t.Fatalf("execution %s did not end", id)
	}
	rec, err := e.ex().Record(id)
	if err != nil {
		e.t.Fatal(err)
	}
	return rec
}

// connect runs the worker's real connection, with the bridge as its
// executions hook, to a fake control plane, and returns the first
// connection the control plane accepted.
func (e *env) connect() (*fakeCP, *cpConn) {
	e.t.Helper()
	cp := newFakeCP(e.t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- connection.Run(ctx, connection.Config{
			ControlPlaneURL: cp.URL,
			Hello:           &workerv1.WorkerHello{WorkerId: "wrk_test", InstanceId: instanceID, SupportedProtocolVersions: []string{"v1"}},
			Log:             quietLog(),
			MinBackoff:      10 * time.Millisecond,
			MaxBackoff:      50 * time.Millisecond,
			Executions:      e.b,
		})
	}()
	e.t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			e.t.Error("the connection did not stop")
		}
	})
	return cp, cp.next(e.t)
}

// fakeCP is a control plane that welcomes with managed_runs, acks
// heartbeats, and hands each connection's execution messages to the test.
type fakeCP struct {
	*httptest.Server
	conns chan *cpConn
}

// cpConn is one connection, as the control plane sees it.
type cpConn struct {
	ws  *websocket.Conn
	in  chan *workerv1.WorkerMessage // execution messages, in order
	out chan *workerv1.ControlPlaneMessage
}

func newFakeCP(t *testing.T) *fakeCP {
	t.Helper()
	cp := &fakeCP{conns: make(chan *cpConn, 8)}
	cp.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ws.SetReadLimit(workerws.MaxFrameBytes)
		ctx := r.Context()
		var hello workerv1.WorkerMessage
		if workerws.Read(ctx, ws, &hello) != nil {
			return
		}
		if workerws.Write(ctx, ws, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_Welcome{Welcome: &workerv1.WorkerWelcome{
			WorkerSessionId: ids.New(ids.WorkerSession), SelectedProtocolVersion: "v1", HeartbeatIntervalSeconds: 1,
			Features: []string{workerws.FeatureManagedRuns},
		}}}) != nil {
			return
		}
		c := &cpConn{ws: ws, in: make(chan *workerv1.WorkerMessage, 1<<16), out: make(chan *workerv1.ControlPlaneMessage, 1024)}
		cp.conns <- c
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case m := <-c.out:
					if workerws.Write(ctx, ws, m) != nil {
						return
					}
				}
			}
		}()
		for {
			var msg workerv1.WorkerMessage
			if workerws.Read(ctx, ws, &msg) != nil {
				return
			}
			if hb := msg.GetHeartbeat(); hb != nil {
				c.out <- &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_HeartbeatAck{
					HeartbeatAck: &workerv1.WorkerHeartbeatAck{Sequence: hb.GetSequence()}}}
				continue
			}
			if workerws.IsExecutionMessage(&msg) {
				c.in <- &msg
			}
		}
	}))
	t.Cleanup(cp.Close)
	return cp
}

// next waits for the worker's next connection.
func (cp *fakeCP) next(t *testing.T) *cpConn {
	t.Helper()
	select {
	case c := <-cp.conns:
		return c
	case <-time.After(10 * time.Second):
		t.Fatal("the worker did not connect")
		return nil
	}
}

// drop ends the connection, as a network failure does.
func (c *cpConn) drop() { _ = c.ws.CloseNow() }

func (c *cpConn) send(m *workerv1.ControlPlaneMessage) { c.out <- m }

// recv returns the next execution message from the worker.
func (c *cpConn) recv(t *testing.T) *workerv1.WorkerMessage {
	t.Helper()
	select {
	case m := <-c.in:
		return m
	case <-time.After(30 * time.Second):
		t.Fatal("no execution message from the worker")
		return nil
	}
}

// quiet checks that nothing more arrives for a while.
func (c *cpConn) quiet(t *testing.T) {
	t.Helper()
	select {
	case m := <-c.in:
		t.Fatalf("unexpected execution message %v", m)
	case <-time.After(300 * time.Millisecond):
	}
}

// held expects HeldExecutions as the next execution message.
func (c *cpConn) held(t *testing.T) []*executionv1.HeldExecutions_Held {
	t.Helper()
	m := c.recv(t)
	h := m.GetHeldExecutions()
	if h == nil {
		t.Fatalf("first execution message = %v, want HeldExecutions", m)
	}
	return h.GetExecutions()
}

// stream reads one execution's events until its end report, checking
// that they are contiguous from first, each seq once.
func (c *cpConn) stream(t *testing.T, id string, first uint64) ([]*executionv1.ExecutionEvent, *executionv1.ExecutionEnded) {
	t.Helper()
	var evs []*executionv1.ExecutionEvent
	next := first
	for {
		m := c.recv(t)
		if end := m.GetExecutionEnded(); end != nil {
			if end.GetExecutionId() != id || end.GetLastSeq() != next-1 {
				t.Fatalf("end %v after seq %d", end, next-1)
			}
			return evs, end
		}
		ev := m.GetExecutionEvent()
		if ev == nil || ev.GetExecutionId() != id {
			t.Fatalf("got %v, want an event of %s", m, id)
		}
		last := ev.GetSeq()
		if g := ev.GetGap(); g != nil {
			last = g.GetCoversTo()
		}
		if ev.GetSeq() > next || last < next {
			t.Fatalf("seq %d..%d, want %d", ev.GetSeq(), last, next)
		}
		next = last + 1
		evs = append(evs, ev)
	}
}

func dispatch(id, repo, task string) *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_ExecutionDispatch{ExecutionDispatch: &executionv1.ExecutionDispatch{
		ExecutionId: id, RunId: ids.New(ids.AgentRun), Attempt: 1, AgentType: "mock",
		Workspace: &executionv1.Workspace{RepoPath: repo, BaseRef: "main"},
		Task:      task,
		Limits:    &executionv1.Limits{WallClockMs: 60_000},
		Policy:    executionv1.Policy_POLICY_READ_ONLY,
		Isolation: executionv1.Isolation_ISOLATION_HOST,
	}}}
}

func ack(id string, seq uint64, endRecorded bool) *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_ExecutionEventsAck{ExecutionEventsAck: &executionv1.ExecutionEventsAck{
		ExecutionId: id, LastContiguousSeq: seq, EndRecorded: endRecorded,
	}}}
}

func reply(id string, action executionv1.HeldExecutionsReply_Action, seq uint64) *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_HeldExecutionsReply{HeldExecutionsReply: &executionv1.HeldExecutionsReply{
		Answers: []*executionv1.HeldExecutionsReply_Answer{{ExecutionId: id, Action: action, LastContiguousSeq: seq}},
	}}}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
