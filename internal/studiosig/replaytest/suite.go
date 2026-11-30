// Package replaytest is the behavior contract every studiosig.ReplayStore must pass. The
// in-memory store and the Redis store run the same suite, so "a shared store refuses replays
// like the in-memory one" is a test, not a promise.
package replaytest

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/studiosig"
)

// Factory builds a fresh, empty store. Stores built for one test share no keys with others.
// The suite uses real time with short TTLs, because a shared store keeps its own clock.
type Factory func(t *testing.T) studiosig.ReplayStore

// Run runs the contract against stores built by newStore.
func Run(t *testing.T, newStore Factory) {
	ctx := context.Background()

	t.Run("first claim wins, a repeat loses", func(t *testing.T) {
		s := newStore(t)
		for i, want := range []bool{true, false, false} {
			got, err := s.Claim(ctx, "k1|idem-1", time.Minute)
			if err != nil || got != want {
				t.Fatalf("claim %d = %v, %v; want %v, nil", i, got, err, want)
			}
		}
	})

	t.Run("keys are independent", func(t *testing.T) {
		s := newStore(t)
		for _, k := range []string{"k1|a", "k1|b", "k2|a"} {
			if got, err := s.Claim(ctx, k, time.Minute); err != nil || !got {
				t.Fatalf("claim %q = %v, %v; want true", k, got, err)
			}
		}
	})

	t.Run("a key is held for the ttl and can be claimed after it", func(t *testing.T) {
		s := newStore(t)
		ttl := 400 * time.Millisecond
		if got, err := s.Claim(ctx, "k1|ttl", ttl); err != nil || !got {
			t.Fatalf("first claim = %v, %v", got, err)
		}
		time.Sleep(ttl / 4)
		if got, err := s.Claim(ctx, "k1|ttl", ttl); err != nil || got {
			t.Fatalf("claim inside the ttl = %v, %v; want false", got, err)
		}
		time.Sleep(ttl + 300*time.Millisecond)
		if got, err := s.Claim(ctx, "k1|ttl", ttl); err != nil || !got {
			t.Fatalf("claim after the ttl = %v, %v; want true", got, err)
		}
	})

	t.Run("concurrent claims of one key: exactly one wins", func(t *testing.T) {
		s := newStore(t)
		for round := 0; round < 5; round++ {
			key := fmt.Sprintf("k1|race-%d", round)
			var wins atomic.Int32
			var wg sync.WaitGroup
			for i := 0; i < 32; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					got, err := s.Claim(ctx, key, time.Minute)
					if err != nil {
						t.Errorf("claim: %v", err)
					}
					if got {
						wins.Add(1)
					}
				}()
			}
			wg.Wait()
			if n := wins.Load(); n != 1 {
				t.Fatalf("round %d: %d claims won, want exactly 1", round, n)
			}
		}
	})
}
