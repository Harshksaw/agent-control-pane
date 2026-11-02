//go:build unix

package executor_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor/acptest"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git/gittest"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor"
)

// These tests run IsolationRunUser's whole path with a fake sudo that runs
// everything as the test's own user (fakeSudo): the clone, the environment,
// the fetch back and the clean-up. What the kernel keeps from the agent is
// tested with a real run user (runuser_linux_test.go).

func withRunUser(r *executor.RunUser) option { return func(h *harness) { h.cfg.RunUser = r } }

func (h *harness) runUserDispatch(task string) executor.Dispatch {
	d := h.dispatch(task)
	d.Isolation = executor.IsolationRunUser
	return d
}

// runAs dispatches d and waits for its end.
func (h *harness) runAs(d executor.Dispatch) executor.Record {
	h.t.Helper()
	if r := h.ex.Dispatch(d); r.State != executor.StateAccepted {
		h.t.Fatalf("dispatch: %+v", r)
	}
	return h.wait(d.ExecutionID)
}

// agentSaw reads the file the commit scenario wrote, from the run's branch
// as it came back into the source repository.
func agentSaw(t *testing.T, repo, branch, name string) []string {
	t.Helper()
	return strings.Split(gittest.Run(t, repo, "show", branch+":"+name), "\n")
}

func gone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s is still there (%v)", path, err)
	}
}

func TestRunUserWorksInACloneAndBringsItsBranchBack(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-test-secret")
	t.Setenv("LANG", "C.UTF-8")
	t.Setenv("GH_TOKEN", "gh-secret")         // withheld
	t.Setenv("SSH_AUTH_SOCK", "/tmp/agent.s") // withheld
	t.Setenv("MY_TOOLCHAIN", "/home/owner/x") // not on the allowlist
	ru, calls := fakeSudo(t)
	h := newHarness(t, withRunUser(ru))
	gittest.Run(t, h.repo, "branch", "other")
	base := gittest.Run(t, h.repo, "rev-parse", "main")

	d := h.runUserDispatch("scenario:commit file=work.txt")
	rec := h.runAs(d)
	e := rec.End
	run := filepath.Join(ru.RunsDir, d.ExecutionID)
	// The process-group fallback never verifies a stop; a scope does
	// (runuser_linux_test.go).
	if e.Outcome != executor.OutcomeSucceeded {
		t.Fatalf("end = %+v", e)
	}
	if e.Branch != git.BranchName(d.ExecutionID) || e.BaseCommit != base || e.Worktree != "" {
		t.Fatalf("end = %+v: want the branch at %s and no worktree", e, base)
	}
	if rec.RunDir != run {
		t.Fatalf("record's run folder = %q, want %q", rec.RunDir, run)
	}
	// The work is on the branch, the run's folder is gone, and the host
	// isolation's worktree was never made.
	if parent := gittest.Run(t, h.repo, "rev-parse", e.Branch+"^"); parent != base {
		t.Fatalf("the run's commit has parent %s, want %s", parent, base)
	}
	gone(t, run)
	gone(t, filepath.Join(h.cfg.WorkspaceRoot, d.ExecutionID))

	saw := agentSaw(t, h.repo, e.Branch, "work.txt")
	env := map[string]string{}
	for _, l := range saw {
		if kv, ok := strings.CutPrefix(l, "env "); ok {
			k, v, _ := strings.Cut(kv, "=")
			env[k] = v
		}
	}
	for k, want := range map[string]string{
		"HOME":               filepath.Join(run, "home"),
		"TMPDIR":             filepath.Join(run, "tmp"),
		"ACPTEST_CONFIG_DIR": filepath.Join(run, "agent-config"),
		"RO_EXECUTION_ID":    d.ExecutionID,
		"PATH":               os.Getenv("PATH"),
		"ANTHROPIC_API_KEY":  "sk-test-secret",
		"LANG":               "C.UTF-8",
		acptest.AgentEnv:     "1",
	} {
		if env[k] != want {
			t.Errorf("agent's %s = %q, want %q", k, env[k], want)
		}
	}
	for _, k := range []string{"GH_TOKEN", "SSH_AUTH_SOCK", "MY_TOOLCHAIN", "USER", "GOPATH"} {
		if v, ok := env[k]; ok {
			t.Errorf("agent has %s=%q", k, v)
		}
	}

	// No value of the worker's ever went on a command line, and every call
	// was as the run user.
	for _, c := range sudoCalls(t, calls) {
		line := strings.Join(c, " ")
		if strings.Contains(line, "sk-test-secret") || strings.Contains(line, "gh-secret") {
			t.Fatalf("a secret on sudo's command line: %q", c)
		}
		if !strings.HasPrefix(line, "-n -u ro-run -g ro-runs ") {
			t.Fatalf("sudo call %q", c)
		}
	}
}

