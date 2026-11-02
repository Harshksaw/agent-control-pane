//go:build linux

package executor_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor/acptest"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor/supervisortest"
)

// These tests need a user systemd manager with lingering on; they skip
// cleanly elsewhere (supervisortest.Scopes).

func scopeTimings() supervisor.StopTimings {
	return supervisor.StopTimings{TermGrace: 500 * time.Millisecond, KillWait: 2 * time.Second}
}

// The spike's non-cooperative agent, with a child in its own session:
// session/cancel is ignored, so the scope is stopped and nothing is left.
// The agent is the worker's own user, though, which could have moved a
// process out of the scope (S3): the stop is reported unverified, with the
// reason (D-049). As the run user it is verified (runuser_linux_test.go).
func TestCancelStubbornAgentInItsScopeIsStoppedButNotVerified(t *testing.T) {
	scope := supervisortest.Scopes(t, 2*time.Second, scopeTimings())
	h := newHarness(t, withContainment(scope), withTimings(500*time.Millisecond, 0))
	pidfile := filepath.Join(t.TempDir(), "pids")
	d := h.dispatch("scenario:long-child ignore-cancel=1 setsid=1 pidfile=" + pidfile)
	supervisortest.KillTagged(t, d.ExecutionID)
	h.ex.Dispatch(d)
	var inherit, detached int
	waitFor(t, func() bool {
		var err error
		inherit, detached, err = acptest.ReadPIDFile(pidfile)
		return err == nil
	})
	rec, _ := h.ex.Record(d.ExecutionID)
	agent := rec.Process.PID

	start := time.Now()
	_ = h.ex.Cancel(d.ExecutionID)
	rec = h.wait(d.ExecutionID)
	e := rec.End
	if e.Termination != executor.TerminationUnverified || e.TerminationNote == "" || len(e.LeftoverPIDs) != 0 || e.Containment != supervisor.KindSystemdScope {
		t.Fatalf("end = %+v", e)
	}
	if e.Outcome != executor.OutcomeCancelled || e.StopReason != executor.StopCancelled {
		t.Fatalf("end = %+v", e)
	}
	for _, pid := range []int{agent, inherit, detached} {
		if supervisortest.Alive(pid) {
			t.Fatalf("pid %d survived the scope's stop", pid)
		}
	}
	// cancel grace 0.5 s + SIGTERM grace 0.5 s, then SIGKILL.
	if took := time.Since(start); took > 6*time.Second {
		t.Fatalf("stop took %s", took)
	}
}

// startChildWorker runs a worker process that dispatches d into scopes with
// prefix and waits to be killed. With a run user, it runs d as it, with the
// mock agent at agent.
func startChildWorker(t *testing.T, h *harness, scope *supervisor.SystemdScope, d executor.Dispatch, backstop time.Duration, ru *executor.RunUser, agent string) *exec.Cmd {
	t.Helper()
	c := childWorker{
		StateDir:      h.cfg.StateDir,
		WorkspaceRoot: h.cfg.WorkspaceRoot,
		Prefix:        scope.Prefix,
		TimeoutStop:   scope.TimeoutStop,
		BackstopGrace: backstop,
		Host:          h.cfg.Host,
		Dispatch:      d,
	}
	if ru != nil {
		c.RunsDir, c.Agent = ru.RunsDir, agent
	}
	cfg, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	self, _ := os.Executable()
	cmd := exec.Command(self)
	cmd.Env = append(os.Environ(), childWorkerEnv+"="+string(cfg))
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd
}

// killMidRun starts the stubborn agent under a child worker and SIGKILLs
// the worker once the agent's children run.
func killMidRun(t *testing.T, h *harness, scope *supervisor.SystemdScope, duration, backstop time.Duration) (executor.Dispatch, []int) {
	t.Helper()
	return killMidRunAs(t, h, scope, duration, backstop, nil, "")
}

// killMidRunAs is killMidRun, as the run user ru with the mock agent at
// agent if ru is set.
func killMidRunAs(t *testing.T, h *harness, scope *supervisor.SystemdScope, duration, backstop time.Duration, ru *executor.RunUser, agent string) (executor.Dispatch, []int) {
	t.Helper()
	d := h.dispatch("")
	pidfile := filepath.Join(t.TempDir(), "pids")
	if ru != nil {
		// Where the run user can write and the worker can read.
		d.Isolation = executor.IsolationRunUser
		pidfile = filepath.Join(ru.RunsDir, d.ExecutionID, "tmp", "pids")
	}
	d.Task = "scenario:long-child ignore-cancel=1 setsid=1 pidfile=" + pidfile
	d.Limits.Duration = duration
	supervisortest.KillTagged(t, d.ExecutionID)
	worker := startChildWorker(t, h, scope, d, backstop, ru, agent)
	var inherit, detached int
	waitFor(t, func() bool {
		var err error
		inherit, detached, err = acptest.ReadPIDFile(pidfile)
		return err == nil
	})
	if err := worker.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = worker.Wait()
	return d, []int{inherit, detached}
}

