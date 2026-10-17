//go:build linux

package matrix

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/experiments/acp-compatibility/internal/harness"
	"github.com/Harshksaw/agent-control-pane/experiments/acp-compatibility/internal/proctree"
)

func moduleDir(t testing.TB) string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

// TestMockMatrix runs 2 SDKs x all scenarios against the mock agent and
// fails on any failed check. It also fails if any mock agent or its `sleep`
// children outlive the run, or if goroutines leak.
func TestMockMatrix(t *testing.T) {
	tmp := t.TempDir()
	mock, err := BuildMock(moduleDir(t), tmp, raceEnabled)
	if err != nil {
		t.Fatal(err)
	}
	baseline := runtime.NumGoroutine()

	var stderr strings.Builder
	sw := &SyncWriter{W: &stderr}
	results := RunMock(context.Background(), Drivers(), mock, tmp, sw)

	for _, r := range results {
		t.Run(r.SDK+"/"+r.Scenario, func(t *testing.T) {
			for _, c := range r.Checks {
				switch {
				case c.Info:
					t.Logf("info  %s: ok=%v %s", c.Name, c.OK, c.Detail)
				case c.OK:
					t.Logf("pass  %s: %s", c.Name, c.Detail)
				default:
					t.Errorf("FAIL  %s: %s", c.Name, c.Detail)
				}
			}
		})
	}
	if out := os.Getenv("ACP_SPIKE_RESULTS"); out != "" {
		if err := WriteMockReport(results, out); err != nil {
			t.Fatal(err)
		}
	}

	// No process from this run may survive: neither the mock agent binary
	// nor any `sleep 300` child it started.
	deadline := time.Now().Add(3 * time.Second)
	var left []proctree.Proc
	for {
		left = Leftovers(mock)
		if len(left) == 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(left) > 0 {
		proctree.KillAll(left)
		t.Errorf("leaked processes: %v", left)
	}

	// Goroutines started by either SDK connection must wind down.
	deadline = time.Now().Add(5 * time.Second)
	n := runtime.NumGoroutine()
	for n > baseline+2 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		n = runtime.NumGoroutine()
	}
	if n > baseline+2 {
		buf := make([]byte, 1<<20)
		buf = buf[:runtime.Stack(buf, true)]
		t.Errorf("goroutine leak: baseline=%d now=%d\n%s", baseline, n, buf)
	} else {
		t.Logf("goroutines: baseline=%d after=%d", baseline, n)
	}
	if t.Failed() {
		t.Logf("agent stderr:\n%s", stderr.String())
	}
	_ = harness.Scenarios
}
