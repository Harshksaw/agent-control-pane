package git

import (
	"context"
	"os/exec"
	"strconv"
)

// limitScript sets the address-space limit given as $1 (KiB) and then
// becomes the command after it, so the limit holds from git's first
// instruction. A limit the shell cannot set fails the command (exit 125,
// with the shell's message on stderr) rather than running git without it.
const limitScript = `ulimit -v "$1" || { echo "cannot limit git's address space to $1 KiB" >&2; exit 125; }; shift; exec "$@"`

// limitedCommand is git with args under an address-space limit of limit
// bytes (RLIMIT_AS), set by /bin/sh before git is executed. Zero is no
// limit.
func limitedCommand(ctx context.Context, limit uint64, args ...string) (*exec.Cmd, error) {
	path, err := exec.LookPath("git")
	if err != nil {
		return nil, err
	}
	if limit == 0 {
		return exec.CommandContext(ctx, path, args...), nil
	}
	kib := strconv.FormatUint(limit/1024, 10)
	return exec.CommandContext(ctx, "/bin/sh", append([]string{"-c", limitScript, "sh", kib, path}, args...)...), nil
}
