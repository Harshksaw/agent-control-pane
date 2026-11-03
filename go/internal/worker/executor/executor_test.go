//go:build unix

package executor_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git/gittest"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor"
)

func TestToolScenarioKeepsOrderAndWorkspace(t *testing.T) {
	h := newHarness(t)
	d, rec := h.run("scenario:tool")

	end := rec.End
	if rec.State != executor.StateEnded || end == nil {
		t.Fatalf("record = %+v", rec)
	}
	if end.Outcome != executor.OutcomeSucceeded || end.StopReason != executor.StopEndTurn {
		t.Fatalf("end = %+v", end)
	}
	// The fallback containment never claims a verified stop.
	if end.Termination != executor.TerminationUnverified || end.Containment != "process_group" {
		t.Fatalf("termination = %s via %s", end.Termination, end.Containment)
	}

	ends := h.sender.waitEnds(t, 1)
	sent, _ := h.sender.snapshot()
	want := []executor.Kind{executor.KindStarted, executor.KindToolCall, executor.KindToolCall, executor.KindToolCall, executor.KindMessage}
	if !slices.Equal(kinds(sent), want) {
		t.Fatalf("sent kinds = %v, want %v", kinds(sent), want)
	}
	contiguous(t, sent)
	if ends[0].LastSeq != 5 || len(ends) != 1 {
		t.Fatalf("ends = %+v", ends)
	}
	if st := sent[0].Started; st.Mode != "default" || st.AgentName != "acptest-agent" || st.SessionID == "" {
		t.Fatalf("started = %+v", st)
	}
	statuses := []string{sent[1].ToolCall.Status, sent[2].ToolCall.Status, sent[3].ToolCall.Status}
	if !slices.Equal(statuses, []string{"pending", "in_progress", "completed"}) {
		t.Fatalf("tool statuses = %v", statuses)
	}
	if tc := sent[1].ToolCall; tc.Kind != "execute" || !slices.Equal(tc.Paths, []string{"README.md"}) || tc.Title != "Run mock tool" {
		t.Fatalf("tool call = %+v", tc)
	}
	if m := sent[4].Message; !m.Final || m.Text != "tool done" || m.Bytes != 9 {
		t.Fatalf("final message = %+v", m)
	}
	// The buffer holds the same events, byte for byte.
	buffered, err := h.ex.Events(d.ExecutionID, 0)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(buffered)
	b, _ := json.Marshal(sent)
	if string(a) != string(b) {
		t.Fatalf("buffer differs from what was sent:\n%s\n%s", a, b)
	}

	// The worktree and branch exist; the agent config directory is gone.
	if end.Branch != "ro/"+d.ExecutionID || end.Worktree == "" || end.BaseCommit == "" {
		t.Fatalf("workspace in end report = %+v", end)
	}
	if got := gittest.Run(t, end.Worktree, "symbolic-ref", "--short", "HEAD"); got != end.Branch {
		t.Fatalf("worktree on %s", got)
	}
	if _, err := os.Stat(filepath.Join(h.cfg.WorkspaceRoot, d.ExecutionID, "agent-config")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("agent config dir left behind: %v", err)
	}
}

// A streamed reply is one message event, its chunks in wire order.
func TestStreamedReplyIsOneOrderedMessage(t *testing.T) {
	h := newHarness(t)
	_, rec := h.run("scenario:reply chunks=50")
	h.sender.waitEnds(t, 1)
	sent, _ := h.sender.snapshot()
	if !slices.Equal(kinds(sent), []executor.Kind{executor.KindStarted, executor.KindMessage}) {
		t.Fatalf("kinds = %v", kinds(sent))
	}
	var want strings.Builder
	for i := 0; i < 50; i++ {
		fmt.Fprintf(&want, "chunk-%03d;", i)
	}
	if m := sent[1].Message; m.Text != want.String() || m.Bytes != want.Len() || !m.Final {
		t.Fatalf("message = %+v", m)
	}
	if rec.End.Outcome != executor.OutcomeSucceeded {
		t.Fatalf("end = %+v", rec.End)
	}
}

