//go:build unix

package executor_test

import (
	"os"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor/acptest"
)

// TestMain lets the test binary double as the mock ACP agent: the executor
// launches os.Args[0] with acptest.AgentEnv set.
func TestMain(m *testing.M) {
	acptest.MaybeRunAgent()
	os.Exit(m.Run())
}
