package git

import (
	"context"
	"os/exec"
	"time"
)

// HardenedEnvForTest exposes hardenedEnv.
var HardenedEnvForTest = hardenedEnv

// SetMemoryLimitForTest sets the diff's address-space limit until the
// returned function restores it.
func SetMemoryLimitForTest(n uint64) (restore func()) {
	old := memoryLimit
	memoryLimit = n
	return func() { memoryLimit = old }
}

// MemoryLimit is the diff's address-space limit.
func MemoryLimit() uint64 { return memoryLimit }

// SetOmitThreshold sets the size over which an added or deleted file is
// listed as omitted, until the returned function restores it.
func SetOmitThreshold(n int64) (restore func()) {
	old := omitThreshold
	omitThreshold = n
	return func() { omitThreshold = old }
}

// SetOmitListTimeoutForTest sets the listing's deadline until the returned
// function restores it.
func SetOmitListTimeoutForTest(d time.Duration) (restore func()) {
	old := omitListTimeout
	omitListTimeout = d
	return func() { omitListTimeout = old }
}

// OmitThreshold is the real threshold, for tests that pin it.
func RealOmitThreshold() int64 { return OmitThreshold }

// LimitedCommandForTest runs args as the diff's git would be run, but with
// name in git's place: limitedCommand with its program swapped.
func LimitedCommandForTest(ctx context.Context, limit uint64, name string, args ...string) (*exec.Cmd, error) {
	cmd, err := limitedCommand(ctx, limit)
	if err != nil {
		return nil, err
	}
	p, err := exec.LookPath(name)
	if err != nil {
		return nil, err
	}
	git := cmd.Args[len(cmd.Args)-1]
	if cmd.Path == git || len(cmd.Args) == 1 {
		return exec.CommandContext(ctx, p, args...), nil
	}
	full := append(cmd.Args[1:len(cmd.Args)-1:len(cmd.Args)-1], p)
	return exec.CommandContext(ctx, cmd.Path, append(full, args...)...), nil
}
