//go:build !unix

package daemon

import (
	"context"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor"
)

// hostContainment: supervised runs need a Unix host.
func hostContainment(context.Context) (supervisor.Containment, supervisor.Capability) {
	return nil, supervisor.Capability{Reason: "supervised runs need a Unix host"}
}
