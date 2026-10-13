package accounts

import (
	"sync"
	"time"
)

// limiter counts failed logins per key (an IP or an email) in a sliding
// window. It is in memory, which is enough for one control plane; several
// instances would need a shared limiter (design §5.2).
type limiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	fails  map[string][]time.Time
}

func newLimiter(max int, window time.Duration) *limiter {
	return &limiter{max: max, window: window, fails: map[string][]time.Time{}}
}

// allowed reports whether every key is under its limit at now.
func (l *limiter) allowed(now time.Time, keys ...string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		if len(l.recent(k, now)) >= l.max {
			return false
		}
	}
	return true
}

// fail records a failed attempt against every key.
func (l *limiter) fail(now time.Time, keys ...string) {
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
func (l *limiter) recent(k string, now time.Time) []time.Time {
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
