// Package sessiontest provides an in-memory session.Backend, so the session
// runtime can be driven without a pty or tmux: by its own tests and by the
// end-to-end suite.
package sessiontest

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/pty"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session"
)

// Size is a terminal size.
type Size struct{ Cols, Rows uint16 }

// Backend is a fake terminal session. Each Start attaches a new Terminal;
// output written with Print reaches the current one, and input written to
// any of them arrives on Input.
type Backend struct {
	input chan []byte

	mu         sync.Mutex
	scrollback []byte
	starts     int
	sizes      []Size
	current    *Terminal
	exited     bool
	hold       chan []byte
	capturing  chan struct{}
	captureErr error
	pane       pty.Pane
}

// NewBackend returns a fake whose Capture returns scrollback.
func NewBackend(scrollback []byte) *Backend {
	return &Backend{input: make(chan []byte, 256), scrollback: scrollback}
}

var _ session.Backend = (*Backend)(nil)

// Start implements session.Backend.
func (b *Backend) Start(_ context.Context, cols, rows uint16) (session.Terminal, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.exited {
		return nil, errors.New("sessiontest: the session has exited")
	}
	b.starts++
	b.sizes = append(b.sizes, Size{cols, rows})
	pr, pw := io.Pipe()
	t := &Terminal{b: b, r: pr, w: pw, done: make(chan struct{})}
	b.current = t
	return t, nil
}

// Capture implements session.Backend. After HoldCapture it blocks until
// ReleaseCapture or ctx ends.
func (b *Backend) Capture(ctx context.Context, _ int) ([]byte, error) {
	b.mu.Lock()
	hold, capturing := b.hold, b.capturing
	data, err := b.scrollback, b.captureErr
	b.mu.Unlock()
	if hold == nil {
		return data, err
	}
	close(capturing)
	select {
	case d := <-hold:
		return d, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// SetPane sets what Pane answers.
func (b *Backend) SetPane(p pty.Pane) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pane = p
}

// Pane implements session.PaneBackend: what SetPane set, or
// session.ErrNoPane before.
func (b *Backend) Pane(context.Context) (pty.Pane, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pane.PID == 0 {
		return pty.Pane{}, session.ErrNoPane
	}
	return b.pane, nil
}

// Alive implements session.Backend.
func (b *Backend) Alive(context.Context) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.exited
}

// SetScrollback changes what Capture returns.
func (b *Backend) SetScrollback(data []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.scrollback = data
}

// SetCaptureError makes Capture fail with err (nil restores it).
func (b *Backend) SetCaptureError(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.captureErr = err
}

// HoldCapture makes the next Capture block until ReleaseCapture.
func (b *Backend) HoldCapture() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.hold, b.capturing = make(chan []byte, 1), make(chan struct{})
}

// CaptureStarted is closed once a held Capture is waiting. Call after
// HoldCapture.
func (b *Backend) CaptureStarted() <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.capturing
}

// ReleaseCapture lets a held Capture return data, and stops holding.
func (b *Backend) ReleaseCapture(data []byte) {
	b.mu.Lock()
	hold := b.hold
	b.hold, b.capturing = nil, nil
	b.mu.Unlock()
	if hold != nil {
		hold <- data
	}
}

// Starts counts the clients attached so far. A reconnect of the worker
// connection must not add one.
func (b *Backend) Starts() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.starts
}

// Sizes lists the size of each Start and each Resize, in order.
func (b *Backend) Sizes() []Size {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]Size(nil), b.sizes...)
}

// LastSize is the latest size set by Start or Resize.
func (b *Backend) LastSize() Size {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.sizes) == 0 {
		return Size{}
	}
	return b.sizes[len(b.sizes)-1]
}

// Input receives every write to the terminal, unchanged.
func (b *Backend) Input() <-chan []byte { return b.input }

// ReadInput waits up to timeout for the next write to the terminal.
func (b *Backend) ReadInput(timeout time.Duration) ([]byte, bool) {
	select {
	case p := <-b.input:
		return p, true
	case <-time.After(timeout):
		return nil, false
	}
}

// Print makes the agent print p. It blocks until the runtime has read it,
// and fails if no client is attached.
func (b *Backend) Print(p []byte) error {
	b.mu.Lock()
	t := b.current
	b.mu.Unlock()
	if t == nil {
		return errors.New("sessiontest: no terminal attached")
	}
	_, err := t.w.Write(p)
	return err
}

// Exit ends the agent: the current client sees EOF and the session is gone.
func (b *Backend) Exit() {
	b.mu.Lock()
	b.exited = true
	t := b.current
	b.mu.Unlock()
	if t != nil {
		t.end()
	}
}

// Kill implements session.Backend: the agent exits, as Exit.
func (b *Backend) Kill(context.Context) error {
	b.Exit()
	return nil
}

// Detach ends the current client while the session keeps running, as
// "tmux attach -d" from elsewhere would.
func (b *Backend) Detach() {
	b.mu.Lock()
	t := b.current
	b.mu.Unlock()
	if t != nil {
		t.end()
	}
}

// Terminal is one fake client. It implements session.Terminal.
type Terminal struct {
	b    *Backend
	r    *io.PipeReader
	w    *io.PipeWriter
	once sync.Once
	done chan struct{}
}

var _ session.Terminal = (*Terminal)(nil)

func (t *Terminal) end() {
	t.once.Do(func() {
		_ = t.w.CloseWithError(io.EOF)
		close(t.done)
	})
}

// Read returns what Print wrote, then EOF once the client has ended.
func (t *Terminal) Read(p []byte) (int, error) { return t.r.Read(p) }

// Write delivers p to Backend.Input.
func (t *Terminal) Write(p []byte) (int, error) {
	select {
	case <-t.done:
		return 0, io.ErrClosedPipe
	default:
	}
	t.b.input <- append([]byte(nil), p...)
	return len(p), nil
}

// Resize records the size.
func (t *Terminal) Resize(cols, rows uint16) error {
	t.b.mu.Lock()
	defer t.b.mu.Unlock()
	t.b.sizes = append(t.b.sizes, Size{cols, rows})
	return nil
}

// Wait blocks until the client ends.
func (t *Terminal) Wait() error { <-t.done; return nil }

// Hangup ends the client, as SIGHUP ends a tmux client.
func (t *Terminal) Hangup() error { t.end(); return nil }

// Kill ends the client.
func (t *Terminal) Kill() error { t.end(); return nil }

// Close releases the read side.
func (t *Terminal) Close() error { return t.r.Close() }
