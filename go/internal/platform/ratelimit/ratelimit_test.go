package ratelimit_test

import (
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ratelimit"
)

func TestLimiterCountsAttemptsPerKeyInAWindow(t *testing.T) {
	l := ratelimit.New(2, time.Minute)
	t0 := time.Date(2026, 10, 13, 9, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Second)
	if !l.Reserve(t0, "ip:a") || !l.Reserve(t1, "ip:a") {
		t.Fatal("two attempts of two must be allowed")
	}
	if l.Reserve(t1, "ip:a") {
		t.Fatal("a third attempt must be refused")
	}
	if l.Reserve(t1, "ip:b", "ip:a") {
		t.Fatal("any key at its limit must refuse")
	}
	if !l.Reserve(t1, "ip:b") {
		t.Fatal("another key is unaffected, and a refused reserve counted nothing on it")
	}
	l.Refund(t1, "ip:a")
	if !l.Reserve(t1, "ip:a") {
		t.Fatal("a refunded attempt frees its place")
	}
	if !l.Reserve(t0.Add(time.Minute+time.Second), "ip:a") {
		t.Fatal("attempts older than the window are forgotten")
	}
	l.Refund(t0.Add(time.Hour), "ip:unknown") // refunding nothing is harmless
}
