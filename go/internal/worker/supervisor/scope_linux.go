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
	"syscall"
	"time"
)

// SystemdScope runs every execution in its own transient systemd user
// scope: one cgroup, so a stop reaches every descendant, including one that
// left its process group or session, and an empty cgroup verifies the stop
// (design §5). The scope carries RuntimeMaxSec, so the deadline holds even if
// the worker dies, and TimeoutStopSec, so a process ignoring SIGTERM is
// SIGKILLed that long after. A timer then empties the cgroup through
// cgroup.kill, for the processes systemd cannot signal: an agent running as
// another user (arm).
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
//
// If the agent is not seen in its scope, it may still have run, outside
// it, and started children before it was killed. So a failure after
// systemd-run started is stopped like any execution, by its unit and its
// tag, and verified before the StartError says so.
func (s *SystemdScope) Start(spec Spec) (*Process, error) {
	if spec.RuntimeMax <= 0 {
		return nil, nothingStarted(errors.New("a scope needs a runtime limit"))
	}
	unit := s.Unit(spec.ExecutionID)
	runEnv, unset := scopeEnv(spec.Env, os.Environ())
	var envProg string
	if len(unset) > 0 {
		var err error
		if envProg, err = findEnv(); err != nil {
			return nil, nothingStarted(fmt.Errorf("find env(1) to start the agent without the user bus: %w", err))
		}
	}
	args, err := scopeArgs(unit, spec, s.TimeoutStop, envProg, unset)
	if err != nil {
		return nil, nothingStarted(err)
	}
	cmd := exec.Command("systemd-run", args...)
	runSpec := spec
	runSpec.Env = runEnv
	p, err := startPiped(cmd, runSpec)
	if err != nil {
		return nil, nothingStarted(err)
	}
	fail := func(err error) (*Process, error) {
		_ = cmd.Process.Kill()
		_ = p.Stdin.Close()
		_ = p.Stdout.Close()
		<-p.exited
		ctx := context.Background()
		term := s.Stop(ctx, spec.ExecutionID, Handle{Kind: KindSystemdScope, Unit: unit})
		_ = systemctl(ctx, "stop", unit)
		s.disarm(ctx, spec.ExecutionID)
		return nil, &StartError{Err: fmt.Errorf("start scope %s: %w", unit, err), Termination: term}
	}
	cg, err := waitForCgroup(cmd.Process.Pid, unit, p.exited)
	if err != nil {
		return fail(err)
	}
	if err := s.arm(context.Background(), spec.ExecutionID, cg, spec.RuntimeMax+s.TimeoutStop); err != nil {
		return fail(err)
	}
	p.Handle = Handle{Kind: KindSystemdScope, PID: cmd.Process.Pid, Unit: unit, CGroup: cg}
	return p, nil
}

// KillUnit is the name, without its suffix, of the timer and service that
// kill an execution's scope after its backstop (arm).
func (s *SystemdScope) KillUnit(executionID string) string {
	return s.Prefix + executionID + "-kill"
}

