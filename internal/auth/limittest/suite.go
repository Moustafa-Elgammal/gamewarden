// Package limittest is the behavior contract every auth.RateLimiter must pass. The in-memory
// limiter and the Redis limiter run the same suite.
package limittest

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/auth"
)

// Factory builds a fresh limiter allowing max attempts per key per window. Limiters built for
// one test share no keys with others. The suite uses real time with short windows, because a
// shared limiter keeps its own clock.
type Factory func(t *testing.T, max int, window time.Duration) auth.RateLimiter

// Run runs the contract.
func Run(t *testing.T, newLimiter Factory) {
	ctx := context.Background()

	t.Run("max attempts pass, the next is refused with a retry inside the window", func(t *testing.T) {
		l := newLimiter(t, 3, time.Minute)
		for i := 0; i < 3; i++ {
			if ok, _, err := l.Allow(ctx, "198.51.100.1"); err != nil || !ok {
				t.Fatalf("attempt %d = %v, %v; want allowed", i, ok, err)
			}
		}
		ok, retry, err := l.Allow(ctx, "198.51.100.1")
		if err != nil || ok {
			t.Fatalf("attempt 4 = %v, %v; want refused", ok, err)
		}
		if retry <= 0 || retry > time.Minute {
			t.Fatalf("retry = %v, want in (0, 1m]", retry)
		}
	})

	t.Run("keys are counted apart", func(t *testing.T) {
		l := newLimiter(t, 1, time.Minute)
		for _, k := range []string{"198.51.100.1", "198.51.100.2", "2001:db8::1"} {
			if ok, _, err := l.Allow(ctx, k); err != nil || !ok {
				t.Fatalf("first attempt for %s = %v, %v", k, ok, err)
			}
		}
	})

	t.Run("attempts leave the window", func(t *testing.T) {
		window := 500 * time.Millisecond
		l := newLimiter(t, 1, window)
		if ok, _, _ := l.Allow(ctx, "k"); !ok {
			t.Fatal("first attempt refused")
		}
		if ok, _, _ := l.Allow(ctx, "k"); ok {
			t.Fatal("second attempt inside the window allowed")
		}
		time.Sleep(window + 300*time.Millisecond)
		if ok, _, err := l.Allow(ctx, "k"); err != nil || !ok {
			t.Fatalf("attempt after the window = %v, %v; want allowed", ok, err)
		}
	})

	t.Run("concurrent attempts never exceed the budget", func(t *testing.T) {
		l := newLimiter(t, 5, time.Minute)
		var allowed atomic.Int32
		var wg sync.WaitGroup
		for i := 0; i < 40; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ok, _, err := l.Allow(ctx, "burst")
				if err != nil {
					t.Errorf("allow: %v", err)
				}
				if ok {
					allowed.Add(1)
				}
			}()
		}
		wg.Wait()
		if n := allowed.Load(); n != 5 {
			t.Fatalf("%d of 40 concurrent attempts allowed, want exactly 5", n)
		}
	})
}
