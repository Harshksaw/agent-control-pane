//go:build linux

// Package matrix runs the spike: the mock scenario matrix for every SDK
// driver, and the handshake-only probe of real adapters. It also renders the
// evidence files under results/.
package matrix

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"

	"github.com/Harshksaw/agent-control-pane/experiments/acp-compatibility/client/caelis"
	"github.com/Harshksaw/agent-control-pane/experiments/acp-compatibility/client/coder"
	"github.com/Harshksaw/agent-control-pane/experiments/acp-compatibility/internal/harness"
	"github.com/Harshksaw/agent-control-pane/experiments/acp-compatibility/internal/proctree"
)

// MockChildMarker is the environment entry the mock agent sets on the
// children it starts (mirrors mockagent.ChildMarker).
const MockChildMarker = "ACP_SPIKE_MOCK_CHILD=1"

// Leftovers returns mock agents (by exact executable path) and mock children
// (by environment marker) that are still alive.
func Leftovers(mockPath string) []proctree.Proc {
	return append(proctree.FindExe(mockPath), proctree.FindEnv(MockChildMarker)...)
}

// Drivers returns one driver per SDK, in report order.
func Drivers() []harness.Driver {
	return []harness.Driver{coder.Driver{}, caelis.Driver{}}
}

// BuildMock compiles ./mockagent from moduleDir into dir and returns the
// binary path.
func BuildMock(moduleDir, dir string, race bool) (string, error) {
	out := filepath.Join(dir, "mockagent")
	args := []string{"build", "-o", out}
	if race {
		args = append(args, "-race")
	}
	args = append(args, "./mockagent")
	cmd := exec.Command("go", args...)
	cmd.Dir = moduleDir
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("go build mockagent: %w\n%s", err, buf.String())
	}
	return out, nil
}

// SyncWriter serializes writes from several agent stderr streams.
type SyncWriter struct {
	mu sync.Mutex
	W  io.Writer
}

func (s *SyncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.W.Write(p)
}

// RunMock runs every scenario for every driver, sequentially, each against a
// fresh mock agent process.
func RunMock(ctx context.Context, drivers []harness.Driver, mockPath, tmpDir string, stderr io.Writer) []*harness.Result {
	var out []*harness.Result
	for _, d := range drivers {
		for _, sc := range harness.Scenarios {
			dir := filepath.Join(tmpDir, d.Name()+"-"+sc.Name)
			_ = os.MkdirAll(dir, 0o755)
			out = append(out, harness.Run(ctx, d, sc, harness.Env{MockPath: mockPath, TmpDir: dir, Stderr: stderr}))
		}
	}
	return out
}
