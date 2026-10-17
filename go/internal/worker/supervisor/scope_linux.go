//go:build linux

package supervisor

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// SystemdScope runs every execution in its own transient systemd user
// scope: one cgroup, so a stop reaches every descendant, including one that
// left its process group or session, and an empty cgroup verifies the stop
// (design §5). The scope carries RuntimeMaxSec, so the deadline holds even if
// the worker dies, and TimeoutStopSec, so a process ignoring SIGTERM is
// SIGKILLed that long after.
//
// The user manager must outlive the worker's login sessions: Detect checks
// that lingering is on before managed runs are offered.
type SystemdScope struct {
	// Prefix starts every unit name: <Prefix><execution id>.scope.
	Prefix string
	// TimeoutStop is the scope's TimeoutStopSec: how long systemd waits
	// after SIGTERM before SIGKILL when the backstop stops it.
	TimeoutStop time.Duration
	// Timings bound the worker's own stops.
	Timings StopTimings
	// Fallback recovers executions recorded under the process-group
	// fallback.
	Fallback *ProcessGroup
}

// KindSystemdScope is the containment of SystemdScope.
const KindSystemdScope Kind = "systemd_scope"

// Defaults for SystemdScope.
const (
	DefaultUnitPrefix  = "ro-exec-"
	DefaultTimeoutStop = 5 * time.Second
	cgroupRoot         = "/sys/fs/cgroup"
	scopeStartTimeout  = 10 * time.Second
)

// NewSystemdScope returns scope containment with the given unit prefix
// (DefaultUnitPrefix if empty).
func NewSystemdScope(prefix string, timeoutStop time.Duration, t StopTimings) *SystemdScope {
	if prefix == "" {
		prefix = DefaultUnitPrefix
	}
	if timeoutStop <= 0 {
		timeoutStop = DefaultTimeoutStop
	}
	return &SystemdScope{Prefix: prefix, TimeoutStop: timeoutStop, Timings: t.withDefaults(), Fallback: NewProcessGroup(t)}
}

// Kind implements Containment.
func (*SystemdScope) Kind() Kind { return KindSystemdScope }

// Unit is the scope unit of an execution.
func (s *SystemdScope) Unit(executionID string) string {
	return s.Prefix + executionID + ".scope"
}

// Start implements Containment. systemd-run creates the scope with itself
// in it and then execs the agent, so the agent keeps systemd-run's PID and
// is inside the cgroup from its first instruction.
func (s *SystemdScope) Start(spec Spec) (*Process, error) {
	if spec.RuntimeMax <= 0 {
		return nil, errors.New("a scope needs a runtime limit")
	}
	unit := s.Unit(spec.ExecutionID)
	args := []string{
		"--user", "--scope", "--quiet",
		"--unit=" + unit,
		"--description=supervised execution " + spec.ExecutionID,
		"-p", "RuntimeMaxSec=" + seconds(spec.RuntimeMax),
		"-p", "TimeoutStopSec=" + seconds(s.TimeoutStop),
		"--", spec.Path,
	}
	cmd := exec.Command("systemd-run", append(args, spec.Args...)...)
	p, err := startPiped(cmd, spec)
	if err != nil {
		return nil, err
	}
	cg, err := waitForCgroup(cmd.Process.Pid, unit, p.exited)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = p.Stdin.Close()
		_ = p.Stdout.Close()
		<-p.exited
		_ = systemctl(context.Background(), "stop", unit)
		return nil, fmt.Errorf("start scope %s: %w", unit, err)
	}
	p.Handle = Handle{Kind: KindSystemdScope, PID: cmd.Process.Pid, Unit: unit, CGroup: cg}
	return p, nil
}

func seconds(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', 3, 64) + "s"
}

// waitForCgroup waits until pid is in the scope's cgroup and returns the
// cgroup's path.
func waitForCgroup(pid int, unit string, exited <-chan struct{}) (string, error) {
	deadline := time.Now().Add(scopeStartTimeout)
	for {
		if cg := cgroupOf(pid); strings.HasSuffix(cg, "/"+unit) {
			return cg, nil
		}
		select {
		case <-exited:
			return "", errors.New("systemd-run exited before the scope started (its error is in the agent's stderr)")
		case <-time.After(5 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			return "", errors.New("the agent did not appear in its scope")
		}
	}
}

// cgroupOf returns pid's cgroup v2 path, or "".
func cgroupOf(pid int) string {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cgroup")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		if p, ok := strings.CutPrefix(line, "0::"); ok {
			return p
		}
	}
	return ""
}

