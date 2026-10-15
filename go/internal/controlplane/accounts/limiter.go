package accounts

import (
	"slices"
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

// reserve counts an attempt against every key before it is checked, and
// reports false, counting nothing, if any key is already at its limit.
// Counting first matters: a burst of parallel logins would otherwise all
// pass the check while the first ones are still hashing. A successful
// attempt is handed back with refund.
func (l *limiter) reserve(now time.Time, keys ...string) bool {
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

// refund removes the attempt that reserve counted at now, for an attempt
// that succeeded or never ran.
func (l *limiter) refund(now time.Time, keys ...string) {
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
