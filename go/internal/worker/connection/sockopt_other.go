//go:build !linux

package connection

import "syscall"

// limitUnsent is a no-op where TCP_NOTSENT_LOWAT is unavailable. Control
// frames still go ahead of output in the worker's queues, but bytes the
// kernel already holds are sent first.
func limitUnsent(syscall.RawConn) error { return nil }
