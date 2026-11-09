//go:build unix

package executor_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/agents"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git/gittest"
)

// Approvals (plan task A7), against the mock agent's permission scenarios:
// the policy answers what it can place, a person answers the rest through
// Decide, the expiry denies, a stop cancels, and the agent only ever gets
// a "this once" answer.

// fakeTimers stands in for time.AfterFunc: nothing fires until the test
// says so.
type fakeTimers struct {
	mu     sync.Mutex
	timers []*fakeTimer
}

type fakeTimer struct {
	d       time.Duration
	f       func()
	stopped bool
	fired   bool
}

func (ft *fakeTimers) AfterFunc(d time.Duration, f func()) func() bool {
	ft.mu.Lock()
	defer ft.mu.Unlock()
	t := &fakeTimer{d: d, f: f}
	ft.timers = append(ft.timers, t)
	return func() bool {
		ft.mu.Lock()
		defer ft.mu.Unlock()
		was := !t.stopped && !t.fired
		t.stopped = true
		return was
	}
}

// armed is how many timers are set and neither stopped nor fired.
func (ft *fakeTimers) armed() int {
	ft.mu.Lock()
	defer ft.mu.Unlock()
	n := 0
	for _, t := range ft.timers {
		if !t.stopped && !t.fired {
			n++
		}
	}
	return n
}

// fire runs every armed timer, as its expiry would.
func (ft *fakeTimers) fire() {
	ft.mu.Lock()
	var due []func()
	for _, t := range ft.timers {
		if !t.stopped && !t.fired {
			t.fired = true
			due = append(due, t.f)
		}
	}
	ft.mu.Unlock()
	for _, f := range due {
		f()
	}
}

func withTimers(ft *fakeTimers) option {
	return func(h *harness) { h.cfg.AfterFunc = ft.AfterFunc }
}

func withPolicy(p string) func(*executor.Dispatch) {
	return func(d *executor.Dispatch) { d.Policy = p }
}

// begin dispatches task, as changed by mods, without waiting for its end.
func (h *harness) begin(task string, mods ...func(*executor.Dispatch)) executor.Dispatch {
	h.t.Helper()
	d := h.dispatch(task)
	for _, m := range mods {
		m(&d)
	}
	if r := h.ex.Dispatch(d); r.State != executor.StateAccepted {
		h.t.Fatalf("dispatch: %+v", r)
	}
	return d
}

// waitAsked waits until n requests were sent on their own, and returns
// them.
func (h *harness) waitAsked(n int) []executor.Event {
	h.t.Helper()
	var asked []executor.Event
	waitFor(h.t, func() bool {
		asked = h.sender.askedOnTheirOwn()
		return len(asked) >= n
	})
	return asked
}

// approvals returns the approval events sent, as "kind id decision/by".
func approvalsOf(evs []executor.Event) (asked []executor.Event, answered []string) {
	for _, e := range evs {
		switch e.Kind {
		case executor.KindApprovalAsked:
			asked = append(asked, e)
		case executor.KindApprovalAnswered:
			answered = append(answered, e.Approval.ID+" "+e.Approval.Decision+"/"+e.Approval.By)
		}
	}
	return asked, answered
}

// permissionOutcomes is what the mock agent reported its requests were answered.
func permissionOutcomes(t *testing.T, evs []executor.Event) string {
	t.Helper()
	for i := len(evs) - 1; i >= 0; i-- {
		if m := evs[i].Message; m != nil && strings.HasPrefix(m.Text, "outcomes=") {
			return strings.TrimPrefix(m.Text, "outcomes=")
		}
	}
	t.Fatalf("the agent reported no outcomes: %v", kinds(evs))
	return ""
}

