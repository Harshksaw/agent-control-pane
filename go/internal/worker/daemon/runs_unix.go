//go:build unix

package daemon

import (
	"context"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor"
)

// hostContainment is what this host contains executions in, and whether
// supervised runs may be offered here (supervisor.ForHost).
func hostContainment(ctx context.Context) (supervisor.Containment, supervisor.Capability) {
	return supervisor.ForHost(ctx, supervisor.HostProbe{}, nil, supervisor.StopTimings{})
}