// arm starts a transient user timer that writes the scope's cgroup.kill
// once systemd's own backstop has had its time: RuntimeMaxSec, then
// TimeoutStopSec. systemd stops a scope with kill(2), which reaches only
// the worker's own processes, so an agent running as the run user (D-049)
// would outlive it, and its children too. cgroup.kill reaches every process
// in the cgroup, whoever it runs as, and the worker's user may write it.
//
// A transient timer unloads itself once it has fired, and CollectMode
// unloads its service even if it failed, so a worker that never comes back
// leaves nothing behind. A cgroup
// already gone makes the write fail, harmlessly. Release disarms it sooner.
// The worker dying between the scope's start and this call leaves only
// systemd's backstop; a restarted worker still recovers the scope.
func (s *SystemdScope) arm(ctx context.Context, executionID, cg string, after time.Duration) error {
	path := filepath.Join(cgroupRoot, filepath.Clean("/"+cg), "cgroup.kill")
	cmd := exec.CommandContext(ctx, "systemd-run", "--user", "--quiet",
		"--unit="+s.KillUnit(executionID),
		"--description=backstop kill of supervised execution "+executionID,
		"--on-active="+seconds(after),
		"--timer-property=AccuracySec=100ms",
		"-p", "CollectMode=inactive-or-failed",
		"--", "/bin/sh", "-c", `echo 1 > "$1"`, "sh", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("arm the backstop's kill timer: %w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

// disarm stops an execution's kill timer, if it is still there.
func (s *SystemdScope) disarm(ctx context.Context, executionID string) {
	timer := s.KillUnit(executionID) + ".timer"
	if p := s.show(ctx, timer); p != nil && p["LoadState"] == "loaded" {
		_ = systemctl(ctx, "stop", timer)
	}
}

// scopeArgs returns systemd-run's arguments for one execution.
//
// systemd-run execs the command with its own environment, so the variables
// lent to it (unset, see scopeEnv) are unset again by env(1) at envProg,
// which execs the agent in turn: the agent keeps systemd-run's PID and
// starts with spec.Env (and systemd's INVOCATION_ID). env takes an operand
// with '=' as a variable, even after "--", so such a path is refused when
// env is used; with nothing to unset, env is not used.
func scopeArgs(unit string, spec Spec, timeoutStop time.Duration, envProg string, unset []string) ([]string, error) {
	args := []string{
		"--user", "--scope", "--quiet",
		"--unit=" + unit,
		"--description=supervised execution " + spec.ExecutionID,
		"-p", "RuntimeMaxSec=" + seconds(spec.RuntimeMax),
		"-p", "TimeoutStopSec=" + seconds(timeoutStop),
		"--",
	}
	if len(unset) > 0 {
		if envProg == "" {
			return nil, errors.New("no env(1) to unset the user bus with")
		}
		if strings.Contains(spec.Path, "=") {
			return nil, fmt.Errorf("agent path %q contains '='", spec.Path)
		}
		args = append(args, envProg)
		for _, k := range unset {
			args = append(args, "-u", k)
		}
		args = append(args, "--")
	}
	args = append(args, spec.Path)
	return append(args, spec.Args...), nil
}

// envPath is where env(1) is looked for first. The worker's PATH is only
// the fallback: it may start with a directory the agent can write to
// (~/.local/bin), and env runs holding the lent user bus.
var envPath = "/usr/bin/env"

// findEnv returns env(1)'s path: envPath if it is an executable file, else
// the first env on the worker's PATH.
func findEnv() (string, error) {
	if fi, err := os.Stat(envPath); err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 {
		return envPath, nil
	}
	return exec.LookPath("env")
}

// userBusEnv names the variables systemd-run needs to reach the user
// manager. sd-bus reads DBUS_SESSION_BUS_ADDRESS, or else
// $XDG_RUNTIME_DIR/bus, and gives up if neither is set.
var userBusEnv = []string{"DBUS_SESSION_BUS_ADDRESS", "XDG_RUNTIME_DIR"}

// scopeEnv returns the environment systemd-run starts with, and the
// variables to unset again before the agent runs. The agent's environment
// (agent) may lack the user bus on purpose (D-045), while systemd-run cannot
// create the scope without it. Each user-bus variable the agent lacks and
// the worker (worker) has is lent to systemd-run and listed in unset; one the
// agent's environment already has is left as it is.
func scopeEnv(agent, worker []string) (env, unset []string) {
	env = agent
	for _, k := range userBusEnv {
		if lookupEnv(agent, k) {
			continue
		}
		for _, kv := range worker {
			if strings.HasPrefix(kv, k+"=") {
				if len(unset) == 0 {
					env = slices.Clone(agent)
				}
				env = append(env, kv)
				unset = append(unset, k)
				break
			}
		}
	}
	return env, unset
}

// lookupEnv reports whether env sets k.
func lookupEnv(env []string, k string) bool {
	return slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, k+"=") })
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
			return "", errors.New("the agent exited before it was seen in its scope (the error of systemd-run, env(1) or the agent is in the agent's stderr)")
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

// Stop implements Containment: SIGTERM to every process of the execution,
// the grace period, SIGKILL, then nothing of it may be left.
//
// Nothing left means the scope's cgroup is empty and no process carries the
// execution's tag. The agent runs as the worker's user, who may move a
// process out of the scope into another cgroup it owns; the tag survives the
// move, so such a process is stopped and counted too. A process that both
// leaves the cgroup and drops its environment is not seen: the scope is
// containment, not a sandbox.
func (s *SystemdScope) Stop(ctx context.Context, executionID string, h Handle) Termination {
	if h.Kind == KindProcessGroup {
		return s.Fallback.Stop(ctx, executionID, h)
	}
	t := s.Timings.withDefaults()
	unit, cg := s.unitOf(executionID, h), h.CGroup
	if cg == "" {
		cg = s.show(ctx, unit)["ControlGroup"]
	}
	var notes []string
	if out := outside(cg, executionID); len(out) > 0 {
		notes = append(notes, fmt.Sprintf("processes %v had left the execution's cgroup", out))
	}
	gone := func() bool { return len(cgroupProcs(cg)) == 0 && len(tagged(executionID)) == 0 }
	if !gone() {
		notes = append(notes, kill(ctx, unit, cg, executionID, syscall.SIGTERM, "SIGTERM")...)
		waitFor(ctx, t.TermGrace, t.Poll, gone)
	}
	if !gone() {
		notes = append(notes, kill(ctx, unit, cg, executionID, syscall.SIGKILL, "SIGKILL")...)
		waitFor(ctx, t.KillWait, t.Poll, gone)
	}
	return verify(cg, executionID, notes)
}

// kill sends sig to the execution: through systemd to the whole scope, and
// directly to every tagged process, wherever it is. If systemd fails, the
// cgroup is signalled directly. It returns what failed, for the
// termination's detail.
func kill(ctx context.Context, unit, cg, executionID string, sig syscall.Signal, name string) []string {
	var notes []string
	if err := systemctlKill(ctx, unit, name); err != nil {
		notes = append(notes, err.Error())
		if err := signalCgroup(cg, sig); err != nil {
			notes = append(notes, err.Error())
		}
	}
	signalTagged(executionID, sig)
	return notes
}

// systemctlKill signals every process in unit's cgroup. systemd 252 renamed
// --kill-who to --kill-whom; older versions (Ubuntu 22.04 has 249) know only
// the first, and newer ones still accept it. A failure is retried once with
// the old spelling, rather than matching getopt's message, which is
// translated; a real failure fails the same way again.
func systemctlKill(ctx context.Context, unit, signal string) error {
	if err := systemctl(ctx, "kill", "--kill-whom=all", "--signal="+signal, unit); err == nil {
		return nil
	}
	return systemctl(ctx, "kill", "--kill-who=all", "--signal="+signal, unit)
}

// signalCgroup signals every process in cg without systemd. SIGKILL goes
// through cgroup.kill (Linux 5.14+), which reaches the whole subtree and
// cannot race a fork. Otherwise each listed process is signalled.
func signalCgroup(cg string, sig syscall.Signal) error {
	if cg == "" {
		return nil
	}
	if sig == syscall.SIGKILL {
		path := filepath.Join(cgroupRoot, filepath.Clean("/"+cg), "cgroup.kill")
		if err := os.WriteFile(path, []byte("1"), 0); err == nil {
			return nil
		}
	}
	var errs []error
	for _, pid := range cgroupProcs(cg) {
		if err := syscall.Kill(pid, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
			errs = append(errs, fmt.Errorf("signal %d: %w", pid, err))
		}
	}
	return errors.Join(errs...)
}

// outside lists the tagged processes that are not in cg.
func outside(cg, executionID string) []int {
	in := cgroupProcs(cg)
	var out []int
	for _, pid := range tagged(executionID) {
		if !slices.Contains(in, pid) {
			out = append(out, pid)
		}
	}
	return out
}

func (s *SystemdScope) unitOf(executionID string, h Handle) string {
	if h.Unit != "" {
		return h.Unit
	}
	return s.Unit(executionID)
}

// verify reports the stop as verified only if the cgroup holds no process
// and no process carries the execution's tag. An empty cg means the unit and
// its cgroup are gone: systemd removes a scope only once it is empty.
func verify(cg, executionID string, notes []string) Termination {
	left := slices.Concat(cgroupProcs(cg), tagged(executionID))
	slices.Sort(left)
	left = slices.Compact(left)
	if len(left) == 0 {
		return Termination{Verified: true, Detail: strings.Join(notes, "; ")}
	}
	notes = append(notes, fmt.Sprintf("processes of the execution are still alive (cgroup %s)", cg))
	return Termination{Verified: false, Leftover: left, Detail: strings.Join(notes, "; ")}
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

// Release implements Containment: it disarms the kill timer, and stops and
// resets the scope, so a failed one (the backstop's Result=timeout) is
// unloaded. Call it once the
// end report was acknowledged. It succeeds only once the unit is not
// loaded, or was reset.
func (s *SystemdScope) Release(ctx context.Context, executionID string, h *Handle) error {
	if h != nil && h.Kind == KindProcessGroup {
		return nil
	}
	s.disarm(ctx, executionID)
	unit := s.Unit(executionID)
	if h != nil && h.Unit != "" {
		unit = h.Unit
	}
	loaded := func() (bool, error) {
		p, err := s.showErr(ctx, unit)
		if err != nil {
			return false, fmt.Errorf("release %s: %w", unit, err)
		}
		return p["LoadState"] == "loaded", nil
	}
	if ok, err := loaded(); err != nil || !ok {
		return err
	}
	if err := systemctl(ctx, "stop", unit); err != nil {
		return fmt.Errorf("release: %w", err)
	}
	// A scope that ended failed stays loaded until it is reset.
	if ok, err := loaded(); err != nil || !ok {
		return err
	}
	if err := systemctl(ctx, "reset-failed", unit); err != nil {
		return fmt.Errorf("release: %w", err)
	}
	return nil
}

// State returns a unit's systemd properties, for tests and diagnostics.
func (s *SystemdScope) State(ctx context.Context, executionID string) map[string]string {
	return s.show(ctx, s.Unit(executionID))
}

func (s *SystemdScope) show(ctx context.Context, unit string) map[string]string {
	props, err := s.showErr(ctx, unit)
	if err != nil {
		return nil
	}
	return props
}

func (s *SystemdScope) showErr(ctx context.Context, unit string) (map[string]string, error) {
	out, err := exec.CommandContext(ctx, "systemctl", "--user", "show", unit,
		"-p", "LoadState", "-p", "ActiveState", "-p", "SubState", "-p", "Result", "-p", "ControlGroup").Output()
	if err != nil {
		return nil, fmt.Errorf("systemctl show %s: %w", unit, err)
	}
	props := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			props[k] = v
		}
	}
	return props, nil
}

func systemctl(ctx context.Context, args ...string) error {
	cmd := exec.CommandContext(ctx, "systemctl", append([]string{"--user"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), err, bytes.TrimSpace(out))
	}
	return nil
}
