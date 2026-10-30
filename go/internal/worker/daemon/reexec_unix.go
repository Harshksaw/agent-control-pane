//go:build unix

package daemon

// canReexec: ro-worker's main re-execs itself here, so the dashboard's
// Restart worker is offered (D-057).
const canReexec = true
