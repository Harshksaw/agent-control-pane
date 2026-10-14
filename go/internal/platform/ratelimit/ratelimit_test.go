package ratelimit_test

import (
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ratelimit"
)

func TestLimiterCountsFailuresPerKeyInAWindow(t *testing.T) {
	l := ratelimit.New(2, time.Minute)
	t0 := time.Date(2026, 10, 13, 9, 0, 0, 0, time.UTC)
	l.Fail(t0, "ip:a")
	if !l.Allowed(t0, "ip:a") {
		t.Fatal("one failure of two must be allowed")
	}
	l.Fail(t0.Add(time.Second), "ip:a")
	if l.Allowed(t0.Add(time.Second), "ip:a") {
		t.Fatal("two failures must reach the limit")
	}
	if l.Allowed(t0.Add(time.Second), "ip:b", "ip:a") {
		t.Fatal("any key at its limit must refuse")
	}
	if !l.Allowed(t0.Add(time.Second), "ip:b") {
		t.Fatal("another key is unaffected")
	}
	if !l.Allowed(t0.Add(time.Minute+time.Second), "ip:a") {
		t.Fatal("failures older than the window are forgotten")
	}
}