// The agent's clone holds the run's branch alone: none of the source's other
// branches or tags, and no remote leading back.
func TestRunUserCloneHoldsOnlyTheRunsBranch(t *testing.T) {
	ru, _ := fakeSudo(t)
	h := newHarness(t, withRunUser(ru))
	// Work on another branch, and a tag on a commit of its own.
	gittest.Run(t, h.repo, "checkout", "-q", "-b", "secret-work")
	gittest.Run(t, h.repo, "commit", "-q", "--allow-empty", "-m", "secret")
	secret := gittest.Run(t, h.repo, "rev-parse", "HEAD")
	gittest.Run(t, h.repo, "tag", "v1")
	gittest.Run(t, h.repo, "checkout", "-q", "main")
	d := h.runUserDispatch("scenario:commit file=work.txt drop-branch=1")
	rec := h.runAs(d)
	// With its branch deleted the fetch back fails, and the clone is kept
	// for the owner: look inside.
	clone := filepath.Join(ru.RunsDir, d.ExecutionID, "repo")
	if rec.End.Worktree != clone {
		t.Fatalf("end = %+v, want the kept clone %s", rec.End, clone)
	}
	if refs := gittest.Run(t, clone, "for-each-ref", "--format=%(refname)"); refs != "" {
		t.Fatalf("the clone holds %q", refs)
	}
	if out, err := exec.Command("git", "-C", clone, "cat-file", "-e", secret).CombinedOutput(); err == nil {
		t.Fatalf("the clone holds the other branch's commit %s (%s)", secret, out)
	}
	if remotes := gittest.Run(t, clone, "remote"); remotes != "" {
		t.Fatalf("the clone has remotes %q", remotes)
	}
	if _, err := os.Stat(filepath.Join(clone, ".git", "objects")); err != nil {
		t.Fatal(err)
	}
	// The rest of the run's folder (the agent's home, temporary files and
	// config) is gone, and the branch is where the run started.
	for _, sub := range []string{"home", "tmp", "agent-config"} {
		gone(t, filepath.Join(ru.RunsDir, d.ExecutionID, sub))
	}
	if b := gittest.Run(t, h.repo, "rev-parse", rec.End.Branch); b != rec.End.BaseCommit {
		t.Fatalf("branch at %s, want the base %s", b, rec.End.BaseCommit)
	}
}

func TestRunUserIsRefusedWithoutTheRunUser(t *testing.T) {
	h := newHarness(t)
	d := h.runUserDispatch("scenario:reply")
	if r := h.ex.Dispatch(d); r.State != "" || !strings.Contains(r.Refused, "isolation unavailable") {
		t.Fatalf("reply = %+v", r)
	}
	d = h.dispatch("scenario:reply")
	d.Isolation = "container"
	if r := h.ex.Dispatch(d); r.State != "" || !strings.Contains(r.Refused, "unknown isolation") {
		t.Fatalf("reply = %+v", r)
	}
	if h.ex.RunUser() {
		t.Fatal("RunUser() without a run user")
	}
}

