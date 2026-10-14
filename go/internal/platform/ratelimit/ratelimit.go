// Package ratelimit counts failed attempts, such as logins or join-code
// exchanges, per key in a sliding window.
package ratelimit

import (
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

// Allowed reports whether every key is under its limit at now.
func (l *Limiter) Allowed(now time.Time, keys ...string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		if len(l.recent(k, now)) >= l.max {
			return false
		}
	}
	return true
}

// Fail records a failed attempt against every key.
func (l *Limiter) Fail(now time.Time, keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		l.fails[k] = append(l.recent(k, now), now)
	}
	// Keys that went quiet would otherwise stay forever; sweep them now and
	// then, so memory is bounded by the attempts of the last window.
	if len(l.fails) > 1024 {
		for k := range l.fails {
			l.recent(k, now)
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