func TestUsageIsKeptAsSent(t *testing.T) {
	h := newHarness(t)
	_, rec := h.run("scenario:usage")
	h.sender.waitEnds(t, 1)
	sent, _ := h.sender.snapshot()
	if !slices.Equal(kinds(sent), []executor.Kind{executor.KindStarted, executor.KindUsage, executor.KindMessage}) {
		t.Fatalf("kinds = %v", kinds(sent))
	}
	var u struct {
		SessionUpdate string `json:"sessionUpdate"`
		Used          int    `json:"used"`
		Cost          struct {
			Amount   float64 `json:"amount"`
			Currency string  `json:"currency"`
		} `json:"cost"`
	}
	if err := json.Unmarshal(sent[1].Usage, &u); err != nil || u.Used != 1234 || u.Cost.Currency != "USD" || u.SessionUpdate != "usage_update" {
		t.Fatalf("usage = %s (%v)", sent[1].Usage, err)
	}
	if string(rec.End.Usage) != string(sent[1].Usage) {
		t.Fatalf("end usage = %s", rec.End.Usage)
	}
}

// Until approvals exist (A7), every request is denied, and "always" is
// never chosen.
func TestPermissionsAreDeniedOnceByDefault(t *testing.T) {
	h := newHarness(t)
	_, rec := h.run("scenario:permission count=2")
	h.sender.waitEnds(t, 1)
	sent, _ := h.sender.snapshot()
	var answers []string
	for _, e := range sent {
		if e.Kind == executor.KindApprovalAsked && !slices.Equal(e.Approval.Options, []string{"allow_once", "allow_always", "reject_once"}) {
			t.Fatalf("asked = %+v", e.Approval)
		}
		if e.Kind == executor.KindApprovalAnswered {
			answers = append(answers, e.Approval.Decision+"/"+e.Approval.By)
		}
	}
	if !slices.Equal(answers, []string{"deny/policy", "deny/policy"}) {
		t.Fatalf("answers = %v", answers)
	}
	last := sent[len(sent)-1]
	if last.Message == nil || last.Message.Text != "outcomes=selected:reject,selected:reject" {
		t.Fatalf("last = %+v", last)
	}
	if rec.End.Outcome != executor.OutcomeSucceeded {
		t.Fatalf("end = %+v", rec.End)
	}
}

type alwaysAllow struct{}

func (alwaysAllow) Decide(_ context.Context, req executor.PermissionRequest) executor.Decision {
	for _, o := range req.Options {
		if o.Kind == "allow_always" {
			return executor.Decision{OptionID: o.ID, By: "test"}
		}
	}
	return executor.Decision{}
}

// v1 answers "this once" only: an approver choosing "always" is answered
// as cancelled.
func TestAllowAlwaysIsNeverSent(t *testing.T) {
	h := newHarness(t, func(h *harness) { h.cfg.Approver = alwaysAllow{} })
	_, rec := h.run("scenario:permission count=1")
	h.sender.waitEnds(t, 1)
	sent, _ := h.sender.snapshot()
	last := sent[len(sent)-1]
	if last.Message == nil || last.Message.Text != "outcomes=cancelled" {
		t.Fatalf("last = %+v", last)
	}
	if rec.End.Outcome != executor.OutcomeFailed || rec.End.AgentStopReason != "cancelled" {
		t.Fatalf("end = %+v", rec.End)
	}
}

func TestModeThatCannotBePinnedFailsBeforeAnyPrompt(t *testing.T) {
	for _, behaviour := range []string{"stuck", "none"} {
		t.Run(behaviour, func(t *testing.T) {
			h := newHarness(t, withAgentEnv("ACPTEST_MODE="+behaviour))
			_, rec := h.run("scenario:reply chunks=3")
			if rec.End.Outcome != executor.OutcomeFailed || rec.End.StopReason != executor.StopModeMismatch {
				t.Fatalf("end = %+v", rec.End)
			}
			h.sender.waitEnds(t, 1)
			if sent, _ := h.sender.snapshot(); len(sent) != 0 {
				t.Fatalf("events before a pinned mode: %v", kinds(sent))
			}
		})
	}
}