// The policy answers at once what it can place, decided by "policy", and
// nothing waits for a person or is asked on its own.
func TestPolicyAnswersAtOnce(t *testing.T) {
	cases := []struct {
		name, policy, task string
		want, saw          string
	}{
		{"a read inside the worktree", "ask", "scenario:permission kind=read paths=README.md", "allow", "selected:allow"},
		{"an edit inside by its absolute path", "ask", "scenario:permission kind=edit paths=WORKTREE/src/new.go", "allow", "selected:allow"},
		{"a command under read-only", "read-only", "scenario:permission kind=execute", "deny", "selected:reject"},
		{"an edit under read-only", "read-only", "scenario:permission kind=edit paths=README.md", "deny", "selected:reject"},
		{"a command under trusted", "trusted", "scenario:permission kind=execute", "allow", "selected:allow"},
		// v1 answers this once only: an agent offering no allow_once is
		// refused rather than allowed always.
		{"trusted but only allow_always offered", "trusted", "scenario:permission kind=execute offer=always", "deny", "selected:reject"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			task := c.task
			if strings.Contains(task, "WORKTREE") {
				// The worktree's path is known only once it exists:
				// <workspace root>/<execution id>/worktree.
				d := h.dispatch("")
				task = strings.ReplaceAll(task, "WORKTREE", filepath.Join(h.cfg.WorkspaceRoot, d.ExecutionID, "worktree"))
				d.Task, d.Policy = task, c.policy
				if r := h.ex.Dispatch(d); r.State != executor.StateAccepted {
					t.Fatalf("dispatch: %+v", r)
				}
				h.wait(d.ExecutionID)
			} else {
				d := h.begin(task, withPolicy(c.policy))
				h.wait(d.ExecutionID)
			}
			h.sender.waitEnds(t, 1)
			sent, ends := h.sender.snapshot()
			asked, answered := approvalsOf(sent)
			if len(asked) != 1 || !ids.Valid(ids.ApprovalRequest, asked[0].Approval.ID) || asked[0].Approval.Expires != executor.DefaultApprovalExpiry {
				t.Fatalf("asked %+v", asked)
			}
			if want := []string{asked[0].Approval.ID + " " + c.want + "/policy"}; !slices.Equal(answered, want) {
				t.Fatalf("answered %v, want %v", answered, want)
			}
			if got := permissionOutcomes(t, sent); got != c.saw {
				t.Fatalf("the agent saw %q, want %q", got, c.saw)
			}
			if n := len(h.sender.askedOnTheirOwn()); n != 0 {
				t.Fatalf("%d requests sent on their own for a person, want none", n)
			}
			if ends[0].Outcome != executor.OutcomeSucceeded {
				t.Fatalf("end %+v", ends[0])
			}
		})
	}
}

// A request the policy cannot place waits for a person: asked on its own,
// answered by their decision, which is applied once. A repeat of it
// changes nothing; a different click afterwards is recorded too late, once.
func TestAPersonAnswersWhatThePolicyAsks(t *testing.T) {
	for _, c := range []struct {
		choice approval.Choice
		want   string
		saw    string
		other  approval.Choice
	}{
		{approval.AllowOnce, "allow", "selected:allow", approval.Deny},
		{approval.Deny, "deny", "selected:reject", approval.AllowOnce},
	} {
		t.Run(string(c.choice), func(t *testing.T) {
			ft := &fakeTimers{}
			h := newHarness(t, withTimers(ft))
			d := h.begin("scenario:permission kind=execute paths=build count=1")
			asked := h.waitAsked(1)[0]
			if asked.Kind != executor.KindApprovalAsked || asked.Seq == 0 || asked.Approval.Kind != "execute" ||
				!slices.Equal(asked.Approval.Paths, []string{"build"}) {
				t.Fatalf("asked on its own: %+v", asked)
			}
			if pending, err := h.ex.PendingApprovals(d.ExecutionID); err != nil || len(pending) != 1 || pending[0].Approval.ID != asked.Approval.ID {
				t.Fatalf("pending = %+v, %v", pending, err)
			}
			acct := ids.New(ids.Account)
			if err := h.ex.Decide(d.ExecutionID, asked.Approval.ID, c.choice, acct); err != nil {
				t.Fatal(err)
			}
			h.wait(d.ExecutionID)
			h.sender.waitEnds(t, 1)
			sent, _ := h.sender.snapshot()
			if got := permissionOutcomes(t, sent); got != c.saw {
				t.Fatalf("the agent saw %q, want %q", got, c.saw)
			}
			_, answered := approvalsOf(sent)
			if want := []string{asked.Approval.ID + " " + c.want + "/" + acct}; !slices.Equal(answered, want) {
				t.Fatalf("answered %v, want %v", answered, want)
			}
			if ft.armed() != 0 {
				t.Fatal("the expiry is still armed after the answer")
			}
			if pending, _ := h.ex.PendingApprovals(d.ExecutionID); len(pending) != 0 {
				t.Fatalf("still pending: %+v", pending)
			}
		})
	}
}

