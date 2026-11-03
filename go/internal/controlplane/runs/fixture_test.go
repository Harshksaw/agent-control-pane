package runs_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/runs"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store/memory"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/clock"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

var (
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
	t0    = time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
)

const (
	instA = "inst_a" // the accepting instance
	instB = "inst_b" // a restarted one
	instC = "inst_c" // a later one still
)

// outageStore fails every transaction, and the reads the service makes of
// executions, while down, as an unreachable database would.
type outageStore struct {
	*memory.Store
	down atomic.Bool
}

var errDatabaseDown = errors.New("database is down")

func (s *outageStore) InTx(ctx context.Context, fn func(store.Tx) error) error {
	if s.down.Load() {
		return errDatabaseDown
	}
	return s.Store.InTx(ctx, fn)
}

func (s *outageStore) GetExecutionUnscoped(ctx context.Context, id string) (execution.Execution, error) {
	if s.down.Load() {
		return execution.Execution{}, errDatabaseDown
	}
	return s.Store.GetExecutionUnscoped(ctx, id)
}

func (s *outageStore) ListUnendedExecutionsUnscoped(ctx context.Context) ([]execution.Execution, error) {
	if s.down.Load() {
		return nil, errDatabaseDown
	}
	return s.Store.ListUnendedExecutionsUnscoped(ctx)
}

// fakeConns is the gateway's registry for one worker: what the service
// queued for it, and what its connection offers.
type fakeConns struct {
	mu                          sync.Mutex
	connected, managed, runUser bool
	full                        bool
	sent                        []*workerv1.ControlPlaneMessage
}

func (c *fakeConns) Send(_ string, msg *workerv1.ControlPlaneMessage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case !c.connected:
		return gateway.ErrWorkerOffline
	case c.full:
		return gateway.ErrQueueFull
	}
	c.sent = append(c.sent, msg)
	return nil
}

func (c *fakeConns) ManagedRuns(string) (bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connected, c.connected && c.managed
}

func (c *fakeConns) RunUser(string) (bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connected, c.connected && c.runUser
}

func (c *fakeConns) set(f func(c *fakeConns)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f(c)
}

// take returns what was queued since the last take.
func (c *fakeConns) take() []*workerv1.ControlPlaneMessage {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.sent
	c.sent = nil
	return out
}

// fixture is the runs service over the memory store, with one account and
// one worker of it, connected on an open session, and a fake clock.
type fixture struct {
	t       *testing.T
	st      *outageStore
	conns   *fakeConns
	clock   *clock.Fake
	svc     *runs.Service
	account string
	worker  string
	session string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{
		t: t, st: &outageStore{Store: memory.New()}, clock: clock.NewFake(t0),
		conns:   &fakeConns{connected: true, managed: true, runUser: true},
		account: ids.New(ids.Account), worker: ids.New(ids.Worker),
	}
	ctx := context.Background()
	f.tx(func(tx store.Tx) error {
		if err := tx.CreateAccount(ctx, store.Account{ID: f.account, Email: f.account + "@example.com", CreatedAt: t0}); err != nil {
			return err
		}
		if _, err := tx.UpsertWorker(ctx, worker.Worker{ID: f.worker, DisplayName: "box", OS: "linux", Architecture: "amd64",
			WorkerVersion: "0.1.0", FirstSeenAt: t0, LastConnectedAt: t0}); err != nil {
			return err
		}
		return tx.ClaimWorker(ctx, f.worker, f.account)
	})
	f.reconnect()
	f.svc = f.newService()
	return f
}

func (f *fixture) newService() *runs.Service {
	return runs.New(f.st, f.conns, f.clock, runs.Config{}, quiet)
}

func (f *fixture) tx(fn func(store.Tx) error) {
	f.t.Helper()
	if err := f.st.Store.InTx(context.Background(), fn); err != nil {
		f.t.Fatal(err)
	}
}

