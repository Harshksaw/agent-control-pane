package usage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
	"time"
)

// Limits on one reader command (spec §4.2).
const (
	// DefaultTimeout bounds one command. The reader's process group is
	// killed when it ends.
	DefaultTimeout = 60 * time.Second
	// MaxOutput bounds a command's stdout: the report has per-project and
	// per-model arrays that are thrown away.
	MaxOutput = 4 << 20
	// maxStderrLine is how much of stderr's first line is logged.
	maxStderrLine = 200
)

// Errors a run can end with, which become the report's detail.
var (
	errTimedOut = errors.New("timed out")
	errTooLarge = errors.New("output too large")
)

// runner runs the reader with args and returns its stdout.
type runner func(ctx context.Context, args ...string) ([]byte, error)

// execRunner runs program (an absolute path) as the worker's own user, with
// the worker's environment, at a lower priority when nice is available.
// Only the arguments it is given run: callers pass the three CodeBurn
// commands of spec §4.2, or OpenCode's native.OpenCodeArgs (D-058), and
// nothing else.
func execRunner(program string, timeout time.Duration, log *slog.Logger) runner {
	nice, _ := exec.LookPath("nice")
	return func(ctx context.Context, args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		var cmd *exec.Cmd
		if nice != "" {
			cmd = exec.CommandContext(ctx, nice, append([]string{"-n", "10", program}, args...)...)
		} else {
			cmd = exec.CommandContext(ctx, program, args...)
		}
		killGroup(cmd)
		cmd.WaitDelay = 2 * time.Second
		out := &capped{max: MaxOutput, onFull: cancel}
		var stderr firstLine
		cmd.Stdout, cmd.Stderr = out, &stderr
		err := cmd.Run()
		switch {
		case out.full:
			return nil, errTooLarge
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			return nil, errTimedOut
		case err != nil:
			// The first line of stderr is for the worker's log only. It is
			// never sent: it may name a path.
			log.Info("usage reader failed", slog.String("command", args[0]),
				slog.String("error", err.Error()), slog.String("stderr", stderr.String()))
			return nil, fmt.Errorf("the reader failed: %w", err)
		}
		return out.buf.Bytes(), nil
	}
}

// capped keeps up to max bytes and, one byte past that, stops the command.
type capped struct {
	buf    bytes.Buffer
	max    int
	full   bool
	onFull func()
}

func (c *capped) Write(p []byte) (int, error) {
	if c.full {
		return len(p), nil
	}
	if c.buf.Len()+len(p) > c.max {
		c.full = true
		c.onFull()
		return len(p), nil
	}
	return c.buf.Write(p)
}

// firstLine keeps the first line of what it is written, up to maxStderrLine
// bytes, and drops the rest.
type firstLine struct {
	b    []byte
	done bool
}

func (f *firstLine) Write(p []byte) (int, error) {
	n := len(p)
	if f.done {
		return n, nil
	}
	if i := bytes.IndexByte(p, '\n'); i >= 0 {
		p, f.done = p[:i], true
	}
	if room := maxStderrLine - len(f.b); room > 0 {
		f.b = append(f.b, p[:min(len(p), room)]...)
	}
	return n, nil
}

func (f *firstLine) String() string { return strings.ToValidUTF8(string(f.b), "?") }
