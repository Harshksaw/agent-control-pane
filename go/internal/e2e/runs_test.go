//go:build unix

package e2e

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/app"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/runs"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store/memory"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/clock"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/daemon"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor/acptest"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git/gittest"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/runbridge"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session/sessiontest"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor"
)

// Supervised runs end to end (plan task A8): the real control plane (the
// runs service in app.NewStack, on the memory store) and a real worker
// (daemon.RunWithBackend with the execution bridge, runbridge, and the
// executor) running the mock ACP agent from this test binary under
// process-group containment, on the host (the mock agent is the one agent
// that runs there, D-049). The runs service's clock is fake, so "last
// heard", unreachable and lost are judged on it; everything else runs in
// real time.

// outageDB fails every transaction and every read while down, as an
// unreachable database would.
type outageDB struct {
	*memory.Store
	down atomic.Bool
}

var errDBDown = errors.New("database is down")

func (d *outageDB) InTx(ctx context.Context, fn func(store.Tx) error) error {
	if d.down.Load() {
		return errDBDown
	}
	return d.Store.InTx(ctx, fn)
}

func (d *outageDB) GetExecutionUnscoped(ctx context.Context, id string) (execution.Execution, error) {
	if d.down.Load() {
		return execution.Execution{}, errDBDown
	}
	return d.Store.GetExecutionUnscoped(ctx, id)
}

func (d *outageDB) GetAgentRunUnscoped(ctx context.Context, id string) (execution.AgentRun, error) {
	if d.down.Load() {
		return execution.AgentRun{}, errDBDown
	}
	return d.Store.GetAgentRunUnscoped(ctx, id)
}

func (d *outageDB) ListUnendedExecutionsUnscoped(ctx context.Context) ([]execution.Execution, error) {
	if d.down.Load() {
		return nil, errDBDown
	}
	return d.Store.ListUnendedExecutionsUnscoped(ctx)
}

func (d *outageDB) Ping(ctx context.Context) error {
	if d.down.Load() {
		return errDBDown
	}
	return d.Store.Ping(ctx)
}

// runsCP is a control plane that can be stopped and started again on the
// same address and store, as a restart does.
type runsCP struct {
	t     *testing.T
	db    app.Database
	mem   *memory.Store
	addr  string
	clock *clock.Fake
	URL   string

	mu     sync.Mutex
	stack  *app.Stack
	srv    *httptest.Server
	cancel context.CancelFunc
}

func newRunsCP(t *testing.T, db app.Database, mem *memory.Store) *runsCP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cp := &runsCP{t: t, db: db, mem: mem, addr: ln.Addr().String(), clock: clock.NewFake(time.Now()), URL: "http://" + ln.Addr().String()}
	cp.start(ln)
	t.Cleanup(cp.stop)
	return cp
}

