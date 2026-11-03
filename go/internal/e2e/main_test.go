//go:build unix

package e2e

import (
	"os"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor/acptest"
)

// TestMain lets the test binary double as the mock ACP agent that the
// supervised-run tests' worker starts (runs_test.go).
func TestMain(m *testing.M) {
	acptest.MaybeRunAgent()
	os.Exit(m.Run())
}