// reconnect opens a new session for the worker, superseding its open one,
// as a hello does.
func (f *fixture) reconnect() {
	f.t.Helper()
	ctx := context.Background()
	s := worker.Session{ID: ids.New(ids.WorkerSession), WorkerID: f.worker, ProtocolVersion: worker.ProtocolV1,
		WorkerVersion: "0.1.0", StartedAt: f.clock.Now(), LastHeartbeatAt: f.clock.Now()}
	f.tx(func(tx store.Tx) error {
		if _, err := tx.EndOpenSessions(ctx, f.worker, worker.EndSuperseded, f.clock.Now()); err != nil {
			return err
		}
		return tx.InsertSession(ctx, s)
	})
	f.session = s.ID
}

func (f *fixture) from(instance string) gateway.Sender {
	return gateway.Sender{WorkerID: f.worker, InstanceID: instance, WorkerSessionID: f.session}
}

// send delivers msg from instance on the current session, as the gateway
// does.
func (f *fixture) send(instance string, msg *workerv1.WorkerMessage) {
	f.svc.FromWorker(context.Background(), f.from(instance), msg)
}

func (f *fixture) create(agentType string, wall time.Duration) runs.RunView {
	f.t.Helper()
	v, err := f.svc.Create(context.Background(), f.account, runs.CreateRequest{
		WorkerID: f.worker, AgentType: agentType, RepoPath: "/srv/repo", BaseRef: "main", Task: "fix it", WallClock: wall,
	})
	if err != nil {
		f.t.Fatalf("create: %v", err)
	}
	return v
}

func (f *fixture) get(runID string) runs.RunView {
	f.t.Helper()
	v, err := f.svc.Get(context.Background(), runID, f.account)
	if err != nil {
		f.t.Fatal(err)
	}
	return v
}

func (f *fixture) exec(id string) execution.Execution {
	f.t.Helper()
	e, err := f.st.Store.GetExecutionUnscoped(context.Background(), id)
	if err != nil {
		f.t.Fatal(err)
	}
	return e
}

func (f *fixture) events(id string) []events.Event {
	f.t.Helper()
	evts, err := f.st.ListEventsUnscoped(context.Background(), events.SubjectExecution, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return evts
}

func countType(evts []events.Event, typ events.Type) int {
	n := 0
	for _, e := range evts {
		if e.Type == typ {
			n++
		}
	}
	return n
}

// subjectSeqs are the worker-numbered seqs stored, in ledger order.
func subjectSeqs(evts []events.Event) []uint64 {
	var out []uint64
	for _, e := range evts {
		if e.SubjectSeq != 0 {
			out = append(out, e.SubjectSeq)
		}
	}
	return out
}

// ---- what a worker sends ----------------------------------------------

func accepted(id, instance string, state executionv1.ExecutionAccepted_State) *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ExecutionAccepted{ExecutionAccepted: &executionv1.ExecutionAccepted{
		ExecutionId: id, State: state, InstanceId: instance,
	}}}
}

func refused(id string) *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ExecutionRefused{ExecutionRefused: &executionv1.ExecutionRefused{
		ExecutionId: id, Reason: executionv1.ExecutionRefused_REASON_NO_SUCH_REPO, Detail: "no such repository",
	}}}
}

func event(id string, seq uint64, kind any) *workerv1.WorkerMessage {
	m := &executionv1.ExecutionEvent{ExecutionId: id, Seq: seq, TimeUnixMs: t0.Add(time.Duration(seq) * time.Second).UnixMilli()}
	switch k := kind.(type) {
	case *executionv1.Started:
		m.Kind = &executionv1.ExecutionEvent_Started{Started: k}
	case *executionv1.ToolCall:
		m.Kind = &executionv1.ExecutionEvent_ToolCall{ToolCall: k}
	case *executionv1.Gap:
		m.Kind = &executionv1.ExecutionEvent_Gap{Gap: k}
	case *executionv1.LimitReached:
		m.Kind = &executionv1.ExecutionEvent_LimitReached{LimitReached: k}
	case *executionv1.MessageSummary:
		m.Kind = &executionv1.ExecutionEvent_MessageSummary{MessageSummary: k}
	case *executionv1.ApprovalAsked:
		m.Kind = &executionv1.ExecutionEvent_ApprovalAsked{ApprovalAsked: k}
	case *executionv1.ApprovalAnswered:
		m.Kind = &executionv1.ExecutionEvent_ApprovalAnswered{ApprovalAnswered: k}
	case nil:
	default:
		panic("unknown kind")
	}
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ExecutionEvent{ExecutionEvent: m}}
}

