//go:build unix

package runbridge_test

import (
	"slices"
	"sync"
	"testing"
	"time"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/runbridge"
)

// Approvals over a real connection to a fake control plane (plan task
// A7): a request the policy sends to a person goes out on its own with its
// id and expiry, a person's ApprovalDecision answers it, a lost connection
// answers nothing, and the expiry denies on the worker's clock alone.

// fakeClock drives the executor's approval expiries: a timer fires only
// when the test advances the clock past it, never with real time.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Duration
	timers []*clockTimer
}

type clockTimer struct {
	at   time.Duration
	f    func()
	done bool
}

func (c *fakeClock) AfterFunc(d time.Duration, f func()) func() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &clockTimer{at: c.now + d, f: f}
	c.timers = append(c.timers, t)
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		was := !t.done
		t.done = true
		return was
	}
}

// advance moves the clock on by d and runs every timer that falls due.
func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now += d
	var due []func()
	for _, t := range c.timers {
		if !t.done && t.at <= c.now {
			t.done = true
			due = append(due, t.f)
		}
	}
	c.mu.Unlock()
	for _, f := range due {
		f()
	}
}

// armed is how many timers wait.
func (c *fakeClock) armed() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, t := range c.timers {
		if !t.done {
			n++
		}
	}
	return n
}

func askDispatch(id, repo, task string) *workerv1.ControlPlaneMessage {
	m := dispatch(id, repo, task)
	m.GetExecutionDispatch().Policy = executionv1.Policy_POLICY_ASK
	return m
}

func decisionMsg(execID, apprID string, d executionv1.Decision, by string) *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_ApprovalDecision{ApprovalDecision: &executionv1.ApprovalDecision{
		ApprovalId: apprID, ExecutionId: execID, Decision: d, DecidedBy: by,
	}}}
}

// until reads execution messages until one matches, and returns them all.
func (c *cpConn) until(t *testing.T, match func(*workerv1.WorkerMessage) bool) []*workerv1.WorkerMessage {
	t.Helper()
	var got []*workerv1.WorkerMessage
	for {
		m := c.recv(t)
		got = append(got, m)
		if match(m) {
			return got
		}
	}
}

func isAskedAlone(m *workerv1.WorkerMessage) bool { return m.GetApprovalAsked() != nil }

func isEnd(m *workerv1.WorkerMessage) bool { return m.GetExecutionEnded() != nil }

// answers are the approval_answered events among msgs, as
// "id outcome decided_by".
func answers(msgs []*workerv1.WorkerMessage) []string {
	var out []string
	for _, m := range msgs {
		if a := m.GetExecutionEvent().GetApprovalAnswered(); a != nil {
			out = append(out, a.GetApprovalId()+" "+a.GetOutcome().String()+" "+a.GetDecidedBy())
		}
	}
	return out
}

// A request the policy cannot place goes out on its own and in the
// timeline; a person's allow answers it; a repeat of the decision changes
// nothing; the run finishes.
func TestApprovalAskedAndAllowedOverTheConnection(t *testing.T) {
	clk := &fakeClock{}
	e := newEnv(t, runbridge.Options{})
	e.cfg.AfterFunc = clk.AfterFunc
	e.restartAs(instanceID)
	_, c := e.connect()
	c.held(t)
	id := ids.New(ids.Execution)
	c.send(askDispatch(id, e.repo, "scenario:permission kind=execute paths=build count=1"))
	msgs := c.until(t, isAskedAlone)
	asked := msgs[len(msgs)-1].GetApprovalAsked()
	if !ids.Valid(ids.ApprovalRequest, asked.GetApprovalId()) || asked.GetExecutionId() != id ||
		asked.GetExpiresAfterMs() != uint64(executor.DefaultApprovalExpiry/time.Millisecond) ||
		asked.GetToolCall().GetKind() != "execute" || !slices.Equal(asked.GetToolCall().GetPaths(), []string{"build"}) ||
		!slices.Equal(asked.GetOptions(), []executionv1.Decision{executionv1.Decision_DECISION_ALLOW_ONCE, executionv1.Decision_DECISION_DENY}) {
		t.Fatalf("asked on its own = %v", asked)
	}
	var inTimeline *executionv1.ApprovalAsked
	for _, m := range msgs {
		if a := m.GetExecutionEvent().GetApprovalAsked(); a != nil {
			inTimeline = a
		}
	}
	if inTimeline == nil || inTimeline.GetApprovalId() != asked.GetApprovalId() {
		t.Fatalf("the timeline's approval_asked = %v, want before the request on its own", inTimeline)
	}

	acct := ids.New(ids.Account)
	c.send(decisionMsg(id, asked.GetApprovalId(), executionv1.Decision_DECISION_ALLOW_ONCE, acct))
	c.send(decisionMsg(id, asked.GetApprovalId(), executionv1.Decision_DECISION_ALLOW_ONCE, acct))
	rest := c.until(t, isEnd)
	if got, want := answers(rest), []string{asked.GetApprovalId() + " APPROVAL_OUTCOME_ALLOWED " + acct}; !slices.Equal(got, want) {
		t.Fatalf("answers %v, want %v", got, want)
	}
	if end := rest[len(rest)-1].GetExecutionEnded(); end.GetOutcome() != executionv1.Outcome_OUTCOME_SUCCEEDED {
		t.Fatalf("end = %v", end)
	}
	if clk.armed() != 0 {
		t.Fatal("the expiry is still armed")
	}
}