func (cp *runsCP) start(ln net.Listener) {
	cp.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cfg := app.Config{
		HeartbeatInterval: time.Second, SessionTimeout: 5 * time.Second, SessionTTL: time.Hour,
		ContextEngineURL: "http://127.0.0.1:1", RunsClock: cp.clock,
		Runs: runs.Config{CheckEvery: 50 * time.Millisecond, LostGrace: time.Second, StopWindow: time.Millisecond},
	}
	st, err := app.NewStack(ctx, cp.db, cfg, quiet)
	if err != nil {
		cancel()
		cp.t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(st.Handler)
	_ = srv.Listener.Close()
	srv.Listener = ln
	srv.Config.BaseContext = func(net.Listener) context.Context { return ctx }
	srv.Start()
	cp.mu.Lock()
	cp.stack, cp.srv, cp.cancel = st, srv, cancel
	cp.mu.Unlock()
}

// stop shuts the control plane down as app.Serve does.
func (cp *runsCP) stop() {
	cp.mu.Lock()
	st, srv, cancel := cp.stack, cp.srv, cp.cancel
	cp.stack, cp.srv, cp.cancel = nil, nil, nil
	cp.mu.Unlock()
	if srv == nil {
		return
	}
	cancel()
	srv.Close()
	ctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dcancel()
	if err := st.Drain(ctx); err != nil {
		cp.t.Errorf("control plane did not drain: %v", err)
	}
}

// restart stops the control plane and starts a new one on the same store
// and address.
func (cp *runsCP) restart() {
	cp.t.Helper()
	cp.stop()
	var ln net.Listener
	var err error
	for range 50 {
		if ln, err = net.Listen("tcp", cp.addr); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		cp.t.Fatal(err)
	}
	cp.start(ln)
}

func (cp *runsCP) runs() *runs.Service {
	cp.mu.Lock()
	defer cp.mu.Unlock()
	return cp.stack.Runs
}

func (cp *runsCP) managed(workerID string) bool {
	cp.mu.Lock()
	defer cp.mu.Unlock()
	if cp.stack == nil {
		return false
	}
	_, ok := cp.stack.Connections.ManagedRuns(workerID)
	return ok
}

// runsWorker is a worker with supervised runs on: the mock agent, the
// host's process-group containment, and executions under its own folders.
// Restarting it keeps its state directory, its executions and its host
// ids, as a process restarted on the same machine would.
type runsWorker struct {
	t      *testing.T
	cfg    daemon.Config
	wsRoot string
	proc   *workerProc

	mu     sync.Mutex
	bridge *runbridge.Bridge
}

// mockAgent runs the mock ACP agent from this test binary.
func mockAgent(t *testing.T) executor.AgentResolver {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return func(executor.Dispatch) (executor.AgentSpec, error) {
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

func joinRunsWorker(t *testing.T, cp *runsCP, owner *user, via string) *runsWorker {
	t.Helper()
	code := owner.joinCode()
	dir := t.TempDir()
	cfg := daemon.Config{
		StateDir: dir, DisplayName: "runs box", MinBackoff: 20 * time.Millisecond, MaxBackoff: 100 * time.Millisecond,
		Session: session.Config{Agent: "claude-code", TmuxSession: "ro-main", WorkspaceDir: dir},
	}
	if err := daemon.Join(context.Background(), cfg, cp.URL, code, false, quiet); err != nil {
		t.Fatalf("ro-worker join: %v", err)
	}
	if via != "" {
		cfg.ControlPlaneURL = via
	}
	w := &runsWorker{t: t, cfg: cfg, wsRoot: t.TempDir()}
	w.cfg.ManagedRuns = true
	w.cfg.OpenRuns = func(_ context.Context, c daemon.Config, instanceID string, _ *slog.Logger) (daemon.SupervisedRuns, error) {
		b, err := runbridge.Open(executor.Config{
			StateDir: c.StateDir, WorkspaceRoot: w.wsRoot, InstanceID: instanceID, Agents: mockAgent(t),
			Containment: supervisor.NewProcessGroup(supervisor.StopTimings{TermGrace: time.Second, KillWait: time.Second}),
			Host:        executor.HostIDs{MachineID: "machine-e2e", BootID: "boot-1"},
			ExitGrace:   2 * time.Second, CancelGrace: time.Second, Logger: quiet,
		}, runbridge.Options{Log: quiet, Retry: 100 * time.Millisecond})
		if err == nil {
			w.mu.Lock()
			w.bridge = b
			w.mu.Unlock()
		}
		return b, err
	}
	w.start()
	return w
}

func (w *runsWorker) start() {
	w.t.Helper()
	w.proc = startWorkerOn(w.t, w.cfg, sessiontest.NewBackend([]byte(scrollback)))
}

// held is what the worker's executor still holds.
func (w *runsWorker) held() []executor.Held {
	w.mu.Lock()
	b := w.bridge
	w.mu.Unlock()
	if b == nil {
		return nil
	}
	return b.Executor().Held()
}

// runsSetup is a control plane, its owner and a joined, connected worker
// with supervised runs, and a repository on it.
type runsSetup struct {
	t       *testing.T
	cp      *runsCP
	owner   *user
	account string
	w       *runsWorker
	repo    string
	proxy   *tcpProxy
}

type setupOpts struct {
	db    app.Database
	mem   *memory.Store
	proxy bool
}

func newRunsSetup(t *testing.T, o setupOpts) *runsSetup {
	t.Helper()
	if o.mem == nil {
		o.mem = memory.New()
	}
	if o.db == nil {
		o.db = o.mem
	}
	cp := newRunsCP(t, o.db, o.mem)
	owner := (&controlPlane{URL: cp.URL, stack: cp.stack}).setUp(t, ownerEmail)
	acct, err := o.mem.GetAccountByEmail(context.Background(), ownerEmail)
	if err != nil {
		t.Fatal(err)
	}
	s := &runsSetup{t: t, cp: cp, owner: owner, account: acct.ID, repo: gittest.NewRepo(t)}
	via := ""
	if o.proxy {
		s.proxy = startProxy(t, &controlPlane{URL: cp.URL})
		via = s.proxy.URL
	}
	s.w = joinRunsWorker(t, cp, owner, via)
	waitFor(t, 10*time.Second, "the worker to offer managed runs", func() bool { return cp.managed(s.w.proc.ID) })
	return s
}

// create starts a run of the mock agent on the worker.
func (s *runsSetup) create(task string, wall time.Duration) runs.RunView {
	s.t.Helper()
	v, err := s.cp.runs().Create(context.Background(), s.account, runs.CreateRequest{
		WorkerID: s.w.proc.ID, AgentType: execution.MockAgentType, RepoPath: s.repo, BaseRef: "main",
		Task: task, WallClock: wall, Policy: "ask",
	})
	if err != nil {
		s.t.Fatalf("create: %v", err)
	}
	if v.Execution.Isolation != execution.IsolationHost {
		s.t.Fatalf("isolation %q, want host for the mock agent without a run user", v.Execution.Isolation)
	}
	return v
}

func (s *runsSetup) get(runID string) runs.RunView {
	s.t.Helper()
	v, err := s.cp.runs().Get(context.Background(), runID, s.account)
	if err != nil {
		s.t.Fatal(err)
	}
	return v
}

func (s *runsSetup) timeline(runID string) []events.Event {
	s.t.Helper()
	evts, err := s.cp.runs().Events(context.Background(), runID, s.account)
	if err != nil {
		s.t.Fatal(err)
	}
	return evts
}

// waitEnded waits for the run to end and its worker to forget it, which it
// does only on end_recorded (D-039).
func (s *runsSetup) waitEnded(runID string) runs.RunView {
	s.t.Helper()
	var v runs.RunView
	waitFor(s.t, 30*time.Second, "the run to end", func() bool {
		v = s.get(runID)
		return v.Run.State == execution.RunEnded && v.Run.Outcome != execution.OutcomeLost
	})
	waitFor(s.t, 15*time.Second, "the worker to forget the execution", func() bool { return len(s.w.held()) == 0 })
	return s.get(runID)
}

func (s *runsSetup) waitFor(what string, typ events.Type, runID string) {
	s.t.Helper()
	waitFor(s.t, 30*time.Second, what, func() bool { return countOf(s.timeline(runID), typ) > 0 })
}

func countOf(evts []events.Event, typ events.Type) int {
	n := 0
	for _, e := range evts {
		if e.Type == typ {
			n++
		}
	}
	return n
}

// checkSeqs checks the worker-numbered events are 1..n, each once.
func checkSeqs(t *testing.T, evts []events.Event) {
	t.Helper()
	var seqs []uint64
	for _, e := range evts {
		if e.SubjectSeq != 0 {
			seqs = append(seqs, e.SubjectSeq)
		}
	}
	want := make([]uint64, len(seqs))
	for i := range want {
		want[i] = uint64(i + 1)
	}
	if len(seqs) == 0 || !slices.Equal(seqs, want) {
		t.Fatalf("stored seqs %v, want 1..n each once", seqs)
	}
}

// A run is created, accepted, runs, asks for a permission the policy
// allows at once (a read inside its worktree), and finishes; the worker
// forgets it once the control plane has its whole timeline. A request the
// policy sends to a person is approvals_test.go's.
func TestRunCreateRunFinish(t *testing.T) {
	s := newRunsSetup(t, setupOpts{})
	v := s.create("scenario:permission kind=read paths=README.md count=1", time.Minute)
	got := s.waitEnded(v.Run.ID)
	if got.Run.Outcome != execution.OutcomeSucceeded || got.Execution.StopReason != execution.StopCompleted ||
		got.Execution.InstanceID == "" || got.Execution.WorktreePath == "" || got.Execution.IntegrityErrors != 0 {
		t.Fatalf("ended %+v", got)
	}
	evts := s.timeline(v.Run.ID)
	checkSeqs(t, evts)
	for _, typ := range []events.Type{events.ExecutionStarted, events.ExecutionApprovalAsked, events.ExecutionApprovalAnswered, events.ExecutionEnded} {
		if countOf(evts, typ) == 0 {
			t.Errorf("no %s in the timeline", typ)
		}
	}
	if len(got.Approvals) != 1 || got.Approvals[0].Outcome != approval.OutcomeAllowed || got.Approvals[0].DecidedBy != approval.ByPolicy() {
		t.Errorf("approvals %+v, want one allowed by the policy", got.Approvals)
	}
	for _, e := range evts {
		if e.Type == events.ExecutionApprovalAnswered && (e.Payload["outcome"] != "allowed" || e.Payload["decided_by"] != "policy") {
			t.Errorf("approval answered %v, want allowed by the policy", e.Payload)
		}
	}
}

// Cancel mid-tool: the agent is inside a tool call when the owner cancels;
// the worker stops it and reports cancelled.
func TestRunCancelMidTool(t *testing.T) {
	s := newRunsSetup(t, setupOpts{})
	v := s.create("scenario:wait file="+filepath.Join(t.TempDir(), "never"), time.Minute)
	s.waitFor("the tool call", events.ExecutionToolCallStarted, v.Run.ID)
	c, err := s.cp.runs().Cancel(context.Background(), v.Run.ID, s.account)
	if err != nil || c.Run.State != execution.RunStopping {
		t.Fatalf("cancel: %+v, %v", c.Run, err)
	}
	got := s.waitEnded(v.Run.ID)
	if got.Run.Outcome != execution.OutcomeCancelled || got.Run.StopReason != execution.StopCancelRequested {
		t.Fatalf("ended %+v", got.Run)
	}
	checkSeqs(t, s.timeline(v.Run.ID))
}

// The deadline: the worker stops the agent at its wall clock and reports
// limit_reached.
func TestRunDeadline(t *testing.T) {
	s := newRunsSetup(t, setupOpts{})
	v := s.create("scenario:wait file="+filepath.Join(t.TempDir(), "never"), 2*time.Second)
	got := s.waitEnded(v.Run.ID)
	if got.Run.Outcome != execution.OutcomeLimitReached || got.Run.StopReason != execution.StopWallClock {
		t.Fatalf("ended %+v", got.Run)
	}
	evts := s.timeline(v.Run.ID)
	checkSeqs(t, evts)
	if countOf(evts, events.ExecutionLimitReached) != 1 {
		t.Errorf("limit_reached events: %d", countOf(evts, events.ExecutionLimitReached))
	}
}

// The control plane restarts mid-run. The run carries on; the worker
// reconnects, is told to continue from what was stored, and replays what
// the control plane missed: every event is stored exactly once.
func TestRunControlPlaneRestartReplaysOnce(t *testing.T) {
	s := newRunsSetup(t, setupOpts{})
	release := filepath.Join(t.TempDir(), "release")
	v := s.create("scenario:wait file="+release, time.Minute)
	s.waitFor("the tool call", events.ExecutionToolCallStarted, v.Run.ID)
	storedBefore := s.get(v.Run.ID).Execution.LastContiguousSeq

	s.cp.stop()
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// The agent finishes while the control plane is away; its events and
	// end wait in the worker's buffer.
	waitFor(t, 30*time.Second, "the agent to finish", func() bool {
		h := s.w.held()
		return len(h) == 1 && h[0].State == executor.StateEnded
	})
	s.cp.restart()
	got := s.waitEnded(v.Run.ID)
	if got.Run.Outcome != execution.OutcomeSucceeded || got.Execution.ReceivedLate || got.Execution.IntegrityErrors != 0 ||
		got.Execution.LastContiguousSeq <= storedBefore {
		t.Fatalf("ended %+v; %d events were stored before the restart", got, storedBefore)
	}
	evts := s.timeline(v.Run.ID)
	checkSeqs(t, evts)
	if n := countOf(evts, events.ExecutionEnded); n != 1 {
		t.Fatalf("%d ended events, want 1", n)
	}
}

// A database outage of over 2 minutes: heartbeats keep the connected run
// heard, so it never shows unreachable nor becomes lost, even past its
// deadline plus grace on the control plane's clock; what the worker sent
// meanwhile is stored once the database is back (failure model F10).
func TestRunDatabaseOutageKeepsAConnectedRunReachable(t *testing.T) {
	mem := memory.New()
	db := &outageDB{Store: mem}
	s := newRunsSetup(t, setupOpts{db: db, mem: mem})
	release := filepath.Join(t.TempDir(), "release")
	v := s.create("scenario:wait file="+release, time.Minute)
	id := v.Execution.ID
	s.waitFor("the tool call", events.ExecutionToolCallStarted, v.Run.ID)

	db.down.Store(true)
	svc := s.cp.runs()
	for range 3 { // 3 × 61 s on the runs clock: past 2 min, and past the 1 min deadline plus grace
		s.cp.clock.Advance(61 * time.Second)
		waitFor(t, 5*time.Second, "a heartbeat on the runs clock", func() bool {
			r, ok := svc.Reachability(id)
			return ok && r.LastHeardAt.Equal(s.cp.clock.Now())
		})
		if r, ok := svc.Reachability(id); !ok || r.Unreachable {
			t.Fatalf("during the outage: %+v, %v; want reachable", r, ok)
		}
	}
	// The agent finishes during the outage: nothing it sends can be stored.
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 30*time.Second, "the agent to finish", func() bool {
		h := s.w.held()
		return len(h) == 1 && h[0].State == executor.StateEnded
	})
	time.Sleep(300 * time.Millisecond) // a few checks while still down
	if r, ok := svc.Reachability(id); !ok || r.Unreachable {
		t.Fatalf("after the agent finished, still down: %+v, %v", r, ok)
	}
	db.down.Store(false)

	got := s.waitEnded(v.Run.ID)
	if got.Run.Outcome != execution.OutcomeSucceeded || got.Execution.ReceivedLate {
		t.Fatalf("ended %+v, want succeeded and never lost", got)
	}
	evts := s.timeline(v.Run.ID)
	checkSeqs(t, evts)
	if n := countOf(evts, events.ExecutionEnded); n != 1 {
		t.Fatalf("%d ended events, want 1 (never lost)", n)
	}
}

// An unreachable worker is recorded lost after the deadline plus grace;
// when it comes back, its late events and end are accepted and the true
// outcome replaces lost (design §3, failure model F3).
func TestRunUnreachableWorkerReturnsAfterLost(t *testing.T) {
	s := newRunsSetup(t, setupOpts{proxy: true})
	release := filepath.Join(t.TempDir(), "release")
	v := s.create("scenario:wait file="+release, time.Minute)
	s.waitFor("the tool call", events.ExecutionToolCallStarted, v.Run.ID)

	s.proxy.Pause()
	s.proxy.Cut()
	waitFor(t, 10*time.Second, "the worker's connection to end", func() bool { return !s.cp.managed(s.w.proc.ID) })
	s.cp.clock.Advance(10 * time.Minute)
	waitFor(t, 10*time.Second, "lost", func() bool {
		g := s.get(v.Run.ID)
		return g.Run.Outcome == execution.OutcomeLost && g.Execution.Outcome == execution.OutcomeLost
	})

	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 30*time.Second, "the agent to finish", func() bool {
		h := s.w.held()
		return len(h) == 1 && h[0].State == executor.StateEnded
	})
	s.proxy.Resume()
	got := s.waitEnded(v.Run.ID)
	if got.Run.Outcome != execution.OutcomeSucceeded || !got.Execution.ReceivedLate ||
		got.Execution.Termination == "" {
		t.Fatalf("after the late end: %+v", got)
	}
	evts := s.timeline(v.Run.ID)
	checkSeqs(t, evts)
	if n := countOf(evts, events.ExecutionEnded); n != 2 {
		t.Fatalf("%d ended events, want lost and the late end", n)
	}
}

// The worker restarts mid-run while it cannot reach the control plane: the
// old process stops the agent and records the end; the new process (a new
// instance) relays that end, flagged recovery, which the control plane
// takes as the recovery end report and acknowledges at once, although the
// old process's last events never arrived (D-039, D-064).
func TestRunWorkerRestartedSendsTheRecoveryEnd(t *testing.T) {
	s := newRunsSetup(t, setupOpts{proxy: true})
	v := s.create("scenario:wait file="+filepath.Join(t.TempDir(), "never"), time.Minute)
	s.waitFor("the tool call", events.ExecutionToolCallStarted, v.Run.ID)
	accepting := s.get(v.Run.ID).Execution.InstanceID

	s.proxy.Pause()
	s.proxy.Cut()
	s.w.proc.stop(t) // stops the agent: worker_shutdown, recorded, not delivered
	s.w.start()      // the same state, a new instance
	waitFor(t, 10*time.Second, "the restarted worker to hold the ended execution", func() bool {
		h := s.w.held()
		return len(h) == 1 && h[0].State == executor.StateEnded
	})
	s.proxy.Resume()
	got := s.waitEnded(v.Run.ID)
	if got.Execution.RecoveringInstanceID == "" || got.Execution.RecoveringInstanceID == accepting ||
		got.Execution.InstanceID != accepting || got.Run.StopReason != execution.StopWorkerShutdown {
		t.Fatalf("after the recovery end: %+v", got)
	}
	evts := s.timeline(v.Run.ID)
	if n := countOf(evts, events.ExecutionEnded); n != 1 {
		t.Fatalf("%d ended events, want 1", n)
	}
	for _, e := range evts {
		if e.Type != events.ExecutionEnded {
			continue
		}
		if e.Payload["recovery"] != true {
			t.Errorf("ended event %v, want recovery", e.Payload)
		}
		// The old process's last events (its stop) never arrived, yet the
		// worker was told end_recorded and forgot the execution: they can
		// only come from the accepting instance, which is gone (D-039).
		var lastSeq float64
		switch n := e.Payload["last_seq"].(type) {
		case float64:
			lastSeq = n
		case uint64:
			lastSeq = float64(n)
		}
		if lastSeq <= float64(got.Execution.LastContiguousSeq) {
			t.Errorf("end's last_seq %v, stored up to %d: want the end ahead of what was stored", e.Payload["last_seq"], got.Execution.LastContiguousSeq)
		}
	}
}
