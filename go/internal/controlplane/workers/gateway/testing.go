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

// NewTestParallelOutbound is NewTestOutbound for a connection that
// negotiated parallel terminals, from a worker running at most max.
func NewTestParallelOutbound(n int, max uint32) (*Outbound, <-chan *workerv1.ControlPlaneMessage) {
	o := newOutbound(n)
	o.parallel, o.maxTerminals = true, max
	return o, o.ch
}

// NewTestHomeOutbound is NewTestParallelOutbound for a connection that
// negotiated home_agent too (D-046).
func NewTestHomeOutbound(n int, max uint32) (*Outbound, <-chan *workerv1.ControlPlaneMessage) {
	o, ch := NewTestParallelOutbound(n, max)
	o.home = true
	return o, ch
}

// NewTestFilesOutbound is NewTestOutbound for a connection that negotiated
// the file browser.
func NewTestFilesOutbound(n int) (*Outbound, <-chan *workerv1.ControlPlaneMessage) {
	o := newOutbound(n)
	o.files = true
	return o, o.ch
}

// NewTestContextOutbound is NewTestOutbound for a connection that negotiated
// the context slot (D-069).
func NewTestContextOutbound(n int) (*Outbound, <-chan *workerv1.ControlPlaneMessage) {
	o := newOutbound(n)
	o.contextSlot = true
	return o, o.ch
}

// NewTestUpdatesOutbound is NewTestOutbound for a connection that negotiated
// update control (D-056).
func NewTestUpdatesOutbound(n int) (*Outbound, <-chan *workerv1.ControlPlaneMessage) {
	o := newOutbound(n)
	o.updates = true
	return o, o.ch
}

// NewTestControlsOutbound is NewTestOutbound for a connection that
// negotiated the worker controls c (D-056, D-057).
func NewTestControlsOutbound(n int, c Controls) (*Outbound, <-chan *workerv1.ControlPlaneMessage) {
	o := newOutbound(n)
	o.updates, o.autoUpdateSetting, o.restart, o.usageInstall = c.Updates, c.AutoUpdateSetting, c.Restart, c.UsageReaderInstall
	return o, o.ch
}

// NewTestUsageOutbound is NewTestOutbound for a connection that negotiated
// usage reports (D-053), from a worker with the given agents.
func NewTestUsageOutbound(n int, agents ...string) (*Outbound, <-chan *workerv1.ControlPlaneMessage) {
	o := newOutbound(n)
	o.usage, o.agents = true, agents
	return o, o.ch
}