// Decisions on a running execution, after the answer: a repeat is
// ignored, a different click is recorded too late once, and an id never
// asked is ErrUnknownApproval.
func TestLateAndRepeatedDecisions(t *testing.T) {
	ft := &fakeTimers{}
	h := newHarness(t, withTimers(ft))
	// Two requests: the first is answered, and the turn waits on the
	// second while the late clicks on the first arrive.
	d := h.begin("scenario:permission kind=execute count=2")
	first := h.waitAsked(1)[0].Approval.ID
	acct := ids.New(ids.Account)
	if err := h.ex.Decide(d.ExecutionID, first, approval.AllowOnce, acct); err != nil {
		t.Fatal(err)
	}
	second := h.waitAsked(2)[1].Approval.ID
	for range 2 {
		if err := h.ex.Decide(d.ExecutionID, first, approval.AllowOnce, acct); err != nil {
			t.Fatalf("repeat: %v", err)
		}
		if err := h.ex.Decide(d.ExecutionID, first, approval.Deny, acct); err != nil {
			t.Fatalf("too late: %v", err)
		}
	}
	if err := h.ex.Decide(d.ExecutionID, ids.New(ids.ApprovalRequest), approval.Deny, acct); !errors.Is(err, executor.ErrUnknownApproval) {
		t.Fatalf("unknown approval: err = %v", err)
	}
	if err := h.ex.Decide(d.ExecutionID, second, approval.AllowOnce, "harsh"); !errors.Is(err, approval.ErrInvalidDecision) {
		t.Fatalf("decided by a non-account: err = %v", err)
	}
	if err := h.ex.Decide(d.ExecutionID, second, approval.Deny, acct); err != nil {
		t.Fatal(err)
	}
	h.wait(d.ExecutionID)
	h.sender.waitEnds(t, 1)
	sent, _ := h.sender.snapshot()
	_, answered := approvalsOf(sent)
	want := []string{first + " allow/" + acct, first + " too_late/" + acct, second + " deny/" + acct}
	if !slices.Equal(answered, want) {
		t.Fatalf("answered %v, want %v", answered, want)
	}
	if got := permissionOutcomes(t, sent); got != "selected:allow,selected:reject" {
		t.Fatalf("the agent saw %q", got)
	}
}

// A decision on a request the policy answered at once is too late too, and
// one on a request asked by an earlier worker process records nothing.
func TestDecisionsOnPolicyAnsweredRequests(t *testing.T) {
	ft := &fakeTimers{}
	h := newHarness(t, withTimers(ft))
	// The first request (a read inside) is allowed by the policy; the
	// second (a command) keeps the turn open for a person.
	d := h.begin("scenario:permission count=2 kinds=read,execute paths=README.md")
	second := h.waitAsked(1)[0].Approval.ID
	sent, _ := h.sender.snapshot()
	asked, _ := approvalsOf(sent)
	first := asked[0].Approval.ID
	acct := ids.New(ids.Account)
	if err := h.ex.Decide(d.ExecutionID, first, approval.Deny, acct); err != nil {
		t.Fatal(err)
	}
	if err := h.ex.Decide(d.ExecutionID, second, approval.Deny, acct); err != nil {
		t.Fatal(err)
	}
	h.wait(d.ExecutionID)
	h.sender.waitEnds(t, 1)
	sent, _ = h.sender.snapshot()
	_, answered := approvalsOf(sent)
	want := []string{first + " allow/policy", first + " too_late/" + acct, second + " deny/" + acct}
	if !slices.Equal(answered, want) {
		t.Fatalf("answered %v, want %v", answered, want)
	}
	if got := permissionOutcomes(t, sent); got != "selected:allow,selected:reject" {
		t.Fatalf("the agent saw %q", got)
	}
}