func started() *executionv1.Started {
	return &executionv1.Started{WorktreePath: "/srv/wt/x", Branch: "ro/x", BaseCommit: "abc", Isolation: executionv1.Isolation_ISOLATION_RUN_USER}
}

func tool(title string) *executionv1.ToolCall {
	return &executionv1.ToolCall{ToolCallId: "call-1", Title: title, Kind: "read", Status: executionv1.ToolCallStatus_TOOL_CALL_STATUS_IN_PROGRESS}
}

func endMsg(id string, lastSeq uint64, o executionv1.Outcome, r executionv1.StopReason, recovery bool) *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ExecutionEnded{ExecutionEnded: &executionv1.ExecutionEnded{
		ExecutionId: id, Outcome: o, StopReason: r, Termination: executionv1.Termination_TERMINATION_VERIFIED,
		LastSeq: lastSeq, Recovery: recovery, Diff: &executionv1.DiffSummary{BaseCommit: "abc", Branch: "ro/x"},
	}}}
}

func succeeded(id string, lastSeq uint64) *workerv1.WorkerMessage {
	return endMsg(id, lastSeq, executionv1.Outcome_OUTCOME_SUCCEEDED, executionv1.StopReason_STOP_REASON_END_TURN, false)
}

func held(ids ...string) *workerv1.WorkerMessage {
	m := &executionv1.HeldExecutions{}
	for _, id := range ids {
		m.Executions = append(m.Executions, &executionv1.HeldExecutions_Held{ExecutionId: id})
	}
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_HeldExecutions{HeldExecutions: m}}
}

// ---- what the control plane sent --------------------------------------

func acks(msgs []*workerv1.ControlPlaneMessage) []*executionv1.ExecutionEventsAck {
	var out []*executionv1.ExecutionEventsAck
	for _, m := range msgs {
		if a := m.GetExecutionEventsAck(); a != nil {
			out = append(out, a)
		}
	}
	return out
}

func lastAck(t *testing.T, msgs []*workerv1.ControlPlaneMessage) *executionv1.ExecutionEventsAck {
	t.Helper()
	a := acks(msgs)
	if len(a) == 0 {
		t.Fatalf("no ack in %v", msgs)
	}
	return a[len(a)-1]
}

func bodies(msgs []*workerv1.ControlPlaneMessage) []string {
	var out []string
	for _, m := range msgs {
		switch {
		case m.GetExecutionDispatch() != nil:
			out = append(out, "dispatch")
		case m.GetExecutionCancel() != nil:
			out = append(out, "cancel")
		case m.GetHeldExecutionsReply() != nil:
			out = append(out, "reply")
		case m.GetExecutionEventsAck() != nil:
			out = append(out, "ack")
		case m.GetApprovalDecision() != nil:
			out = append(out, "decision")
		default:
			out = append(out, "other")
		}
	}
	return out
}

func answers(msgs []*workerv1.ControlPlaneMessage) map[string]*executionv1.HeldExecutionsReply_Answer {
	out := map[string]*executionv1.HeldExecutionsReply_Answer{}
	for _, m := range msgs {
		for _, a := range m.GetHeldExecutionsReply().GetAnswers() {
			out[a.GetExecutionId()] = a
		}
	}
	return out
}

func has(msgs []*workerv1.ControlPlaneMessage, body string) bool {
	return slices.Contains(bodies(msgs), body)
}

// running dispatches a run and has instA accept it and start it: seq 1 is
// the started event.
func (f *fixture) running(wall time.Duration) (runs.RunView, string) {
	f.t.Helper()
	v := f.create("claude-code", wall)
	id := v.Execution.ID
	f.send(instA, accepted(id, instA, executionv1.ExecutionAccepted_STATE_ACCEPTED))
	f.send(instA, event(id, 1, started()))
	f.conns.take()
	return v, id
}