// Stop implements Containment: SIGTERM to every process in the scope, the
// grace period, SIGKILL, then the cgroup must be empty.
func (s *SystemdScope) Stop(ctx context.Context, executionID string, h Handle) Termination {
	if h.Kind == KindProcessGroup {
		return s.Fallback.Stop(ctx, executionID, h)
	}
	t := s.Timings.withDefaults()
	unit, cg := s.unitOf(executionID, h), h.CGroup
	if cg == "" {
		cg = s.show(ctx, unit)["ControlGroup"]
	}
	empty := func() bool { return len(cgroupProcs(cg)) == 0 }
	if !empty() {
		_ = systemctl(ctx, "kill", "--kill-whom=all", "--signal=SIGTERM", unit)
		waitFor(ctx, t.TermGrace, t.Poll, empty)
	}
	if !empty() {
		_ = systemctl(ctx, "kill", "--kill-whom=all", "--signal=SIGKILL", unit)
		waitFor(ctx, t.KillWait, t.Poll, empty)
	}
	return verify(cg)
}

func (s *SystemdScope) unitOf(executionID string, h Handle) string {
	if h.Unit != "" {
		return h.Unit
	}
	return s.Unit(executionID)
}

// verify reports the stop as verified only if the cgroup holds no process.
func verify(cg string) Termination {
	if cg == "" {
		// The unit is gone and so is its cgroup: systemd removes a scope
		// only once it is empty.
		return Termination{Verified: true}
	}
	left := cgroupProcs(cg)
	if len(left) == 0 {
		return Termination{Verified: true}
	}
	return Termination{Verified: false, Leftover: left, Detail: "processes are still in the execution's cgroup " + cg}
}

// cgroupProcs lists every process in cg and its descendants. A cgroup that
// no longer exists is empty.
func cgroupProcs(cg string) []int {
	if cg == "" {
		return nil
	}
	root := filepath.Join(cgroupRoot, filepath.Clean("/"+cg))
	var out []int
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(filepath.Join(path, "cgroup.procs"))
		if err != nil {
			return nil
		}
		sc := bufio.NewScanner(bytes.NewReader(b))
		for sc.Scan() {
			if pid, err := strconv.Atoi(strings.TrimSpace(sc.Text())); err == nil {
				out = append(out, pid)
			}
		}
		return nil
	})
	slices.Sort(out)
	return slices.Compact(out)
}

// Recover implements Containment. The scope is found by name, so this works
// even if the earlier worker died before recording the handle.
//   - Result=timeout: the backstop ended it at RuntimeMaxSec. systemd keeps
//     the failed scope loaded until it is reset (Release).
//   - Active: it is stopped like any other.
//   - Loaded but no longer running: it ended, and its cgroup is checked.
//   - Not loaded: nothing says how it ended; Found is false.
func (s *SystemdScope) Recover(ctx context.Context, executionID string, h *Handle) Recovered {
	if h != nil && h.Kind == KindProcessGroup {
		return s.Fallback.Recover(ctx, executionID, h)
	}
	hd := Handle{Kind: KindSystemdScope, Unit: s.Unit(executionID)}
	if h != nil {
		hd = *h
	}
	props := s.show(ctx, hd.Unit)
	if props == nil || props["LoadState"] != "loaded" {
		return Recovered{Found: false}
	}
	if hd.CGroup == "" {
		hd.CGroup = props["ControlGroup"]
	}
	if props["Result"] == "timeout" {
		return Recovered{Found: true, TimedOut: true, Termination: s.Stop(ctx, executionID, hd)}
	}
	return Recovered{Found: true, Termination: s.Stop(ctx, executionID, hd)}
}

// Release implements Containment: it resets the scope, so a failed one
// (the backstop's Result=timeout) is unloaded. Call it once the end report
// was acknowledged.
func (s *SystemdScope) Release(ctx context.Context, executionID string, h *Handle) {
	if h != nil && h.Kind == KindProcessGroup {
		return
	}
	unit := s.Unit(executionID)
	if h != nil && h.Unit != "" {
		unit = h.Unit
	}
	if p := s.show(ctx, unit); p == nil || p["LoadState"] != "loaded" {
		return
	}
	_ = systemctl(ctx, "stop", unit)
	_ = systemctl(ctx, "reset-failed", unit)
}

// State returns a unit's systemd properties, for tests and diagnostics.
func (s *SystemdScope) State(ctx context.Context, executionID string) map[string]string {
	return s.show(ctx, s.Unit(executionID))
}

func (s *SystemdScope) show(ctx context.Context, unit string) map[string]string {
	out, err := exec.CommandContext(ctx, "systemctl", "--user", "show", unit,
		"-p", "LoadState", "-p", "ActiveState", "-p", "SubState", "-p", "Result", "-p", "ControlGroup").Output()
	if err != nil {
		return nil
	}
	props := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			props[k] = v
		}
	}
	return props
}

func systemctl(ctx context.Context, args ...string) error {
	cmd := exec.CommandContext(ctx, "systemctl", append([]string{"--user"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), err, bytes.TrimSpace(out))
	}
	return nil
}