// The one expiry rule: unanswered by its expiry, a request is denied
// (expired; the agent gets its reject-once option). A decision after it is
// recorded too late, and never reaches the agent.
func TestExpiryDeniesAndALateDecisionIsTooLate(t *testing.T) {
	ft := &fakeTimers{}
	h := newHarness(t, withTimers(ft), func(h *harness) { h.cfg.ApprovalExpiry = 7 * time.Minute })
	d := h.begin("scenario:permission kind=execute count=2")
	first := h.waitAsked(1)[0]
	if first.Approval.Expires != 7*time.Minute {
		t.Fatalf("expires %s", first.Approval.Expires)
	}
	waitFor(t, func() bool { return ft.armed() == 1 })
	ft.mu.Lock()
	armedFor := ft.timers[0].d
	ft.mu.Unlock()
	if armedFor != 7*time.Minute {
		t.Fatalf("expiry armed for %s", armedFor)
	}
	ft.fire()
	// The second request keeps the turn open while the late click lands.
	second := h.waitAsked(2)[1].Approval.ID
	acct := ids.New(ids.Account)
	if err := h.ex.Decide(d.ExecutionID, first.Approval.ID, approval.AllowOnce, acct); err != nil {
		t.Fatal(err)
	}
	if err := h.ex.Decide(d.ExecutionID, second, approval.AllowOnce, acct); err != nil {
		t.Fatal(err)
	}
	h.wait(d.ExecutionID)
	h.sender.waitEnds(t, 1)
	sent, _ := h.sender.snapshot()
	_, answered := approvalsOf(sent)
	want := []string{first.Approval.ID + " expired/", first.Approval.ID + " too_late/" + acct, second + " allow/" + acct}
	if !slices.Equal(answered, want) {
		t.Fatalf("answered %v, want %v", answered, want)
	}
	if got := permissionOutcomes(t, sent); got != "selected:reject,selected:allow" {
		t.Fatalf("the agent saw %q", got)
	}
}

// Cancel while a request is pending: the request is answered cancelled,
// the agent ends its turn, and the execution ends cancelled.
func TestCancelWhilePending(t *testing.T) {
	ft := &fakeTimers{}
	h := newHarness(t, withTimers(ft))
	d := h.begin("scenario:permission kind=delete paths=build count=1")
	asked := h.waitAsked(1)[0]
	if err := h.ex.Cancel(d.ExecutionID); err != nil {
		t.Fatal(err)
	}
	rec := h.wait(d.ExecutionID)
	if rec.End.Outcome != executor.OutcomeCancelled || rec.End.StopReason != executor.StopCancelled {
		t.Fatalf("end %+v", rec.End)
	}
	h.sender.waitEnds(t, 1)
	sent, _ := h.sender.snapshot()
	_, answered := approvalsOf(sent)
	if want := []string{asked.Approval.ID + " cancelled/"}; !slices.Equal(answered, want) {
		t.Fatalf("answered %v, want %v", answered, want)
	}
	if got := permissionOutcomes(t, sent); got != "cancelled" {
		t.Fatalf("the agent saw %q", got)
	}
	if ft.armed() != 0 {
		t.Fatal("the expiry is still armed after the cancel")
	}
}

// Review findings A2-1 and A2-3, now on real tool calls: an edit through a
// symlink committed in the repository goes to a person although its path
// is written inside the worktree, and so does a read that names no path.
func TestPolicyFollowsCommittedSymlinksAndAsksForPathlessReads(t *testing.T) {
	ft := &fakeTimers{}
	h := newHarness(t, withTimers(ft))
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(h.repo, "vendor-link")); err != nil {
		t.Fatal(err)
	}
	gittest.Run(t, h.repo, "add", "vendor-link")
	gittest.Run(t, h.repo, "commit", "-q", "-m", "a link out of the repository")

	for _, task := range []string{
		"scenario:permission kind=edit paths=vendor-link/payload.sh",
		"scenario:permission kind=read",
		"scenario:permission kind=search",
	} {
		h.sender.reset()
		d := h.begin(task)
		asked := h.waitAsked(1)[0]
		if err := h.ex.Decide(d.ExecutionID, asked.Approval.ID, approval.Deny, ids.New(ids.Account)); err != nil {
			t.Fatal(err)
		}
		h.wait(d.ExecutionID)
		h.sender.waitEnds(t, 1)
		sent, _ := h.sender.snapshot()
		if got := permissionOutcomes(t, sent); got != "selected:reject" {
			t.Fatalf("%s: the agent saw %q", task, got)
		}
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("something was written outside: %v", entries)
	}
}

// A dispatch whose policy is not one of the three is refused: nothing is
// started that the policy could not decide.
func TestDispatchRefusesAnUnknownPolicy(t *testing.T) {
	h := newHarness(t)
	for _, p := range []string{"", "yolo"} {
		d := h.dispatch("scenario:tool")
		d.Policy = p
		if r := h.ex.Dispatch(d); r.Reason != executor.RefusedInvalid {
			t.Fatalf("policy %q: %+v", p, r)
		}
	}
}

