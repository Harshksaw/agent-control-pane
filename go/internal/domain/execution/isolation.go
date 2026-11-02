package execution

import (
	"errors"
	"fmt"
)

// Isolation is how an execution's agent is kept from the worker and the
// owner's credentials (D-049, credential boundary spec §5).
type Isolation string

// Isolations.
const (
	// IsolationRunUser runs the agent as the worker's run user, ro-run, in
	// its own clone of the run's branch. Every real agent's run needs it.
	IsolationRunUser Isolation = "run_user"
	// IsolationHost runs the agent as the worker's own user, in a worktree.
	// Not a boundary: only for MockAgentType, in tests.
	IsolationHost Isolation = "host"
)

// MockAgentType is the executor's scripted ACP agent, which only tests run.
// It is the one agent type a run may give IsolationHost.
const MockAgentType = "mock"

// ErrIsolationUnavailable means the worker cannot run the agent behind a
// boundary, so the run must not be dispatched there.
var ErrIsolationUnavailable = errors.New("isolation unavailable")

// ChooseIsolation picks the isolation for a run of agentType on a worker
// that can (runUser) or cannot run agents as its run user. The run user is
// preferred whenever the worker has it. Without it a real agent is refused
// (D-049: no real-agent run as the worker's own user); only the mock agent
// falls back to the host.
func ChooseIsolation(agentType string, runUser bool) (Isolation, error) {
	switch {
	case runUser:
		return IsolationRunUser, nil
	case agentType == MockAgentType:
		return IsolationHost, nil
	default:
		return "", fmt.Errorf("%w: the worker cannot run %s as its run user; run `sudo ro-worker setup-run-user` on it", ErrIsolationUnavailable, agentType)
	}
}
