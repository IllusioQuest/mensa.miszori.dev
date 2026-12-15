package admin

import (
	"sync"
	"time"
)

// Limits for the buttons under Manage. One refresh runs at a time anyway; these keep a script
// gone wrong, or someone who got hold of the login, from starting one after the other: the
// menus' sources could take that for an attack and block the server. Each target or photo
// fetched costs 1: everything can be fetched three times in a row, then once in 3 minutes.
const (
	fetchBurst     = 60
	fetchPerSecond = 0.1
)

// limiter is a token bucket: full at first, then refilled with time.
type limiter struct {
	mu    sync.Mutex
	spent float64 // of fetchBurst
	last  time.Time
}

// take takes n (at most fetchBurst), or returns how long until there is enough.
func (l *limiter) take(n int, now time.Time) (wait time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.spent = max(l.spent-now.Sub(l.last).Seconds()*fetchPerSecond, 0)
	l.last = now
	cost := float64(min(n, fetchBurst))
	if over := l.spent + cost - fetchBurst; over > 0 {
		return time.Duration(over / fetchPerSecond * float64(time.Second))
	}
	l.spent += cost
	return 0
}

// refusals counts the requests without a valid login. They are logged at most once a minute:
// otherwise anyone could flush the real warnings out of the list by sending many.
type refusals struct {
	mu     sync.Mutex
	logged time.Time
	since  int // refused since then
}

// add counts one, and returns how many to log now, or 0.
func (r *refusals) add(now time.Time) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.since++
	if now.Sub(r.logged) < time.Minute {
		return 0
	}
	n := r.since
	r.logged, r.since = now, 0
	return n
}
