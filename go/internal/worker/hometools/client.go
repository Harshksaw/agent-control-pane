package hometools

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session"
)

// maxResponse bounds an answer from the worker: list_projects lists at
// most projects.MaxListed folders.
const maxResponse = 4 << 20

// errRefused means the worker closed the connection without an answer: a
// check failed.
var errRefused = errors.New("the worker refused this call: only the agent in the Home tab may use these tools")

// Call makes one tool call on the Home socket in stateDir and returns its
// result. Its errors are worded for the Home agent.
func Call(ctx context.Context, stateDir, tool string, args any) (json.RawMessage, error) {
	token, err := readToken(stateDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, session.ErrNoHome
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read the Home token: %w", err)
	}
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", filepath.Join(stateDir, SocketFile))
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		return nil, session.ErrNoHome
	}
	if err != nil {
		return nil, fmt.Errorf("cannot reach the worker: %w", err)
	}
	defer func() { _ = c.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = c.SetDeadline(time.Now()) })
	defer stop()
	_ = c.SetDeadline(time.Now().Add(helloWait + callWait))

	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	h, _ := json.Marshal(hello{Token: token})
	req, _ := json.Marshal(Request{Tool: tool, Args: raw})
	if _, err := c.Write(append(append(append(h, '\n'), req...), '\n')); err != nil {
		return nil, errRefused
	}
	line, err := bufio.NewReader(io.LimitReader(c, maxResponse)).ReadBytes('\n')
	// A refusal closes the connection: an end of file, or a reset when the
	// worker closed it with the call still unread.
	if errors.Is(err, io.EOF) && len(line) == 0 || errors.Is(err, syscall.ECONNRESET) {
		return nil, errRefused
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("no answer from the worker: %w", err)
	}
	var resp Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return nil, fmt.Errorf("a malformed answer from the worker: %w", err)
	}
	if resp.Error != "" {
		return nil, errors.New(resp.Error)
	}
	return resp.Result, nil
}
