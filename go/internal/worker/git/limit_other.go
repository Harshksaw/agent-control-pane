//go:build !linux

package git

import (
	"context"
	"os/exec"
)

// limitedCommand is git with args. Off Linux no address-space limit is
// set: core.bigFileThreshold and the diff slots alone bound a diff's
// memory there.
func limitedCommand(ctx context.Context, _ uint64, args ...string) (*exec.Cmd, error) {
	return exec.CommandContext(ctx, "git", args...), nil
}
