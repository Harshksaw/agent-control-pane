//go:build linux

package executor_test

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor"
)

// childWorkerEnv holds the JSON config of a worker process the test binary
// runs as, so a test can SIGKILL a real worker mid-run.
const childWorkerEnv = "EXECTEST_CHILD_WORKER"

type childWorker struct {
	StateDir      string
	WorkspaceRoot string
	Prefix        string
	TimeoutStop   time.Duration
	BackstopGrace time.Duration
	Host          executor.HostIDs
	Dispatch      executor.Dispatch
}

// maybeRunChildWorker dispatches one execution and then waits to be killed.
func maybeRunChildWorker() {
	raw := os.Getenv(childWorkerEnv)
	if raw == "" {
		return
	}
	var c childWorker
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	self, _ := os.Executable()
	ex, err := executor.New(executor.Config{
		StateDir:      c.StateDir,
		WorkspaceRoot: c.WorkspaceRoot,
		InstanceID:    "instance-killed",
		Agents:        mockAgents(self, nil),
		Containment:   supervisor.NewSystemdScope(c.Prefix, c.TimeoutStop, supervisor.StopTimings{}),
		Host:          c.Host,
		BackstopGrace: c.BackstopGrace,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if r := ex.Dispatch(c.Dispatch); r.State != executor.StateAccepted {
		fmt.Fprintln(os.Stderr, "dispatch:", r.Refused)
		os.Exit(2)
	}
	select {} // until SIGKILL
}
