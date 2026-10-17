//go:build linux

package proctree

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// A child in its own process group must appear in Tree(self) and be removed
// by KillAll, and Alive must track it by PID and start time.
func TestTreeAndKillAll(t *testing.T) {
	cmd := exec.Command("sleep", "300")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(waited) }()

	var child *Proc
	for _, p := range Tree(os.Getpid()) {
		if p.PID == cmd.Process.Pid {
			c := p
			child = &c
		}
	}
	if child == nil {
		t.Fatalf("child %d not in Tree(self)", cmd.Process.Pid)
	}
	if child.PGID != child.PID {
		t.Fatalf("child pgid=%d, want own group %d", child.PGID, child.PID)
	}
	if !Alive(*child) || !KillZero(child.PID) {
		t.Fatal("child should be alive")
	}
	stale := *child
	stale.StartTime++
	if Alive(stale) {
		t.Fatal("Alive must reject a different start time (recycled PID)")
	}
	if acts := KillAll([]Proc{*child}); len(acts) == 0 {
		t.Fatal("KillAll took no action")
	}
	<-waited
	if s := WaitGone([]Proc{*child}, 2*time.Second); len(s) != 0 {
		t.Fatalf("still alive: %v", s)
	}
}

func TestNeverSignalsOwnGroup(t *testing.T) {
	self := syscall.Getpgrp()
	if leadsForeignGroup(Proc{PID: self, PGID: self}, self) {
		t.Fatal("must not group-kill the caller's own process group")
	}
	if !leadsForeignGroup(Proc{PID: 42, PGID: 42}, self) {
		t.Fatal("a foreign group leader should be group-killed")
	}
	if leadsForeignGroup(Proc{PID: 43, PGID: 42}, self) {
		t.Fatal("a non-leader is killed by PID only")
	}
}