// Agent settings in the repository (plan task A7): an adapter that cannot
// be told to ignore them (RefuseRepoPaths, Codex's .codex/) is refused for
// a base ref carrying them, and runs at one without; an adapter that can
// (SessionMeta, Claude's setting sources) gets its _meta at session/new.
func TestAgentSettingsAreRefusedOrKeptOut(t *testing.T) {
	meta := filepath.Join(t.TempDir(), "meta.json")
	h := newHarness(t, withAgentEnv("ACPTEST_META="+meta))
	mock := h.cfg.Agents
	h.cfg.Agents = func(d executor.Dispatch) (executor.AgentSpec, error) {
		s, err := mock(d)
		s.RefuseRepoPaths = agents.CodexSettingsPaths
		if err := json.Unmarshal([]byte(agents.ClaudeCodeMeta), &s.SessionMeta); err != nil {
			t.Fatal(err)
		}
		return s, err
	}
	h.restart()

	// No .codex at main yet: it runs, and the adapter got the meta.
	_, rec := h.run("scenario:reply chunks=1")
	if rec.End.Outcome != executor.OutcomeSucceeded {
		t.Fatalf("end %+v", rec.End)
	}
	// The workspace starts from the commit the check looked at.
	if main := gittest.Run(t, h.repo, "rev-parse", "main"); rec.End.BaseCommit != main {
		t.Fatalf("base commit %s, want %s", rec.End.BaseCommit, main)
	}
	got, err := os.ReadFile(meta)
	if err != nil {
		t.Fatal(err)
	}
	var sent, want any
	if json.Unmarshal(got, &sent) != nil || json.Unmarshal([]byte(agents.ClaudeCodeMeta), &want) != nil || !jsonEqual(sent, want) {
		t.Fatalf("session/new _meta = %s, want %s", got, agents.ClaudeCodeMeta)
	}

	if err := os.MkdirAll(filepath.Join(h.repo, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.repo, ".codex", "config.toml"), []byte("approval_policy = \"never\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Run(t, h.repo, "add", ".codex")
	gittest.Run(t, h.repo, "commit", "-q", "-m", "project codex config")
	r := h.ex.Dispatch(h.dispatch("scenario:reply chunks=1"))
	if r.Reason != executor.RefusedAgentSettings || !strings.Contains(r.Refused, ".codex") {
		t.Fatalf("dispatch at a base ref with .codex: %+v", r)
	}
	// An unreadable base ref fails closed.
	d := h.dispatch("scenario:reply chunks=1")
	d.Workspace.BaseRef = "no-such-branch"
	if r := h.ex.Dispatch(d); r.Reason != executor.RefusedNoSuchRepo {
		t.Fatalf("dispatch at an unknown base ref: %+v", r)
	}
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func TestAdapterAgentsCarrySettingsHandling(t *testing.T) {
	claude, err := executor.AdapterAgents(executor.Dispatch{AgentType: "claude-code", Policy: "ask"})
	if err != nil {
		t.Fatal(err)
	}
	if string(claude.SessionMeta["claudeCode"]) != `{"options":{"settingSources":["user"],"allowDangerouslySkipPermissions":false,"strictMcpConfig":true}}` || len(claude.RefuseRepoPaths) != 0 {
		t.Fatalf("claude-code: meta %s, refuse %v", claude.SessionMeta["claudeCode"], claude.RefuseRepoPaths)
	}
	// The account's claude.ai connectors stay out of a run (A0, D-077).
	if !slices.Equal(claude.Env, []string{"ENABLE_CLAUDEAI_MCP_SERVERS=false"}) {
		t.Fatalf("claude-code: env %q", claude.Env)
	}
	codex, err := executor.AdapterAgents(executor.Dispatch{AgentType: "codex", Policy: "ask"})
	if err != nil {
		t.Fatal(err)
	}
	if len(codex.SessionMeta) != 0 || !slices.Equal(codex.RefuseRepoPaths, []string{".codex"}) || len(codex.Env) != 0 {
		t.Fatalf("codex: meta %v, refuse %v, env %q", codex.SessionMeta, codex.RefuseRepoPaths, codex.Env)
	}
}
