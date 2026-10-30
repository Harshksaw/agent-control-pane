//go:build !unix

package daemon

// canReexec: here main cannot re-exec ro-worker, and leaves restarting to
// the service manager, so the dashboard's Restart worker is not offered
// (D-057).
const canReexec = false