// A blip during a pending request does not deny it: the worker keeps
// waiting while the connection is down, asks again on the next one, and the
// person's decision then answers it. The expiry still runs on the worker's
// clock alone: a request that falls due while the control plane is away is
// denied on time, and a decision arriving after that is recorded too late.
func TestABlipNeverDeniesButTheExpiryStillDoes(t *testing.T) {
	clk := &fakeClock{}
	e := newEnv(t, runbridge.Options{})
	e.cfg.AfterFunc = clk.AfterFunc
	e.restartAs(instanceID)
	cp, c := e.connect()
	c.held(t)
	id := ids.New(ids.Execution)
	c.send(askDispatch(id, e.repo, "scenario:permission kind=execute count=2"))
	first := c.until(t, isAskedAlone)
	firstID := first[len(first)-1].GetApprovalAsked().GetApprovalId()

	// A 10 s blip: the connection drops and stays away while the worker's
	// clock moves on 10 s.
	c.drop()
	clk.advance(10 * time.Second)
	c = cp.next(t)
	held := c.held(t)
	if len(held) != 1 || held[0].GetExecutionId() != id {
		t.Fatalf("held after the blip = %v", held)
	}
	c.send(reply(id, executionv1.HeldExecutionsReply_ACTION_CONTINUE, 0))
	again := c.until(t, isAskedAlone)
	if got := again[len(again)-1].GetApprovalAsked().GetApprovalId(); got != firstID {
		t.Fatalf("asked again %s, want the pending %s", got, firstID)
	}
	if a := answers(again); len(a) != 0 {
		t.Fatalf("the blip answered: %v", a)
	}
	acct := ids.New(ids.Account)
	c.send(decisionMsg(id, firstID, executionv1.Decision_DECISION_ALLOW_ONCE, acct))
	second := c.until(t, isAskedAlone)
	secondID := second[len(second)-1].GetApprovalAsked().GetApprovalId()
	if got, want := answers(second), []string{firstID + " APPROVAL_OUTCOME_ALLOWED " + acct}; !slices.Equal(got, want) {
		t.Fatalf("answers %v, want %v", got, want)
	}

	// The second falls due while the control plane is away: denied on
	// time, on the worker's clock.
	c.drop()
	clk.advance(executor.DefaultApprovalExpiry)
	e.wait(id)
	c = cp.next(t)
	c.held(t)
	c.send(reply(id, executionv1.HeldExecutionsReply_ACTION_CONTINUE, 0))
	// The click that comes after the expiry: too late.
	c.send(decisionMsg(id, secondID, executionv1.Decision_DECISION_ALLOW_ONCE, acct))
	all := c.until(t, isEnd)
	want := []string{
		firstID + " APPROVAL_OUTCOME_ALLOWED " + acct,
		secondID + " APPROVAL_OUTCOME_EXPIRED ",
	}
	if got := answers(all); !slices.Equal(got, want) {
		t.Fatalf("answers %v, want %v", got, want)
	}
	if end := all[len(all)-1].GetExecutionEnded(); end.GetOutcome() != executionv1.Outcome_OUTCOME_SUCCEEDED {
		t.Fatalf("end = %v", end)
	}
	for _, m := range all {
		if m.GetApprovalAsked() != nil {
			t.Fatalf("an answered request was asked again: %v", m)
		}
	}
	// The execution has ended: the late click is not added after the end
	// (nothing follows the end report); the control plane, which knows the
	// expiry too, answers it not_pending.
	c.quiet(t)
}

// A decision that reaches the worker after the request expired, while the
// execution still runs, is recorded on the wire as too late.
func TestADecisionAfterExpiryIsTooLate(t *testing.T) {
	clk := &fakeClock{}
	e := newEnv(t, runbridge.Options{})
	e.cfg.AfterFunc = clk.AfterFunc
	e.restartAs(instanceID)
	_, c := e.connect()
	c.held(t)
	id := ids.New(ids.Execution)
	c.send(askDispatch(id, e.repo, "scenario:permission kind=execute count=2"))
	first := c.until(t, isAskedAlone)
	firstID := first[len(first)-1].GetApprovalAsked().GetApprovalId()
	waitFor(t, func() bool { return clk.armed() == 1 })
	clk.advance(executor.DefaultApprovalExpiry)
	second := c.until(t, isAskedAlone) // the turn moves on to the second request
	secondID := second[len(second)-1].GetApprovalAsked().GetApprovalId()
	acct := ids.New(ids.Account)
	c.send(decisionMsg(id, firstID, executionv1.Decision_DECISION_ALLOW_ONCE, acct))
	c.send(decisionMsg(id, secondID, executionv1.Decision_DECISION_DENY, acct))
	rest := c.until(t, isEnd)
	want := []string{
		firstID + " APPROVAL_OUTCOME_EXPIRED ",
		firstID + " APPROVAL_OUTCOME_TOO_LATE " + acct,
		secondID + " APPROVAL_OUTCOME_DENIED " + acct,
	}
	if got := answers(append(second, rest...)); !slices.Equal(got, want) {
		t.Fatalf("answers %v, want %v", got, want)
	}
}
