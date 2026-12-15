// Package ratelimit has per-key token buckets and a login lockout, both on an injected clock.
package ratelimit

import (
	"sync"
	"time"

	"golang.org/x/time/rate"

	"soloist-hub/internal/clock"
)

const (
	idleAfter = 10 * time.Minute // forget keys unused this long…
	sweepAt   = 1024             // …checked whenever the map grows past this many keys
)

// Limiter is a set of token buckets, one per key (identity or IP).
type Limiter struct {
	clock clock.Clock
	every rate.Limit
	burst int

	mu   sync.Mutex
	keys map[string]*bucket
}

type bucket struct {
	lim  *rate.Limiter
	seen time.Time
}

// New allows perMinute events per key on average, with bursts of up to burst.
func New(c clock.Clock, perMinute, burst int) *Limiter {
	return &Limiter{clock: c, every: rate.Limit(float64(perMinute) / 60), burst: burst, keys: map[string]*bucket{}}
}

// Allow takes one token for key. If none is left it returns false and how long to wait.
func (l *Limiter) Allow(key string) (bool, time.Duration) {
	now := l.clock.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.keys[key]
	if b == nil {
		if len(l.keys) >= sweepAt {
			for k, old := range l.keys {
				if now.Sub(old.seen) > idleAfter {
					delete(l.keys, k)
				}
			}
		}
		b = &bucket{lim: rate.NewLimiter(l.every, l.burst)}
		l.keys[key] = b
	}
	b.seen = now
	r := b.lim.ReserveN(now, 1)
	if d := r.DelayFrom(now); d > 0 {
		r.CancelAt(now)
		return false, d
	}
	return true, 0
}

// Lockout throttles failed logins per IP: after the failure budget (perMinute, burst) is
// spent the IP is locked out for 1 minute, doubling on every further lockout up to an hour.
// A successful login resets the doubling.
type Lockout struct {
	clock    clock.Clock
	failures *Limiter

	mu      sync.Mutex
	strikes map[string]strike
}

type strike struct {
	n     int
	until time.Time
}

// NewLockout returns a lockout allowing perMinute failures (burst) per IP.
func NewLockout(c clock.Clock, perMinute, burst int) *Lockout {
	return &Lockout{clock: c, failures: New(c, perMinute, burst), strikes: map[string]strike{}}
}

// Blocked reports whether ip is locked out, and for how long.
func (l *Lockout) Blocked(ip string) (bool, time.Duration) {
	now := l.clock.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.strikes[ip]
	if now.Before(s.until) {
		return true, s.until.Sub(now)
	}
	return false, 0
}

// Fail records a failed login from ip.
func (l *Lockout) Fail(ip string) {
	if ok, _ := l.failures.Allow(ip); ok {
		return
	}
	now := l.clock.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.strikes[ip]
	if now.Before(s.until) {
		return // already locked out
	}
	if len(l.strikes) >= sweepAt {
		for k, old := range l.strikes {
			if now.Sub(old.until) > time.Hour {
				delete(l.strikes, k)
			}
		}
	}
	s.n++
	s.until = now.Add(min(time.Minute<<min(s.n-1, 6), time.Hour))
	l.strikes[ip] = s
}

// Success clears ip's lockout history.
func (l *Lockout) Success(ip string) {
	l.mu.Lock()
	delete(l.strikes, ip)
	l.mu.Unlock()
}
