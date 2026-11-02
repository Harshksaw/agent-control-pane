//go:build linux

package executor_test

import (
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor/acptest"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git/gittest"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor/supervisortest"
)

// These tests need the machine's real run user, set up by
// `sudo ro-worker setup-run-user --worker-user <the test's user>`, and a
// user systemd manager with lingering on. Set RO_TEST_RUNS_DIR to the runs
// root; without it they skip. They check what the kernel keeps from an
// agent running as ro-run (credential boundary spec §5.4), and that its
// stop is verified where a same-user agent's is not (S3, S4).

// realRunUser returns the machine's run user, its scope containment, and
// the mock agent copied where the run user can run it.
func realRunUser(t *testing.T) (*executor.RunUser, *supervisor.SystemdScope, string) {
	t.Helper()
	runs := os.Getenv("RO_TEST_RUNS_DIR")
	if runs == "" {
		t.Skip("set RO_TEST_RUNS_DIR to a runs root made by `ro-worker setup-run-user` to test the real run user")
	}
	scope := supervisortest.Scopes(t, 2*time.Second, scopeTimings())
	ru, err := executor.ProbeRunUser(context.Background(),
		supervisor.Capability{ManagedRuns: true, VerifiedStops: true, CgroupKill: true, Containment: supervisor.KindSystemdScope},
		executor.RunUser{RunsDir: runs})
	if err != nil {
		t.Fatalf("the run user's self-check: %v", err)
	}
	// The test binary sits in the worker's temporary folders, which the
	// run user cannot enter.
	bin, err := os.MkdirTemp(runs, "test-bin-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(bin) })
	// setgid kept, so the copy is the run group's too.
	if err := os.Chmod(bin, fs.ModeSetgid|0o750); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	agent := filepath.Join(bin, "agent")
	copyFile(t, self, agent, 0o750)
	return ru, scope, agent
}

func copyFile(t *testing.T, from, to string, mode os.FileMode) {
	t.Helper()
	in, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(to, mode); err != nil {
		t.Fatal(err)
	}
}

func realHarness(t *testing.T) (*harness, *executor.RunUser) {
	t.Helper()
	h, ru, _, _ := realHarnessWith(t)
	return h, ru
}

// realHarnessWith is realHarness, with its scope and the agent's path.
func realHarnessWith(t *testing.T) (*harness, *executor.RunUser, *supervisor.SystemdScope, string) {
	t.Helper()
	ru, scope, agent := realRunUser(t)
	h := newHarness(t, withRunUser(ru), withContainment(scope), withTimings(500*time.Millisecond, 0))
	h.cfg.Agents = mockAgents(agent, nil)
	h.restart()
	return h, ru, scope, agent
}

// cgroupOf returns pid's cgroup v2 path.
func cgroupOf(t *testing.T, pid int) string {
	t.Helper()
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cgroup")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if p, ok := strings.CutPrefix(line, "0::"); ok {
			return p
		}
	}
	t.Fatal("no cgroup v2 path")
	return ""
}