func TestLeavingThePinnedModeFails(t *testing.T) {
	h := newHarness(t)
	_, rec := h.run("scenario:mode to=bypassPermissions")
	if rec.End.Outcome != executor.OutcomeFailed || rec.End.StopReason != executor.StopModeMismatch {
		t.Fatalf("end = %+v", rec.End)
	}
	h.sender.waitEnds(t, 1)
	sent, _ := h.sender.snapshot()
	if !slices.ContainsFunc(sent, func(e executor.Event) bool {
		return e.Kind == executor.KindModeChanged && e.Mode == "bypassPermissions"
	}) {
		t.Fatalf("no mode_changed event: %v", kinds(sent))
	}
}

func TestRepeatDispatchNeverStartsTwice(t *testing.T) {
	starts := filepath.Join(t.TempDir(), "starts")
	release := filepath.Join(t.TempDir(), "release")
	h := newHarness(t, withAgentEnv("ACPTEST_STARTS="+starts))
	d := h.dispatch("scenario:wait file=" + release)

	// Concurrent first dispatches: one is accepted, the others are answered
	// from the record it wrote.
	var wg sync.WaitGroup
	replies := make([]executor.Reply, 8)
	for i := range replies {
		wg.Add(1)
		go func() {
			defer wg.Done()
			replies[i] = h.ex.Dispatch(d)
		}()
	}
	wg.Wait()
	for _, r := range replies {
		if r.Refused != "" || (r.State != executor.StateAccepted && r.State != executor.StateRunning) {
			t.Fatalf("reply = %+v", r)
		}
	}
	// The record says accepted or running; the worker answers with it.
	waitFor(t, func() bool {
		rec, _ := h.ex.Record(d.ExecutionID)
		return rec.State == executor.StateRunning && rec.SessionID != ""
	})
	if r := h.ex.Dispatch(d); r.State != executor.StateRunning || r.End != nil {
		t.Fatalf("repeat while running = %+v", r)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	h.wait(d.ExecutionID)
	r := h.ex.Dispatch(d)
	if r.State != executor.StateEnded || r.End == nil || r.End.Outcome != executor.OutcomeSucceeded {
		t.Fatalf("repeat after the end = %+v", r)
	}
	// A repeat after a worker restart is answered from the record too.
	h.restart()
	if r := h.ex.Dispatch(d); r.State != executor.StateEnded || r.End == nil {
		t.Fatalf("repeat after restart = %+v", r)
	}
	b, err := os.ReadFile(starts)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), "\n"); n != 1 {
		t.Fatalf("agent started %d times", n)
	}
}

