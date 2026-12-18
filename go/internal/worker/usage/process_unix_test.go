//go:build unix

package usage

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
)

// fakeCodeburn writes a `codeburn` script into a new folder and returns its
// path, as LookPath finds it. The script runs for every command, with the
// command in $1.
func fakeCodeburn(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "codeburn")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func realReader(t *testing.T, path string, timeout time.Duration) *Reader {
	t.Helper()
	return NewReader(Config{Mode: ModeCodeBurn,
		Agents:   func() []string { return []string{"claude-code"} },
		LookPath: func(string) (string, error) { return path, nil },
		Timeout:  timeout,
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
}

const okScript = `
case "$1" in
  --version) echo "0.9.29" ;;
  report) echo '{"overview": {"cost": 1.5, "calls": 3, "sessions": 1, "cacheHitPercent": 50, "tokens": {"input": 10, "output": 20, "cacheRead": 30, "cacheWrite": 40}}, "projects": [{"name": "SECRET", "path": "/home/SECRET"}]}' ;;
  quota) echo '{"providers": [{"id": "claude", "available": true, "plan": "Pro", "windows": [{"label": "5-hour", "usedPct": 12}]}]}' ;;
esac`

func TestARealProcessIsRead(t *testing.T) {
	rep := realReader(t, fakeCodeburn(t, okScript), 10*time.Second).Collect(context.Background())
	if rep.GetStatus() != workerv1.UsageReport_STATUS_OK || len(rep.GetAgents()) != 1 {
		t.Fatalf("report = %v", rep)
	}
	a := rep.GetAgents()[0]
	if a.GetToday().GetCostUsd() != 1.5 || a.GetPlan() != "Pro" || a.GetQuota()[0].GetUsedPct() != 12 {
		t.Errorf("agent = %v", a)
	}
	if strings.Contains(rep.String(), "SECRET") {
		t.Errorf("the report holds a project name: %v", rep)
	}
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// A read that hangs is killed at the timeout with its whole process group:
// the child the script started does not outlive it.
func TestAHungReadIsKilledWithItsGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	script := `case "$1" in --version) echo 0.9.29 ;; *) sleep 300 & echo $! > ` + pidFile + `; wait ;; esac`
	start := time.Now()
	rep := realReader(t, fakeCodeburn(t, script), 400*time.Millisecond).Collect(context.Background())
	if rep.GetStatus() != workerv1.UsageReport_STATUS_FAILED || rep.GetDetail() != "timed out" {
		t.Fatalf("report = %v", rep)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("the read took %v", d)
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for alive(pid) {
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("the reader's child %d is still running", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestOversizedOutputFailsTheRead(t *testing.T) {
	script := `case "$1" in --version) echo 0.9.29 ;; *) head -c 6000000 /dev/zero | tr '\0' 'a' ;; esac`
	rep := realReader(t, fakeCodeburn(t, script), 20*time.Second).Collect(context.Background())
	if rep.GetStatus() != workerv1.UsageReport_STATUS_FAILED || rep.GetDetail() != "output too large" {
		t.Fatalf("report = %v", rep)
	}
}

func TestAFailingProcessNeverSendsItsStderr(t *testing.T) {
	script := `case "$1" in --version) echo 0.9.29 ;; *) echo "cannot open /home/SECRET/file" >&2; exit 2 ;; esac`
	rep := realReader(t, fakeCodeburn(t, script), 10*time.Second).Collect(context.Background())
	if rep.GetStatus() != workerv1.UsageReport_STATUS_FAILED || strings.Contains(rep.String(), "SECRET") {
		t.Fatalf("report = %v", rep)
	}
}

func TestFirstLineKeepsOnlyTheFirstLine(t *testing.T) {
	var f firstLine
	_, _ = f.Write([]byte("first line\nsecond"))
	_, _ = f.Write([]byte("third"))
	if f.String() != "first line" {
		t.Errorf("got %q", f.String())
	}
	var g firstLine
	_, _ = g.Write([]byte(strings.Repeat("x", 1000)))
	if len(g.String()) != maxStderrLine {
		t.Errorf("kept %d bytes", len(g.String()))
	}
}
