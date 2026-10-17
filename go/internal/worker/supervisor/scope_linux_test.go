//go:build linux

package supervisor_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor/supervisortest"
)

func startShell(t *testing.T, s *supervisor.SystemdScope, id, script string, runtimeMax time.Duration) *supervisor.Process {
	t.Helper()
	p, err := s.Start(supervisor.Spec{
		ExecutionID: id,
		Path:        "/bin/sh",
		Args:        []string{"-c", script},
		Env:         os.Environ(),
		RuntimeMax:  runtimeMax,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Stdin.Close(); _ = p.Stdout.Close() })
	return p
}

func waitTagged(t *testing.T, id string, n int) []int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if pids := supervisor.Tagged(id); len(pids) >= n {
			return pids
		}
		if time.Now().After(deadline) {
			t.Fatalf("tagged processes: %v, want %d", supervisor.Tagged(id), n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A scope stop reaches a child that left its session and one that ignores
// SIGTERM, and the empty cgroup verifies it.
func TestScopeStopKillsEverythingAndVerifies(t *testing.T) {
	s := supervisortest.Scopes(t, 2*time.Second, supervisor.StopTimings{TermGrace: 500 * time.Millisecond, KillWait: 2 * time.Second})
	id := ids.New(ids.Execution)
	supervisortest.KillTagged(t, id)
	p := startShell(t, s, id, "setsid sleep 300 & trap '' TERM; sleep 300 & wait", time.Minute)
	if p.Handle.Kind != supervisor.KindSystemdScope || p.Handle.Unit != s.Unit(id) || !strings.HasSuffix(p.Handle.CGroup, "/"+s.Unit(id)) {
		t.Fatalf("handle = %+v", p.Handle)
	}
	pids := waitTagged(t, id, 3)

	term := s.Stop(context.Background(), id, p.Handle)
	if !term.Verified || len(term.Leftover) != 0 {
		t.Fatalf("termination = %+v", term)
	}
	for _, pid := range pids {
		if supervisortest.Alive(pid) {
			t.Fatalf("pid %d survived a verified stop", pid)
		}
	}
}

// The agent's user owns its cgroups, so a process can move itself out of the
// scope. Its tag survives the move: the stop finds it, kills it, and says so,
// rather than verifying an empty cgroup while the process runs on.
func TestScopeStopFindsAProcessThatLeftTheCgroup(t *testing.T) {
	s := supervisortest.Scopes(t, 2*time.Second, supervisor.StopTimings{TermGrace: 500 * time.Millisecond, KillWait: 2 * time.Second})
	id := ids.New(ids.Execution)
	supervisortest.KillTagged(t, id)
	p := startShell(t, s, id, "sleep 300 & sleep 300 & wait", time.Minute)
	pids := waitTagged(t, id, 3)

	escaped := 0
	for _, pid := range pids {
		if comm(pid) == "sleep" {
			escaped = pid
			break
		}
	}
	leaf := filepath.Join("/sys/fs/cgroup", filepath.Dir(p.Handle.CGroup), "acptest-escape-"+id)
	if err := os.Mkdir(leaf, 0o755); err != nil {
		t.Skipf("skipping: cannot create a sibling cgroup to escape into: %v", err)
	}
	t.Cleanup(func() {
		for _, pid := range supervisor.Tagged(id) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		for i := 0; i < 100 && os.Remove(leaf) != nil; i++ {
			time.Sleep(20 * time.Millisecond)
		}
	})
	if err := os.WriteFile(filepath.Join(leaf, "cgroup.procs"), []byte(strconv.Itoa(escaped)), 0); err != nil {
		t.Skipf("skipping: cannot move a process out of its scope here: %v", err)
	}

	term := s.Stop(context.Background(), id, p.Handle)
	if !term.Verified || len(term.Leftover) != 0 || !strings.Contains(term.Detail, "had left the execution's cgroup") {
		t.Fatalf("termination = %+v", term)
	}
	for _, pid := range pids {
		if supervisortest.Alive(pid) {
			t.Fatalf("pid %d survived a verified stop", pid)
		}
	}
}

// When systemd cannot kill the scope, the stop signals the cgroup itself,
// which also reaches a process that dropped the execution's tag.
func TestScopeStopWithoutSystemdSignalsTheCgroup(t *testing.T) {
	s := supervisortest.Scopes(t, 2*time.Second, supervisor.StopTimings{TermGrace: 500 * time.Millisecond, KillWait: 2 * time.Second})
	id := ids.New(ids.Execution)
	supervisortest.KillTagged(t, id)
	p := startShell(t, s, id, "env -u "+supervisor.EnvExecutionID+" sleep 300 & wait", time.Minute)
	waitTagged(t, id, 1)
	var untagged []int
	deadline := time.Now().Add(5 * time.Second)
	for len(untagged) == 0 && time.Now().Before(deadline) {
		for _, pid := range procsOf(t, p.Handle.CGroup) {
			if !slices.Contains(supervisor.Tagged(id), pid) {
				untagged = append(untagged, pid)
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(untagged) == 0 {
		t.Fatal("no untagged process appeared in the scope")
	}
	t.Cleanup(func() {
		for _, pid := range untagged {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})

	h := p.Handle
	h.Unit = "acptest-no-such-unit-" + id + ".scope" // systemctl kill fails
	term := s.Stop(context.Background(), id, h)
	if !term.Verified || !strings.Contains(term.Detail, "systemctl kill") {
		t.Fatalf("termination = %+v", term)
	}
	for _, pid := range untagged {
		if supervisortest.Alive(pid) {
			t.Fatalf("untagged pid %d survived a verified stop", pid)
		}
	}
}

func comm(pid int) string {
	b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	return strings.TrimSpace(string(b))
}

func procsOf(t *testing.T, cg string) []int {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", cg, "cgroup.procs"))
	if err != nil {
		return nil
	}
	var out []int
	for _, f := range strings.Fields(string(b)) {
		if pid, err := strconv.Atoi(f); err == nil {
			out = append(out, pid)
		}
	}
	return out
}

// The backstop needs no worker: at RuntimeMaxSec systemd stops the scope,
// SIGKILLs what ignores SIGTERM after TimeoutStopSec, and keeps the failed
// scope with Result=timeout until it is released.
func TestScopeBackstopEndsATermIgnoringProcess(t *testing.T) {
	const runtimeMax, timeoutStop = 2 * time.Second, 2 * time.Second
	s := supervisortest.Scopes(t, timeoutStop, supervisor.StopTimings{TermGrace: 500 * time.Millisecond})
	id := ids.New(ids.Execution)
	supervisortest.KillTagged(t, id)
	start := time.Now()
	p := startShell(t, s, id, "trap '' TERM; sleep 300 & wait", runtimeMax)
	pids := waitTagged(t, id, 2)

	cg := filepath.Join("/sys/fs/cgroup", p.Handle.CGroup)
	limit := runtimeMax + timeoutStop + 1500*time.Millisecond
	for {
		if _, err := os.Stat(cg); os.IsNotExist(err) {
			break
		}
		if time.Since(start) > limit {
			t.Fatalf("cgroup %s still there after %s", cg, time.Since(start))
		}
		time.Sleep(20 * time.Millisecond)
	}
	if took := time.Since(start); took < runtimeMax {
		t.Fatalf("the scope ended after %s, before its RuntimeMaxSec", took)
	}
	for _, pid := range pids {
		if supervisortest.Alive(pid) {
			t.Fatalf("pid %d survived the backstop", pid)
		}
	}
	if st := s.State(context.Background(), id); st["Result"] != "timeout" || st["ActiveState"] != "failed" {
		t.Fatalf("scope state = %v", st)
	}

	// A restarted worker reads it as the backstop's end, verified.
	got := s.Recover(context.Background(), id, nil)
	if !got.Found || !got.TimedOut || !got.Termination.Verified {
		t.Fatalf("recover = %+v", got)
	}
	s.Release(context.Background(), id, nil)
	if st := s.State(context.Background(), id); st["LoadState"] != "not-found" {
		t.Fatalf("scope still loaded after release: %v", st)
	}
}

// A scope that is gone on an unchanged boot says nothing about the end.
func TestScopeRecoverOfAMissingScope(t *testing.T) {
	s := supervisortest.Scopes(t, time.Second, supervisor.StopTimings{})
	if got := s.Recover(context.Background(), ids.New(ids.Execution), nil); got.Found || got.Termination.Verified {
		t.Fatalf("recover = %+v", got)
	}
}

func TestForHostOnThisHost(t *testing.T) {
	s := supervisortest.Scopes(t, time.Second, supervisor.StopTimings{})
	c, capab := supervisor.ForHost(context.Background(), supervisor.HostProbe{}, s, supervisor.StopTimings{})
	if c == nil || !capab.ManagedRuns || !capab.VerifiedStops || !capab.UserSystemd || !capab.Lingering {
		t.Fatalf("capability = %+v", capab)
	}
}

// fakeTool writes an executable script that prints out.
func fakeTool(t *testing.T, out string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "tool")
	if err := os.WriteFile(p, []byte("#!/bin/sh\necho "+out+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestForHostRefusesAndFallsBack(t *testing.T) {
	ctx := context.Background()
	booted := func() bool { return true }

	// systemd host, no user manager: refused, never a silent fallback.
	c, capab := supervisor.ForHost(ctx, supervisor.HostProbe{Systemctl: "/nonexistent/systemctl", Booted: booted}, nil, supervisor.StopTimings{})
	if c != nil || capab.ManagedRuns || !strings.Contains(capab.Reason, "isolation unavailable") {
		t.Fatalf("no user manager: %v %+v", c, capab)
	}
	// User manager, lingering off: refused, and the reason says what to do.
	c, capab = supervisor.ForHost(ctx, supervisor.HostProbe{Systemctl: fakeTool(t, "255"), Loginctl: fakeTool(t, "no"), Booted: booted}, nil, supervisor.StopTimings{})
	if c != nil || capab.ManagedRuns || !capab.UserSystemd || capab.Lingering || !strings.Contains(capab.Reason, "enable lingering") {
		t.Fatalf("lingering off: %v %+v", c, capab)
	}
	// No systemd at all: the labelled fallback, with unverified stops.
	c, capab = supervisor.ForHost(ctx, supervisor.HostProbe{Booted: func() bool { return false }}, nil, supervisor.StopTimings{})
	if c == nil || c.Kind() != supervisor.KindProcessGroup || !capab.ManagedRuns || capab.VerifiedStops {
		t.Fatalf("no systemd: %v %+v", c, capab)
	}
}
