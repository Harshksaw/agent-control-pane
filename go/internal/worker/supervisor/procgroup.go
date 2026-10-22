//go:build unix

package supervisor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sync"
	"syscall"
	"time"
)

// ProcessGroup is the labelled fallback containment: the agent leads its own
// process group, and a stop signals that group. A descendant that calls
// setsid or setpgid leaves the group and survives, so a stop is never
// reported as verified. On Linux the leftovers are found by their
// execution tag.
type ProcessGroup struct {
	Timings StopTimings

	mu sync.Mutex
	// ours holds the groups this process started whose leader has not been
	// reaped yet: while the leader exists its PID, and so the PGID, cannot
	// be reused, and the group can be signalled without a tag check.
	ours map[int]bool
}

// NewProcessGroup returns the fallback containment.
func NewProcessGroup(t StopTimings) *ProcessGroup {
	return &ProcessGroup{Timings: t.withDefaults(), ours: map[int]bool{}}
}

// Kind implements Containment.
func (*ProcessGroup) Kind() Kind { return KindProcessGroup }

// Start implements Containment.
func (g *ProcessGroup) Start(spec Spec) (*Process, error) {
	cmd := exec.Command(spec.Path, spec.Args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	p, err := startPiped(cmd, spec)
	if err != nil {
		// The process was never started, or its exec failed and it was
		// reaped: nothing of the execution exists.
		return nil, nothingStarted(err)
	}
	p.Handle = Handle{Kind: KindProcessGroup, PID: cmd.Process.Pid, PGID: cmd.Process.Pid}
	g.mu.Lock()
	g.ours[p.Handle.PGID] = true
	g.mu.Unlock()
	go func() {
		<-p.exited
		g.mu.Lock()
		delete(g.ours, p.Handle.PGID)
		g.mu.Unlock()
	}()
	return p, nil
}

// startPiped starts cmd with protocol pipes the caller owns. The pipes are
// plain os.Pipe pairs rather than cmd.StdinPipe/StdoutPipe, so reaping the
// process never closes the read end while protocol bytes are still unread.
func startPiped(cmd *exec.Cmd, spec Spec) (*Process, error) {
	cmd.Dir = spec.Dir
	cmd.Env = TagEnv(spec.Env, spec.ExecutionID)
	cmd.Stderr = spec.Stderr
	// A descendant that keeps stderr open must not hold up reaping.
	cmd.WaitDelay = time.Second
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, err
	}
	cmd.Stdin, cmd.Stdout = inR, outW
	if err := cmd.Start(); err != nil {
		inR.Close()
		inW.Close()
		outR.Close()
		outW.Close()
		return nil, fmt.Errorf("start %s: %w", spec.Path, err)
	}
	inR.Close()
	outW.Close()
	p := &Process{Stdin: inW, Stdout: outR, exited: make(chan struct{})}
	go func() {
		p.err = cmd.Wait()
		close(p.exited)
	}()
	return p, nil
}

func (g *ProcessGroup) isOurs(pgid int) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.ours[pgid]
}

// Stop implements Containment. The result is never verified.
func (g *ProcessGroup) Stop(ctx context.Context, executionID string, h Handle) Termination {
	t := g.Timings.withDefaults()
	g.signal(executionID, h.PGID, syscall.SIGTERM)
	waitFor(ctx, t.TermGrace, t.Poll, func() bool { return groupEmpty(h.PGID) })
	g.signal(executionID, h.PGID, syscall.SIGKILL)
	waitFor(ctx, t.KillWait, t.Poll, func() bool { return groupEmpty(h.PGID) })
	return g.unverified(executionID, h.PGID)
}

// Recover implements Containment. Only processes carrying the execution's
// tag are signalled. Without a verified containment the result is never
// verified, so a restarted worker may not report it (failure model F12).
func (g *ProcessGroup) Recover(ctx context.Context, executionID string, h *Handle) Recovered {
	pgid := 0
	if h != nil {
		pgid = h.PGID
	}
	if len(tagged(executionID)) == 0 {
		return Recovered{Found: false, Termination: g.unverified(executionID, pgid)}
	}
	t := g.Timings.withDefaults()
	signalTagged(executionID, syscall.SIGTERM)
	waitFor(ctx, t.TermGrace, t.Poll, func() bool { return len(tagged(executionID)) == 0 })
	signalTagged(executionID, syscall.SIGKILL)
	waitFor(ctx, t.KillWait, t.Poll, func() bool { return len(tagged(executionID)) == 0 })
	return Recovered{Found: true, Termination: g.unverified(executionID, pgid)}
}

// Release implements Containment. A process group leaves nothing behind.
func (*ProcessGroup) Release(context.Context, string, *Handle) error { return nil }

func (g *ProcessGroup) unverified(executionID string, pgid int) Termination {
	left := tagged(executionID)
	for _, pid := range groupMembers(pgid) {
		if !slices.Contains(left, pid) {
			left = append(left, pid)
		}
	}
	slices.Sort(left)
	return Termination{
		Verified: false,
		Leftover: left,
		Detail:   "process-group fallback: a process that left the group can survive, so the stop is not verified",
	}
}

// signal sends sig to the execution's process group. A group this process
// started is signalled as a whole. Any other group is signalled as a whole
// only if every member carries the execution's tag; otherwise only the
// tagged members are, so a reused PGID is never killed.
func (g *ProcessGroup) signal(executionID string, pgid int, sig syscall.Signal) {
	if pgid <= 1 {
		return
	}
	if g.isOurs(pgid) {
		_ = syscall.Kill(-pgid, sig)
		return
	}
	members := groupMembers(pgid)
	if len(members) == 0 {
		return
	}
	all := true
	for _, pid := range members {
		if !hasTag(pid, executionID) {
			all = false
			break
		}
	}
	if all {
		_ = syscall.Kill(-pgid, sig)
		return
	}
	for _, pid := range members {
		if hasTag(pid, executionID) {
			_ = syscall.Kill(pid, sig)
		}
	}
}

func signalTagged(executionID string, sig syscall.Signal) {
	for _, pid := range tagged(executionID) {
		_ = syscall.Kill(pid, sig)
	}
}

// groupEmpty reports whether no process is left in group pgid.
func groupEmpty(pgid int) bool {
	if pgid <= 1 {
		return true
	}
	if procfs() {
		return len(groupMembers(pgid)) == 0
	}
	return errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH)
}
