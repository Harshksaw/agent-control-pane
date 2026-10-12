package gateway

import workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"

// NewTestOutbound returns an outbound queue of capacity n with no connection
// behind it, and the channel that queue feeds. Tests in other packages
// register it to stand in for a connected worker and read what the control
// plane sends that worker. Production code never calls it: the gateway makes
// each connection's queue itself.
func NewTestOutbound(n int) (*Outbound, <-chan *workerv1.ControlPlaneMessage) {
	o := newOutbound(n)
	return o, o.ch
}