func TestDispatchRefusals(t *testing.T) {
	h := newHarness(t)
	type refusal struct {
		mutate func(*executor.Dispatch)
		reason executor.RefusalReason
	}
	cases := map[string]refusal{
		"bad id":          {func(d *executor.Dispatch) { d.ExecutionID = "exec_../../etc" }, executor.RefusedInvalid},
		"no task":         {func(d *executor.Dispatch) { d.Task = " " }, executor.RefusedInvalid},
		"no duration":     {func(d *executor.Dispatch) { d.Limits.Duration = 0 }, executor.RefusedInvalid},
		"no repo":         {func(d *executor.Dispatch) { d.Workspace.RepoPath = filepath.Join(t.TempDir(), "missing") }, executor.RefusedNoSuchRepo},
		"relative repo":   {func(d *executor.Dispatch) { d.Workspace.RepoPath = "repo" }, executor.RefusedNoSuchRepo},
		"not a git repo":  {func(d *executor.Dispatch) { d.Workspace.RepoPath = t.TempDir() }, executor.RefusedNoSuchRepo},
		"no base ref":     {func(d *executor.Dispatch) { d.Workspace.BaseRef = "" }, executor.RefusedInvalid},
		"unknown iso":     {func(d *executor.Dispatch) { d.Isolation = "container" }, executor.RefusedInvalid},
		"real agent host": {func(d *executor.Dispatch) { d.AgentType = "claude-code" }, executor.RefusedIsolationUnavailable},
		"no run user":     {func(d *executor.Dispatch) { d.Isolation = executor.IsolationRunUser }, executor.RefusedIsolationUnavailable},
	}
	for name, c := range cases {
		d := h.dispatch("scenario:tool")
		c.mutate(&d)
		if r := h.ex.Dispatch(d); r.Refused == "" || r.State != "" || r.Reason != c.reason {
			t.Fatalf("%s: reply = %+v, want reason %s", name, r, c.reason)
		}
	}
	// A base ref that does not resolve is found only once the worktree is
	// made: the execution is accepted, then fails, and starts nothing.
	d := h.dispatch("scenario:tool")
	d.Workspace.BaseRef = "no-such-branch"
	if r := h.ex.Dispatch(d); r.State != executor.StateAccepted {
		t.Fatalf("reply = %+v", r)
	}
	rec := h.wait(d.ExecutionID)
	if rec.End.StopReason != executor.StopWorkspaceFailed || rec.End.Termination != executor.TerminationVerified || rec.Process != nil {
		t.Fatalf("end = %+v process = %+v", rec.End, rec.Process)
	}
}

// The agent's environment carries none of the worker's RO_ settings, no
// ambient credential or session bus (D-045), and points at the execution's
// own config directory. Its provider sign-in and toolchain stay.
func TestAgentEnvironmentIsIsolated(t *testing.T) {
	t.Setenv("RO_WORKER_STATE_DIR", "/should/not/leak")
	t.Setenv("ACPTEST_CONFIG_DIR", "/the/users/own/config")
	for _, k := range withheldByTest {
		t.Setenv(k, "/should/not/leak")
	}
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-stays")
	t.Setenv("GOPATH", "/toolchain/stays")
	h := newHarness(t)
	d := h.dispatch("scenario:tool")
	// Read the agent's environment from /proc while it runs.
	release := filepath.Join(t.TempDir(), "release")
	d.Task = "scenario:wait file=" + release
	if r := h.ex.Dispatch(d); r.State != executor.StateAccepted {
		t.Fatal(r)
	}
	var rec executor.Record
	waitFor(t, func() bool {
		rec, _ = h.ex.Record(d.ExecutionID)
		return rec.State == executor.StateRunning && rec.Process != nil
	})
	env := readEnviron(t, rec.Process.PID)
	if slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "RO_WORKER_") }) {
		t.Fatalf("worker setting leaked into the agent: %v", env)
	}
	assertWithheld(t, env)
	for _, kv := range []string{"ANTHROPIC_API_KEY=sk-ant-stays", "GOPATH=/toolchain/stays"} {
		if !slices.Contains(env, kv) {
			t.Fatalf("env lacks %s: %v", kv, env)
		}
	}
	wantCfg := "ACPTEST_CONFIG_DIR=" + filepath.Join(h.cfg.WorkspaceRoot, d.ExecutionID, "agent-config")
	if !slices.Contains(env, wantCfg) || !slices.Contains(env, "RO_EXECUTION_ID="+d.ExecutionID) {
		t.Fatalf("env lacks %s or the execution tag: %v", wantCfg, env)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	h.wait(d.ExecutionID)
}

// withheldByTest are worker variables the agent must not inherit (D-045).
var withheldByTest = []string{"SSH_AUTH_SOCK", "SSH_AGENT_PID", "GH_TOKEN", "GITHUB_TOKEN", "GITLAB_TOKEN",
	"GIT_ASKPASS", "DBUS_SESSION_BUS_ADDRESS", "XDG_RUNTIME_DIR"}

