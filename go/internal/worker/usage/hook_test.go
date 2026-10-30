package usage

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
)

func recv(t *testing.T, ch <-chan *workerv1.UsageReport) *workerv1.UsageReport {
	t.Helper()
	select {
	case rep := <-ch:
		return rep
	case <-time.After(5 * time.Second):
		t.Fatal("no UsageReport was sent")
		return nil
	}
}

func sender() (func(*workerv1.WorkerMessage) bool, <-chan *workerv1.UsageReport) {
	ch := make(chan *workerv1.UsageReport, 32)
	return func(m *workerv1.WorkerMessage) bool {
		if r := m.GetUsageReport(); r != nil {
			ch <- r
		}
		return true
	}, ch
}

func TestHookReadsAfterTheFirstDelayThenOnSchedule(t *testing.T) {
	var reads atomic.Int32
	s := healthy()
	r := newReader(s, func(c *Config) {
		c.Run = func(ctx context.Context, args ...string) ([]byte, error) {
			if args[0] == "--version" {
				reads.Add(1)
			}
			return s.run(ctx, args...)
		}
	})
	h := NewHook(r, 20*time.Millisecond, 20*time.Millisecond)
	send, got := sender()
	h.Connected(nil, send)
	defer h.Disconnected()
	for range 3 {
		if rep := recv(t, got); rep.GetStatus() != workerv1.UsageReport_STATUS_OK {
			t.Fatalf("report = %v", rep)
		}
	}
	if reads.Load() < 3 {
		t.Errorf("read %d times", reads.Load())
	}
}

// A reconnect sends the last report at once, before the next read.
func TestHookSendsTheLastReportOnReconnect(t *testing.T) {
	s := healthy()
	h := NewHook(newReader(s), 10*time.Millisecond, time.Hour)
	send, got := sender()
	h.Connected(nil, send)
	first := recv(t, got)
	h.Disconnected()

	slow := healthy()
	slow.started, slow.release = make(chan struct{}, 16), make(chan struct{})
	// The same process, reconnecting: its remembered report, and a reader whose
	// next read does not finish.
	next := NewHook(newReader(slow), 10*time.Millisecond, time.Hour)
	next.last = h.last
	again, got2 := sender()
	next.Connected(nil, again)
	defer next.Disconnected()
	if rep := recv(t, got2); rep != first {
		t.Fatalf("the reconnect sent %v, want the last report", rep)
	}
}

func TestHookWithUsageOffSaysSoAtOnce(t *testing.T) {
	h := NewHook(newReader(healthy(), func(c *Config) { c.Off = true }), time.Hour, time.Hour)
	send, got := sender()
	h.Connected(nil, send)
	defer h.Disconnected()
	if rep := recv(t, got); rep.GetStatus() != workerv1.UsageReport_STATUS_OFF {
		t.Fatalf("report = %v", rep)
	}
}

func TestHookStopsOnDisconnect(t *testing.T) {
	s := healthy()
	h := NewHook(newReader(s), 10*time.Millisecond, 10*time.Millisecond)
	send, got := sender()
	h.Connected(nil, send)
	recv(t, got)
	h.Disconnected()
	time.Sleep(50 * time.Millisecond)
	for len(got) > 0 {
		<-got
	}
	select {
	case rep := <-got:
		t.Fatalf("a report was sent after Disconnected: %v", rep)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestHookIgnoresControlPlaneMessages(t *testing.T) {
	NewHook(newReader(healthy()), 0, 0).Handle(&workerv1.ControlPlaneMessage{})
}
