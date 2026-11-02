//go:build linux

package main

import (
	"bufio"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

const dumpableChildEnv = "RO_WORKER_TEST_DUMPABLE_CHILD"

// The child: optionally not dumpable, then it says so and waits for stdin to
// close.
func TestDumpableChild(t *testing.T) {
	mode := os.Getenv(dumpableChildEnv)
	if mode == "" {
		t.Skip("run by TestWorkerIsNotDumpable")
	}
	if mode == "private" {
		if err := notDumpable(); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = os.Stdout.WriteString("ready\n")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}

// A process of the same user cannot read a not-dumpable worker's
// environment, where the worker's own secret could be (D-045's /proc hole).
func TestWorkerIsNotDumpable(t *testing.T) {
	readable := func(mode string) bool {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestDumpableChild$")
		cmd.Env = append(os.Environ(), dumpableChildEnv+"="+mode, "RO_TEST_MARKER=s3cret")
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = in.Close(); _ = cmd.Wait() }()
		if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "ready\n" {
			t.Fatalf("child said %q, %v", line, err)
		}
		b, err := os.ReadFile("/proc/" + strconv.Itoa(cmd.Process.Pid) + "/environ")
		return err == nil && strings.Contains(string(b), "RO_TEST_MARKER=s3cret")
	}
	if !readable("open") {
		t.Skip("this host keeps even a dumpable process's environment from its own user")
	}
	if readable("private") {
		t.Fatal("a not-dumpable process's environment is readable by its own user")
	}
}
