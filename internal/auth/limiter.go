package auth

import (
	"sync"
	"time"
)

// Limiter slows down password guessing. It counts failed sign-ins per client and, separately, across
// all clients, and refuses further attempts while either count is at its limit. Counts age out on
// their own, so nobody stays locked out for good.
//
// While a client is blocked its attempts are rejected without checking the password at all, so a
// correct guess made during a lockout reveals nothing.
type Limiter struct {
	mu        sync.Mutex
	window    time.Duration
	perClient int
	overall   int
	maxKeys   int
	now       func() time.Time

	clients map[string][]time.Time
	all     []time.Time
}

// NewLimiter allows perClient failures per client, and overall failures in total, within window.
func NewLimiter(perClient, overall int, window time.Duration) *Limiter {
	return &Limiter{
		window: window, perClient: perClient, overall: overall, maxKeys: 10_000,
		now: time.Now, clients: map[string][]time.Time{},
	}
}

// Allow reports whether key may try to sign in now. If not, retryAfter says how long until it may.
func (l *Limiter) Allow(key string) (ok bool, retryAfter time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.all = recent(l.all, now, l.window)
	hits := recent(l.clients[key], now, l.window)
	l.store(key, hits)

	if len(hits) >= l.perClient {
		retryAfter = max(retryAfter, hits[len(hits)-l.perClient].Add(l.window).Sub(now))
	}
	if len(l.all) >= l.overall {
		retryAfter = max(retryAfter, l.all[len(l.all)-l.overall].Add(l.window).Sub(now))
	}
	return retryAfter <= 0, retryAfter
}

// Fail records a failed attempt by key.
func (l *Limiter) Fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.all = append(recent(l.all, now, l.window), now)
	l.store(key, append(recent(l.clients[key], now, l.window), now))
}

// Succeed forgets key's failures, so a typo today doesn't count against a login tomorrow.
func (l *Limiter) Succeed(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.clients, key)
}

// store keeps the map small: empty entries are dropped, and if an attacker spraying addresses fills
// it, expired entries are swept out first.
func (l *Limiter) store(key string, hits []time.Time) {
	if len(hits) == 0 {
		delete(l.clients, key)
		return
	}
	if _, known := l.clients[key]; !known && len(l.clients) >= l.maxKeys {
		now := l.now()
		for k, v := range l.clients {
			if len(recent(v, now, l.window)) == 0 {
				delete(l.clients, k)
			}
		}
		if len(l.clients) >= l.maxKeys {
			return // still full of live entries: the overall limit is what protects us now
		}
	}
	l.clients[key] = hits
}

// recent drops timestamps older than window. ts is in time order.
func recent(ts []time.Time, now time.Time, window time.Duration) []time.Time {
	i := 0
	for i < len(ts) && now.Sub(ts[i]) >= window {
		i++
	}
	return ts[i:]
}
