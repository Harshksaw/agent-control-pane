package gateway

// NewOutboundForTest returns an outbound queue of capacity n with no writer,
// so tests can watch what is queued.
func NewOutboundForTest(n int) *Outbound { return newOutbound(n) }

// Len reports how many messages are queued.
func (o *Outbound) Len() int { return len(o.ch) }

// RouteForTest exposes route: it runs fn only while o is the worker's live
// connection.
func (r *Registry) RouteForTest(workerID string, o *Outbound, fn func()) bool {
	return r.route(workerID, o, fn)
}
