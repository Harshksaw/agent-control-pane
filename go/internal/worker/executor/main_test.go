//go:build unix

package executor_test

import (
	"os"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor/acptest"
)

// TestMain lets the test binary double as the mock ACP agent (the executor
// launches os.Args[0] with acptest.AgentEnv set), as a fake sudo
// (maybeRunFakeSudo) and as a worker process a test can SIGKILL
// (childWorkerEnv).
func TestMain(m *testing.M) {
	// First: the fake sudo's environment holds the agent's.
	maybeRunFakeSudo()
	acptest.MaybeRunAgent()
	maybeRunChildWorker()
	os.Exit(m.Run())
}
