//go:build linux

// Package supervisortest gates and cleans up tests that need real systemd
// user scopes.
package supervisortest

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor"
)

// Scopes returns scope containment with a unit prefix unique to the test,
// or skips the test where `systemd-run --user --scope` is unavailable or
// lingering is off (CI runners have no user manager). Every unit with the
// prefix is stopped and reset when the test ends, pass or fail.
func Scopes(t *testing.T, timeoutStop time.Duration, timings supervisor.StopTimings) *supervisor.SystemdScope {
	t.Helper()
	var b [4]byte
	_, _ = rand.Read(b[:])
	prefix := "acptest-" + hex.EncodeToString(b[:]) + "-"
	scope := supervisor.NewSystemdScope(prefix, timeoutStop, timings)
	c, capab := supervisor.ForHost(context.Background(), supervisor.HostProbe{}, scope, timings)
	if c == nil || capab.Containment != supervisor.KindSystemdScope {
		t.Skipf("skipping: needs a user systemd manager with lingering on and working `systemd-run --user --scope`: %s", capab.Reason)
	}
	t.Cleanup(func() { CleanupUnits(t, prefix) })
	return scope
}

// CleanupUnits stops and resets every user unit whose name starts with
// prefix.
func CleanupUnits(t *testing.T, prefix string) {
	out, err := exec.Command("systemctl", "--user", "list-units", "--all", "--plain", "--no-legend", "--full", prefix+"*").Output()
	if err != nil {
		t.Logf("list test units: %v", err)
		return
	}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || !strings.HasPrefix(f[0], prefix) {
			continue
		}
		_ = exec.Command("systemctl", "--user", "kill", "--signal=SIGKILL", f[0]).Run()
		_ = exec.Command("systemctl", "--user", "stop", f[0]).Run()
		_ = exec.Command("systemctl", "--user", "reset-failed", f[0]).Run()
	}
}

// KillTagged SIGKILLs every process carrying an execution's tag when the
// test ends.
func KillTagged(t *testing.T, executionID string) {
	t.Cleanup(func() {
		for _, pid := range supervisor.Tagged(executionID) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
}

// Alive reports whether pid exists and is not a zombie.
func Alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	f := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:]))
	return len(f) > 0 && f[0] != "Z" && f[0] != "X"
}