// SIGKILL the worker mid-run: the scope still ends at RuntimeMaxSec with
// nobody supervising it. The restarted worker records limit_reached /
// wall_clock, but cannot verify a same-user agent's end (S3), so it reports
// nothing (failure model F12) and releases the scope at once. As the run
// user the end is reported (runuser_linux_test.go).
func TestKilledWorkerScopeEndsAtTheBackstopAndIsRecordedSilently(t *testing.T) {
	scope := supervisortest.Scopes(t, 2*time.Second, scopeTimings())
	h := newHarness(t, withContainment(scope))
	// RuntimeMaxSec = 2 s + 1 s; TimeoutStopSec = 2 s.
	start := time.Now()
	d, children := killMidRun(t, h, scope, 2*time.Second, time.Second)

	limit := 3*time.Second + 2*time.Second + 3*time.Second
	waitForWithin(t, limit, func() bool { return scope.State(context.Background(), d.ExecutionID)["ActiveState"] == "failed" })
	if st := scope.State(context.Background(), d.ExecutionID); st["Result"] != "timeout" {
		t.Fatalf("scope = %v", st)
	}
	if took := time.Since(start); took < 3*time.Second {
		t.Fatalf("the scope ended after %s, before RuntimeMaxSec", took)
	}
	for _, pid := range children {
		if supervisortest.Alive(pid) {
			t.Fatalf("pid %d outlived the backstop", pid)
		}
	}

	h.restart()
	rec := h.wait(d.ExecutionID)
	e := rec.End
	if !rec.Silent || e.Outcome != executor.OutcomeLimitReached || e.StopReason != executor.StopWallClock ||
		e.Termination != executor.TerminationUnverified || e.TerminationNote == "" {
		t.Fatalf("record = %+v, end = %+v", rec, e)
	}
	if _, ends := h.sender.snapshot(); len(ends) != 0 {
		t.Fatalf("reported %+v", ends)
	}
	// A silent end is released at once: the failed scope is reset.
	waitFor(t, func() bool { return scope.State(context.Background(), d.ExecutionID)["LoadState"] == "not-found" })
}

// A worker restarted before the deadline finds the scope running and stops
// it. Its agent was the worker's own user: worker_restarted is recorded,
// unverified, and not reported (S3, F12).
func TestRestartedWorkerStopsTheOrphanedScope(t *testing.T) {
	scope := supervisortest.Scopes(t, 2*time.Second, scopeTimings())
	h := newHarness(t, withContainment(scope))
	d, children := killMidRun(t, h, scope, time.Minute, time.Minute)
	if st := scope.State(context.Background(), d.ExecutionID); st["ActiveState"] != "active" {
		t.Fatalf("scope = %v", st)
	}

	h.restart()
	rec := h.wait(d.ExecutionID)
	if e := rec.End; !rec.Silent || e.StopReason != executor.StopWorkerRestarted || e.Termination != executor.TerminationUnverified || e.TerminationNote == "" {
		t.Fatalf("record = %+v, end = %+v", rec, e)
	}
	if _, ends := h.sender.snapshot(); len(ends) != 0 {
		t.Fatalf("reported %+v", ends)
	}
	for _, pid := range children {
		if supervisortest.Alive(pid) {
			t.Fatalf("pid %d survived recovery", pid)
		}
	}
	// The restarted instance sends no event: it adds none of its own, and
	// the control plane would refuse the dead instance's from it. It hands
	// over only the recovery report.
	if sent, _ := h.sender.snapshot(); len(sent) != 0 {
		t.Fatalf("the restarted instance sent events: %v", kinds(sent))
	}
}

// A scope that is simply gone on an unchanged boot: nothing is reported.
func TestMissingScopeOnTheSameBootIsSilent(t *testing.T) {
	scope := supervisortest.Scopes(t, time.Second, scopeTimings())
	h := newHarness(t, withContainment(scope))
	d := h.staged("", h.cfg.Host, &supervisor.Handle{Kind: supervisor.KindSystemdScope, PID: 1 << 22, Unit: scope.Unit("exec_gone")})
	h.restart()
	rec := h.wait(d.ExecutionID)
	if !rec.Silent {
		t.Fatalf("record = %+v", rec)
	}
	time.Sleep(100 * time.Millisecond)
	if _, ends := h.sender.snapshot(); len(ends) != 0 {
		t.Fatalf("reported %+v", ends)
	}
}

// In a real scope the agent starts without the owner's session bus or
// ambient credentials, while systemd-run, which needs the bus to create the
// scope, still reached the user manager (D-045). The agent keeps
// systemd-run's PID, so the recorded PID's environment is the agent's own.
func TestAgentInItsScopeHasNoSessionBus(t *testing.T) {
	scope := supervisortest.Scopes(t, 2*time.Second, scopeTimings())
	for _, k := range []string{"DBUS_SESSION_BUS_ADDRESS", "XDG_RUNTIME_DIR"} {
		if os.Getenv(k) == "" {
			t.Skipf("skipping: the worker's environment has no %s to withhold", k)
		}
	}
	t.Setenv("SSH_AUTH_SOCK", "/should/not/leak")
	t.Setenv("GH_TOKEN", "/should/not/leak")
	h := newHarness(t, withContainment(scope))
	release := filepath.Join(t.TempDir(), "release")
	d := h.dispatch("scenario:wait file=" + release)
	supervisortest.KillTagged(t, d.ExecutionID)
	if r := h.ex.Dispatch(d); r.State != executor.StateAccepted {
		t.Fatal(r)
	}
	var rec executor.Record
	waitFor(t, func() bool {
		rec, _ = h.ex.Record(d.ExecutionID)
		return rec.State == executor.StateRunning && rec.Process != nil
	})
	if rec.Process.Kind != supervisor.KindSystemdScope {
		t.Fatalf("process = %+v", rec.Process)
	}
	env := readEnviron(t, rec.Process.PID)
	assertWithheld(t, env)
	if !slices.Contains(env, "RO_EXECUTION_ID="+d.ExecutionID) || !slices.Contains(env, acptest.AgentEnv+"=1") {
		t.Fatalf("env lacks the execution tag or the agent's own settings: %v", env)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	rec = h.wait(d.ExecutionID)
	if rec.End.Outcome != executor.OutcomeSucceeded || rec.End.Termination != executor.TerminationUnverified || rec.End.TerminationNote == "" {
		t.Fatalf("end = %+v", rec.End)
	}
}

func waitForWithin(t *testing.T, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("condition not met within %s", d)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