func TestRealRunUserKeepsTheWorkerOut(t *testing.T) {
	h, _ := realHarness(t)
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("the worker's\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	environ := "/proc/" + strconv.Itoa(os.Getpid()) + "/environ"
	// The worker's own cgroup: a same-user agent could move itself here
	// and outlive its scope's stop (S3).
	escape := filepath.Join("/sys/fs/cgroup", cgroupOf(t, os.Getpid()), "cgroup.procs")
	d := h.runUserDispatch("scenario:commit file=saw.txt probe=" + secret + "," + environ + " escape=" + escape)
	e := h.runAs(d).End
	if e.Outcome != executor.OutcomeSucceeded || e.Termination != executor.TerminationVerified || e.Containment != supervisor.KindSystemdScope {
		t.Fatalf("end = %+v", e)
	}
	saw := agentSaw(t, h.repo, e.Branch, "saw.txt")
	if saw[0] == "uid "+strconv.Itoa(os.Getuid()) {
		t.Fatalf("the agent ran as the worker's user: %q", saw[0])
	}
	for _, want := range []string{
		"read " + secret + " denied",
		"read " + environ + " denied",
		"escape " + escape + " denied",
	} {
		if !slices.Contains(saw, want) {
			t.Errorf("the agent saw %q, want %q", saw, want)
		}
	}
	for _, l := range saw {
		if strings.HasPrefix(l, "env RO_") && !strings.HasPrefix(l, "env RO_EXECUTION_ID=") {
			t.Errorf("the agent has %q", l)
		}
	}
	gone(t, filepath.Join(h.cfg.RunUser.RunsDir, d.ExecutionID))
}

// The non-cooperative agent with a child in its own session, as the run
// user: the scope's stop reaches both, though the worker cannot signal
// them itself, and is verified.
func TestRealRunUserStopIsVerified(t *testing.T) {
	h, ru := realHarness(t)
	d := h.runUserDispatch("")
	pidfile := filepath.Join(ru.RunsDir, d.ExecutionID, "tmp", "pids")
	d.Task = "scenario:long-child ignore-cancel=1 setsid=1 pidfile=" + pidfile
	h.ex.Dispatch(d)
	var inherit, detached int
	waitFor(t, func() bool {
		var err error
		inherit, detached, err = acptest.ReadPIDFile(pidfile)
		return err == nil
	})
	rec, _ := h.ex.Record(d.ExecutionID)
	agent := rec.Process.PID
	_ = h.ex.Cancel(d.ExecutionID)
	e := h.wait(d.ExecutionID).End
	if e.Termination != executor.TerminationVerified || len(e.LeftoverPIDs) != 0 || e.Outcome != executor.OutcomeCancelled {
		t.Fatalf("end = %+v", e)
	}
	for _, pid := range []int{agent, inherit, detached} {
		if supervisortest.Alive(pid) {
			t.Fatalf("pid %d survived a verified stop", pid)
		}
	}
	gone(t, filepath.Join(ru.RunsDir, d.ExecutionID))
	if b := gittest.Run(t, h.repo, "rev-parse", e.Branch); b != e.BaseCommit {
		t.Fatalf("branch at %s, want the base %s", b, e.BaseCommit)
	}
}

// A worker SIGKILLed mid-run, restarted before the deadline: it stops the
// run user's agent and reports worker_restarted, verified, since the agent
// could not leave its scope (S4); and it collects the run.
func TestRealRunUserRestartedWorkerReportsAVerifiedEnd(t *testing.T) {
	h, ru, scope, agent := realHarnessWith(t)
	d, children := killMidRunAs(t, h, scope, time.Minute, time.Minute, ru, agent)
	h.restart()
	e := h.sender.waitEnds(t, 1)[0]
	if !e.Recovery || e.StopReason != executor.StopWorkerRestarted || e.Termination != executor.TerminationVerified || e.TerminationNote != "" {
		t.Fatalf("recovery end = %+v", e)
	}
	for _, pid := range children {
		if supervisortest.Alive(pid) {
			t.Fatalf("pid %d survived recovery", pid)
		}
	}
	gone(t, filepath.Join(ru.RunsDir, d.ExecutionID))
}

// With nobody supervising, the scope ends at RuntimeMaxSec. systemd cannot
// signal the run user's processes, so the kill timer empties the cgroup
// after TimeoutStopSec; the restarted worker reports limit_reached /
// wall_clock, verified, and resets the scope once the report is
// acknowledged.
func TestRealRunUserBackstopEndIsReported(t *testing.T) {
	h, ru, scope, agent := realHarnessWith(t)
	// RuntimeMaxSec = 2 s + 1 s; TimeoutStopSec = 2 s.
	d, children := killMidRunAs(t, h, scope, 2*time.Second, time.Second, ru, agent)
	waitForWithin(t, 10*time.Second, func() bool {
		return scope.State(context.Background(), d.ExecutionID)["ActiveState"] == "failed" &&
			!slices.ContainsFunc(children, supervisortest.Alive)
	})
	h.restart()
	e := h.sender.waitEnds(t, 1)[0]
	if !e.Recovery || e.Outcome != executor.OutcomeLimitReached || e.StopReason != executor.StopWallClock || e.Termination != executor.TerminationVerified {
		t.Fatalf("recovery end = %+v", e)
	}
	if err := h.ex.Ack(d.ExecutionID, e.LastSeq); err != nil {
		t.Fatal(err)
	}
	if err := h.ex.EndAcked(d.ExecutionID); err != nil {
		t.Fatal(err)
	}
	if st := scope.State(context.Background(), d.ExecutionID); st["LoadState"] != "not-found" {
		t.Fatalf("scope not reset after the ack: %v", st)
	}
	gone(t, filepath.Join(ru.RunsDir, d.ExecutionID))
}
