//go:build unix

package executor_test

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor/acptest"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git/gittest"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor"
)

// recSender records what the executor hands to the control plane.
type recSender struct {
	mu     sync.Mutex
	events []executor.Event
	ends   []executor.EndReport
	asked  []executor.Event // requests sent on their own
	ch     chan struct{}
}

func newRecSender() *recSender { return &recSender{ch: make(chan struct{}, 1)} }

func (s *recSender) SendEvent(_ string, ev executor.Event) {
	s.mu.Lock()
	s.events = append(s.events, ev)
	s.mu.Unlock()
	s.poke()
}

func (s *recSender) SendEnded(_ string, end executor.EndReport) {
	s.mu.Lock()
	s.ends = append(s.ends, end)
	s.mu.Unlock()
	s.poke()
}

func (s *recSender) SendApprovalAsked(_ string, ev executor.Event) {
	s.mu.Lock()
	s.asked = append(s.asked, ev)
	s.mu.Unlock()
	s.poke()
}

// askedOnTheirOwn returns the requests sent with SendApprovalAsked.
func (s *recSender) askedOnTheirOwn() []executor.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.asked)
}

func (s *recSender) poke() {
	select {
	case s.ch <- struct{}{}:
	default:
	}
}

func (s *recSender) snapshot() ([]executor.Event, []executor.EndReport) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.events), slices.Clone(s.ends)
}

func (s *recSender) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events, s.ends, s.asked = nil, nil, nil
}

// waitEnds waits until n end reports were sent.
func (s *recSender) waitEnds(t *testing.T, n int) []executor.EndReport {
	t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		if _, ends := s.snapshot(); len(ends) >= n {
			return ends
		}
		select {
		case <-s.ch:
		case <-deadline:
			t.Fatalf("waited for %d end reports", n)
		}
	}
}

// harness is one executor over temp directories and a throwaway repository,
// running the mock agent from this test binary.
type harness struct {
	t      *testing.T
	cfg    executor.Config
	repo   string
	sender *recSender
	env    []string
	ex     *executor.Executor
}

type option func(*harness)

func withAgentEnv(kv ...string) option { return func(h *harness) { h.env = append(h.env, kv...) } }

func withBuffer(l executor.BufferLimits) option {
	return func(h *harness) { h.cfg.Buffer = l }
}

func withContainment(c supervisor.Containment) option {
	return func(h *harness) { h.cfg.Containment = c }
}

func withTimings(cancel, backstop time.Duration) option {
	return func(h *harness) { h.cfg.CancelGrace, h.cfg.BackstopGrace = cancel, backstop }
}

func newHarness(t *testing.T, opts ...option) *harness {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, repo: gittest.NewRepo(t), sender: newRecSender()}
	h.cfg = executor.Config{
		StateDir:      t.TempDir(),
		WorkspaceRoot: t.TempDir(),
		InstanceID:    "instance-a",
		Containment:   supervisor.NewProcessGroup(supervisor.StopTimings{TermGrace: time.Second, KillWait: time.Second}),
		Sender:        h.sender,
		Host:          executor.HostIDs{MachineID: "machine-a", BootID: "boot-1"},
		ExitGrace:     2 * time.Second,
		CancelGrace:   time.Second,
	}
	for _, o := range opts {
		o(h)
	}
	h.cfg.Agents = mockAgents(self, h.env)
	h.start()
	return h
}

// start opens an executor on the harness's directories, as a worker
// (re)start does.
func (h *harness) start() {
	h.t.Helper()
	ex, err := executor.New(h.cfg)
	if err != nil {
		h.t.Fatal(err)
	}
	h.ex = ex
	h.t.Cleanup(func() { _ = ex.Close() })
}

// restart closes the executor and opens a new one on the same state.
func (h *harness) restart() {
	h.t.Helper()
	if err := h.ex.Close(); err != nil {
		h.t.Fatal(err)
	}
	h.start()
}

func (h *harness) dispatch(task string) executor.Dispatch {
	return executor.Dispatch{
		ExecutionID: ids.New(ids.Execution),
		RunID:       ids.New(ids.AgentRun),
		Attempt:     1,
		AgentType:   "mock",
		Workspace:   executor.Workspace{RepoPath: h.repo, BaseRef: "main"},
		Task:        task,
		Limits:      executor.Limits{Duration: time.Minute},
		Policy:      "ask",
	}
}

// run dispatches task and waits for the end.
func (h *harness) run(task string) (executor.Dispatch, executor.Record) {
	h.t.Helper()
	d := h.dispatch(task)
	if r := h.ex.Dispatch(d); r.State != executor.StateAccepted || r.InstanceID != h.cfg.InstanceID {
		h.t.Fatalf("dispatch: %+v", r)
	}
	return d, h.wait(d.ExecutionID)
}

func (h *harness) wait(id string) executor.Record {
	h.t.Helper()
	done, err := h.ex.Done(id)
	if err != nil {
		h.t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		h.t.Fatalf("execution %s did not end", id)
	}
	rec, err := h.ex.Record(id)
	if err != nil {
		h.t.Fatal(err)
	}
	return rec
}

func kinds(evs []executor.Event) []executor.Kind {
	out := make([]executor.Kind, len(evs))
	for i, e := range evs {
		out[i] = e.Kind
	}
	return out
}

// contiguous checks that evs cover 1..n with no hole and no overlap.
func contiguous(t *testing.T, evs []executor.Event) {
	t.Helper()
	var last uint64
	for _, e := range evs {
		if e.Seq != last+1 {
			t.Fatalf("seq %d follows %d: %v", e.Seq, last, kinds(evs))
		}
		last = e.Last()
	}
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

func readEnviron(t *testing.T, pid int) []string {
	t.Helper()
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	if err != nil {
		t.Skipf("cannot read the agent's environment: %v", err)
	}
	return strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
}

// mockAgents runs the mock agent from this test binary.
func mockAgents(self string, env []string) executor.AgentResolver {
	return func(executor.Dispatch) (executor.AgentSpec, error) {
		return executor.AgentSpec{
			Path: self,
			// The agent is this race-built binary: without this its race
			// runtime sleeps a second at exit.
			Env:          append([]string{acptest.AgentEnv + "=1", "GORACE=atexit_sleep_ms=0"}, env...),
			ConfigDirEnv: "ACPTEST_CONFIG_DIR",
			Mode:         "default",
		}, nil
	}
}
