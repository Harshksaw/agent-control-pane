//go:build linux

package supervisor_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor"
)

// killTagged removes anything a test left behind, by tag.
func killTagged(t *testing.T, id string) {
	t.Cleanup(func() {
		for _, pid := range supervisor.Tagged(id) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
}

func TestTagEnvReplacesAnInheritedTag(t *testing.T) {
	env := supervisor.TagEnv([]string{"A=1", "RO_EXECUTION_ID=exec_old"}, "exec_new")
	if !slices.Equal(env, []string{"A=1", "RO_EXECUTION_ID=exec_new"}) {
		t.Fatalf("env = %v", env)
	}
}

// The fallback kills the group, but a child that left it with setsid
// survives: the stop is unverified and names the survivor.
func TestProcessGroupStopReportsAnEscapedChild(t *testing.T) {
	id := ids.New(ids.Execution)
	killTagged(t, id)
	g := supervisor.NewProcessGroup(supervisor.StopTimings{TermGrace: 500 * time.Millisecond, KillWait: 500 * time.Millisecond})
	p, err := g.Start(supervisor.Spec{
		ExecutionID: id,
		Path:        "/bin/sh",
		Args:        []string{"-c", "setsid sleep 300 & trap '' TERM; sleep 300 & wait"},
		Env:         os.Environ(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stdin.Close()
	defer p.Stdout.Close()
	// Wait until the shell and both children run.
	deadline := time.Now().Add(5 * time.Second)
	for len(supervisor.Tagged(id)) < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("tagged processes: %v", supervisor.Tagged(id))
		}
		time.Sleep(10 * time.Millisecond)
	}
	var escaped int
	for _, pid := range supervisor.Tagged(id) {
		if sessionOf(t, pid) == pid {
			escaped = pid
		}
	}
	if escaped == 0 {
		t.Fatal("no setsid child found")
	}

	term := g.Stop(context.Background(), id, p.Handle)
	if term.Verified {
		t.Fatal("the fallback claimed a verified stop")
	}
	if !slices.Equal(term.Leftover, []int{escaped}) {
		t.Fatalf("leftover = %v, want [%d]", term.Leftover, escaped)
	}
	select {
	case <-p.Exited():
	case <-time.After(time.Second):
		t.Fatal("the group leader survived a stop")
	}
}

// sessionOf reads a process's session id (field 6 of /proc/<pid>/stat).
func sessionOf(t *testing.T, pid int) int {
	t.Helper()
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		t.Fatal(err)
	}
	f := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:]))
	sid, err := strconv.Atoi(f[3])
	if err != nil {
		t.Fatal(err)
	}
	return sid
}

// A process that could not be started left nothing behind, and says so.
func TestProcessGroupFailedStartIsVerified(t *testing.T) {
	g := supervisor.NewProcessGroup(supervisor.StopTimings{})
	_, err := g.Start(supervisor.Spec{ExecutionID: ids.New(ids.Execution), Path: "/nonexistent/agent", Env: os.Environ()})
	var se *supervisor.StartError
	if !errors.As(err, &se) || !se.Termination.Verified {
		t.Fatalf("start error = %T %v", err, err)
	}
}
