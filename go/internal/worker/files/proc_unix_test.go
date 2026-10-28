//go:build unix

package files

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A child git started is killed with git when the budget runs out: git
// runs in its own process group, and the whole group is killed. The child
// here holds no pipe, so nothing else would end it.
func TestGitChildIsKilledWithItsProcessGroup(t *testing.T) {
	root, workspace := testTree(t)
	repo := filepath.Join(root, "repo")
	newRepo(t, repo, map[string]string{"a": "a\n"})
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	fake := filepath.Join(dir, "git")
	write(t, fake, []byte(fmt.Sprintf("#!/bin/sh\nsleep 30 </dev/null >/dev/null 2>&1 &\necho $! > %q\nsleep 30\n", pidFile)))
	if err := chmodX(fake); err != nil {
		t.Fatal(err)
	}
	s, p := newService(t, Config{Roots: roots(t, root, workspace), Git: fake, GitTimeout: time.Second})
	if l, _, ferr := ask(t, s, p, listMsg("req_1", repo)); ferr != nil || !l.GetGit().GetUnavailable() {
		t.Fatalf("git = %v, %v; want unavailable", l.GetGit(), ferr)
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	// The kill is sent by the time the listing is answered; give the child
	// a moment to be reaped.
	deadline := time.Now().Add(2 * time.Second)
	for alive(pid) {
		if time.Now().After(deadline) {
			t.Fatal("git's child outlived the budget")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// alive reports whether pid is a running process: a zombie, killed but not
// yet reaped, is not.
func alive(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return false
	}
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return true // no /proc: the signal check is all there is
	}
	// The state follows the command name, which is in parentheses.
	if i := bytes.LastIndexByte(stat, ')'); i >= 0 && i+2 < len(stat) {
		return stat[i+2] != 'Z'
	}
	return true
}