// An agent the run user cannot run fails before it starts, with the reason;
// the branch stays at the base, and the run's folder is removed.
func TestRunUserAgentItCannotRun(t *testing.T) {
	ru, _ := fakeSudo(t)
	h := newHarness(t, withRunUser(ru))
	notRunnable := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(notRunnable, []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.cfg.Agents = func(executor.Dispatch) (executor.AgentSpec, error) {
		return executor.AgentSpec{Path: notRunnable, Mode: "default"}, nil
	}
	h.restart()
	d := h.runUserDispatch("scenario:reply")
	e := h.runAs(d).End
	if e.StopReason != executor.StopAgentFailed || e.Termination != executor.TerminationVerified ||
		!strings.Contains(e.Error, "ro-run cannot run the agent's program "+notRunnable) {
		t.Fatalf("end = %+v", e)
	}
	if b := gittest.Run(t, h.repo, "rev-parse", e.Branch); b != e.BaseCommit {
		t.Fatalf("branch at %s, want the base %s", b, e.BaseCommit)
	}
	gone(t, filepath.Join(ru.RunsDir, d.ExecutionID))
}

// A folder already at the run's place is never used, nor removed.
func TestRunUserNeverUsesAFolderAlreadyThere(t *testing.T) {
	ru, _ := fakeSudo(t)
	h := newHarness(t, withRunUser(ru))
	d := h.runUserDispatch("scenario:reply")
	planted := filepath.Join(ru.RunsDir, d.ExecutionID)
	if err := os.MkdirAll(filepath.Join(planted, "repo"), 0o700); err != nil {
		t.Fatal(err)
	}
	rec := h.runAs(d)
	if rec.End.StopReason != executor.StopWorkspaceFailed || rec.RunDir != "" {
		t.Fatalf("end = %+v, run folder %q", rec.End, rec.RunDir)
	}
	if _, err := os.Stat(filepath.Join(planted, "repo")); err != nil {
		t.Fatalf("the folder already there was touched: %v", err)
	}
}

// A restarted worker collects a run an earlier process left, once its end is
// verified: here a reboot ended it.
func TestRunUserRunIsCollectedAfterARestart(t *testing.T) {
	ru, _ := fakeSudo(t)
	h := newHarness(t, withRunUser(ru))
	d := h.runUserDispatch("scenario:reply")
	branch := git.BranchName(d.ExecutionID)
	base := gittest.Run(t, h.repo, "rev-parse", "main")
	gittest.Run(t, h.repo, "branch", branch, base)
	run := filepath.Join(ru.RunsDir, d.ExecutionID)
	clone := filepath.Join(run, "repo")
	if err := os.MkdirAll(filepath.Join(run, "home"), 0o700); err != nil {
		t.Fatal(err)
	}
	gittest.Run(t, run, "clone", "-q", "--no-local", "--branch", branch, h.repo, clone)
	if err := os.WriteFile(filepath.Join(clone, "late.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Run(t, clone, "add", "late.txt")
	gittest.Run(t, clone, "commit", "-q", "-m", "late")
	head := gittest.Run(t, clone, "rev-parse", "HEAD")
	if err := executor.WriteRecord(h.cfg.StateDir, &executor.Record{
		Dispatch: d, State: executor.StateRunning, InstanceID: "instance-old",
		MachineID: h.cfg.Host.MachineID, BootID: "boot-0",
		Branch: branch, BaseCommit: base, RunDir: run,
	}); err != nil {
		t.Fatal(err)
	}
	h.restart()
	rec := h.wait(d.ExecutionID)
	if e := rec.End; e.Termination != executor.TerminationVerified || !e.Recovery || e.Worktree != "" {
		t.Fatalf("end = %+v", e)
	}
	if b := gittest.Run(t, h.repo, "rev-parse", branch); b != head {
		t.Fatalf("branch at %s, want the run's %s", b, head)
	}
	gone(t, run)
}

// The Started event names the isolation.
func TestRunUserStartedNamesTheIsolation(t *testing.T) {
	ru, _ := fakeSudo(t)
	h := newHarness(t, withRunUser(ru))
	h.runAs(h.runUserDispatch("scenario:reply chunks=1"))
	evs, _ := h.sender.snapshot()
	i := slices.IndexFunc(evs, func(e executor.Event) bool { return e.Kind == executor.KindStarted })
	if i < 0 || evs[i].Started.Isolation != "run_user" {
		t.Fatalf("events = %v", kinds(evs))
	}
	if !h.ex.RunUser() {
		t.Fatal("RunUser() = false with a run user")
	}
}

// The run user needs a scope per execution, and cgroup.kill to empty it:
// the worker cannot signal the run user's processes, so without them their
// stop could not be verified.
func TestProbeRunUserNeedsAScope(t *testing.T) {
	ru, _ := fakeSudo(t)
	for _, c := range []supervisor.Capability{
		{ManagedRuns: true, Containment: supervisor.KindProcessGroup, Reason: "no systemd"},
		{Reason: "enable lingering"},
		{ManagedRuns: true, VerifiedStops: true, Containment: supervisor.KindSystemdScope},
	} {
		if r, err := executor.ProbeRunUser(context.Background(), c, *ru); r != nil || err == nil {
			t.Fatalf("ProbeRunUser(%+v) = %v, %v", c, r, err)
		}
	}
}

// No real agent runs as the worker's own user (D-049, question 1): a host
// dispatch, said or left empty, is refused for any agent but the mock.
func TestHostIsolationIsOnlyForTheMockAgent(t *testing.T) {
	ru, _ := fakeSudo(t)
	h := newHarness(t, withRunUser(ru))
	for _, iso := range []executor.Isolation{"", executor.IsolationHost} {
		d := h.dispatch("scenario:reply")
		d.AgentType, d.Isolation = "claude-code", iso
		if r := h.ex.Dispatch(d); r.State != "" || !strings.Contains(r.Refused, "runs only as the run user") {
			t.Fatalf("isolation %q: reply = %+v", iso, r)
		}
	}
}
