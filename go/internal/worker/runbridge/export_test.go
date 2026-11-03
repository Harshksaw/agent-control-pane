package runbridge

// EnqueueForTest puts f on the bridge's work queue, so a test can hold the
// queue while messages arrive.
func (b *Bridge) EnqueueForTest(f func()) { b.enqueue(f) }
