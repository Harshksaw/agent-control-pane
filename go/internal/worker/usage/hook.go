package usage

import (
	"context"
	"sync"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
)

// Schedule of the reports (spec §4.2).
const (
	// FirstReadDelay is how long after a welcome the first read starts.
	FirstReadDelay = 30 * time.Second
	// Interval separates the reads after that.
	Interval = 5 * time.Minute
)

// Hook follows each connection that negotiated "usage": it sends the last
// report at once, so a reconnect shows numbers while the next read runs, then
// reads again on schedule. It implements connection.Hooks.
type Hook struct {
	r        *Reader
	first    time.Duration
	interval time.Duration

	mu     sync.Mutex
	last   *workerv1.UsageReport
	cancel context.CancelFunc
}

// NewHook returns a Hook over r. Zero durations mean FirstReadDelay and
// Interval.
func NewHook(r *Reader, first, interval time.Duration) *Hook {
	if first <= 0 {
		first = FirstReadDelay
	}
	if interval <= 0 {
		interval = Interval
	}
	return &Hook{r: r, first: first, interval: interval}
}

// Connected starts reading for this connection.
func (h *Hook) Connected(_ []string, send func(*workerv1.WorkerMessage) bool) {
	h.mu.Lock()
	if h.cancel != nil {
		h.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	last := h.last
	h.mu.Unlock()
	go h.loop(ctx, send, last)
}

// Disconnected stops this connection's reads, and kills one in progress.
func (h *Hook) Disconnected() {
	h.mu.Lock()
	if h.cancel != nil {
		h.cancel()
		h.cancel = nil
	}
	h.mu.Unlock()
}

// Handle ignores the control plane's messages: usage has no commands.
func (h *Hook) Handle(*workerv1.ControlPlaneMessage) {}

func (h *Hook) loop(ctx context.Context, send func(*workerv1.WorkerMessage) bool, last *workerv1.UsageReport) {
	emit := func(rep *workerv1.UsageReport) {
		send(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_UsageReport{UsageReport: rep}})
	}
	wait := h.first
	switch {
	case last != nil:
		emit(last)
	case h.r.cfg.Off:
		// Nothing to run: say so at once.
		if rep := h.r.Collect(ctx); rep != nil {
			h.remember(rep)
			emit(rep)
		}
		wait = h.interval
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if rep := h.r.Collect(ctx); rep != nil && ctx.Err() == nil {
			h.remember(rep)
			emit(rep)
		}
		timer.Reset(h.interval)
	}
}

func (h *Hook) remember(rep *workerv1.UsageReport) {
	h.mu.Lock()
	h.last = rep
	h.mu.Unlock()
}