// assertWithheld fails if the agent's environment sets any of
// withheldByTest.
func assertWithheld(t *testing.T, env []string) {
	t.Helper()
	for _, k := range withheldByTest {
		if slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, k+"=") }) {
			t.Fatalf("%s leaked into the agent: %v", k, env)
		}
	}
}

// An unknown approval policy refuses the dispatch: it must never reach an
// adapter that maps it to a mode.
func TestAdapterAgentsRefusesAnUnknownPolicy(t *testing.T) {
	for _, policy := range []string{"", "readonly", "Trusted"} {
		_, err := executor.AdapterAgents(executor.Dispatch{AgentType: "codex", Policy: policy})
		var rf *executor.RefusalError
		if !errors.As(err, &rf) || rf.Reason != executor.RefusedInvalid {
			t.Fatalf("policy %q: err = %v, want a refusal as invalid", policy, err)
		}
	}
	spec, err := executor.AdapterAgents(executor.Dispatch{AgentType: "codex", Policy: "read-only"})
	if err != nil || spec.Mode != "read-only" {
		t.Fatalf("read-only: %+v, %v", spec, err)
	}
}

// A terminal-only adapter refuses a supervised dispatch instead of running
// something that has not been through the ACP matrix.
func TestAdapterAgentsRefusesATerminalOnlyAgent(t *testing.T) {
	_, err := executor.AdapterAgents(executor.Dispatch{AgentType: "opencode", Policy: "read-only"})
	var rf *executor.RefusalError
	if !errors.As(err, &rf) || rf.Reason != executor.RefusedUnknownAgent || !strings.Contains(err.Error(), "cannot run supervised") {
		t.Fatalf("opencode dispatch: err = %v, want cannot run supervised, as an unknown agent", err)
	}
	_, err = executor.AdapterAgents(executor.Dispatch{AgentType: "no-such-agent", Policy: "read-only"})
	if !errors.As(err, &rf) || rf.Reason != executor.RefusedUnknownAgent {
		t.Fatalf("unknown agent: err = %v, want a refusal as an unknown agent", err)
	}
}

// startFails is a containment whose Start fails with err.
type startFails struct {
	supervisor.Containment
	err error
}

func (s startFails) Start(supervisor.Spec) (*supervisor.Process, error) { return nil, s.err }

// A failed start is verified only if the containment says it checked:
// an error that says nothing about what is left is unverified.
func TestFailedStartIsVerifiedOnlyByTheContainment(t *testing.T) {
	h := newHarness(t, withContainment(startFails{Containment: supervisor.NewProcessGroup(supervisor.StopTimings{}), err: errors.New("no scope")}))
	_, rec := h.run("scenario:tool")
	if e := rec.End; e.Outcome != executor.OutcomeFailed || e.StopReason != executor.StopAgentFailed || e.Termination != executor.TerminationUnverified {
		t.Fatalf("end = %+v", e)
	}
}

// What the containment verified of a failed start is what the end says.
func TestFailedStartCarriesTheContainmentsVerification(t *testing.T) {
	for _, tc := range []struct {
		term supervisor.Termination
		want executor.Termination
	}{
		{supervisor.Termination{Verified: true}, executor.TerminationVerified},
		{supervisor.Termination{Leftover: []int{4242}}, executor.TerminationUnverified},
	} {
		se := &supervisor.StartError{Err: errors.New("no scope"), Termination: tc.term}
		h := newHarness(t, withContainment(startFails{Containment: supervisor.NewProcessGroup(supervisor.StopTimings{}), err: se}))
		_, rec := h.run("scenario:tool")
		if e := rec.End; e.StopReason != executor.StopAgentFailed || e.Termination != tc.want || !slices.Equal(e.LeftoverPIDs, tc.term.Leftover) {
			t.Fatalf("%+v: end = %+v", tc.term, e)
		}
	}
}
