package auth

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// AttemptsPerMinute is how many link code or sign-in attempts one client address may make in a
// minute, on every replica together when the limiter is shared.
const AttemptsPerMinute = 10

// RateLimiter counts attempts per key (a client address) in a sliding window. Allow records the
// attempt and reports whether it is within the budget; when it is not, retry says how long until
// the oldest counted attempt leaves the window. Every attempt counts, allowed or not. An error
// means the limiter could not answer: callers fail closed (503), never open.
//
// MemoryLimiter counts in one process. redislimit counts across every replica that shares a
// Redis. New limiters must pass limittest.Run.
type RateLimiter interface {
	Allow(ctx context.Context, key string) (ok bool, retry time.Duration, err error)
}

// MemoryLimiter is a RateLimiter for one process.
type MemoryLimiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	now    func() time.Time
	hits   map[string][]time.Time
}

// NewMemoryLimiter allows max attempts per key in each window. A nil now means time.Now.
func NewMemoryLimiter(max int, window time.Duration, now func() time.Time) *MemoryLimiter {
	if now == nil {
		now = time.Now
	}
	return &MemoryLimiter{max: max, window: window, now: now, hits: map[string][]time.Time{}}
}

// Allow implements RateLimiter.
func (l *MemoryLimiter) Allow(_ context.Context, key string) (bool, time.Duration, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	kept := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if now.Sub(t) < l.window {
			kept = append(kept, t)
		}
	}
	if len(kept) >= l.max {
		l.hits[key] = kept
		return false, kept[0].Add(l.window).Sub(now), nil
	}
	l.hits[key] = append(kept, now)
	if len(l.hits) > 10000 { // bound memory: drop idle keys
		for k, v := range l.hits {
			if len(v) == 0 || now.Sub(v[len(v)-1]) >= l.window {
				delete(l.hits, k)
			}
		}
	}
	return true, 0, nil
}

// limiterTimeout bounds one call to a shared limiter, so a slow store fails closed quickly.
const limiterTimeout = 2 * time.Second

// attempt counts one link code or sign-in attempt from this client. It returns 0 when the attempt
// may go ahead, else the status and the message to show: 429 over the budget (with Retry-After
// set), 503 when the limiter cannot answer.
func (s *Server) attempt(w http.ResponseWriter, r *http.Request) (int, string) {
	ctx, cancel := context.WithTimeout(r.Context(), limiterTimeout)
	defer cancel()
	ok, wait, err := s.attempts.Allow(ctx, s.clientAddr(r))
	switch {
	case err != nil:
		w.Header().Set("Retry-After", "5")
		return http.StatusServiceUnavailable, "Linking is unavailable for a moment. Try again shortly."
	case !ok:
		w.Header().Set("Retry-After", retryAfter(wait))
		return http.StatusTooManyRequests, "Too many attempts. Wait a minute and try again."
	}
	return 0, ""
}

// retryAfter renders a wait as whole seconds for Retry-After, at least 1.
func retryAfter(wait time.Duration) string {
	return strconv.Itoa(max(1, int((wait+time.Second-1)/time.Second)))
}

// Over reports, without counting anything, whether key has used its whole budget in the current
// window, and how long until the oldest attempt leaves it. Callers that count only failures
// (Allow after a failure) check Over before doing the work.
func (l *MemoryLimiter) Over(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	n := 0
	var oldest time.Time
	for _, t := range l.hits[key] {
		if now.Sub(t) < l.window {
			if n == 0 {
				oldest = t
			}
			n++
		}
	}
	if n < l.max {
		return false, 0
	}
	return true, oldest.Add(l.window).Sub(now)
}
