// Package ratelimit counts failed attempts, such as logins or join-code
// exchanges, per key in a sliding window.
package ratelimit

import (
	"net"
	"slices"
	"sync"
	"time"
)

// Limiter counts failed attempts per key (an IP or an email) in a sliding
// window. It is in memory, which is enough for one control plane; several
// instances would need a shared limiter (design §5.2).
type Limiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	fails  map[string][]time.Time
}

// New returns a Limiter allowing fewer than max failures per key in window.
func New(max int, window time.Duration) *Limiter {
	return &Limiter{max: max, window: window, fails: map[string][]time.Time{}}
}

// Reserve counts an attempt against every key before it is checked, and
// reports false, counting nothing, if any key is already at its limit.
// Counting first matters: a burst of parallel attempts would otherwise all
// pass the check while the first ones are still being verified. An attempt
// that succeeds, or never ran, is handed back with Refund.
func (l *Limiter) Reserve(now time.Time, keys ...string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		if len(l.recent(k, now)) >= l.max {
			return false
		}
	}
	for _, k := range keys {
		l.fails[k] = append(l.fails[k], now)
	}
	// Keys that went quiet would otherwise stay forever; sweep them now and
	// then, so memory is bounded by the attempts of the last window.
	if len(l.fails) > 1024 {
		for k := range l.fails {
			l.recent(k, now)
		}
	}
	return true
}

// Refund removes the attempt that Reserve counted at now.
func (l *Limiter) Refund(now time.Time, keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		ts := l.fails[k]
		if i := slices.IndexFunc(ts, now.Equal); i >= 0 {
			ts = slices.Delete(ts, i, i+1)
		}
		if len(ts) == 0 {
			delete(l.fails, k)
		} else {
			l.fails[k] = ts
		}
	}
}

// recent drops k's attempts older than the window and returns the rest.
// Callers hold mu.
func (l *Limiter) recent(k string, now time.Time) []time.Time {
	ts := l.fails[k]
	i := 0
	for i < len(ts) && !ts[i].After(now.Add(-l.window)) {
		i++
	}
	ts = ts[i:]
	if len(ts) == 0 {
		delete(l.fails, k)
		return nil
	}
	l.fails[k] = ts
	return ts
}

// IPKey is the limiter key for a client address. An IPv6 client is keyed by
// its /64, since one host commonly holds a whole /64 and could otherwise
// rotate through addresses to reset its count.
func IPKey(ip string) string {
	if a := net.ParseIP(ip); a != nil && a.To4() == nil {
		return "ip:" + a.Mask(net.CIDRMask(64, 128)).String() + "/64"
	}
	return "ip:" + ip
}
