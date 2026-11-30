package redislimit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Moustafa-Elgammal/gamewarden/internal/auth"
	"github.com/Moustafa-Elgammal/gamewarden/internal/auth/limittest"
)

// These tests need a real Redis: docker compose run --rm dev make test starts one and sets
// GAMEWARDEN_TEST_REDIS_ADDR. Without it they skip.
func testClient(t *testing.T) *redis.Client {
	t.Helper()
	addr := os.Getenv("GAMEWARDEN_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("GAMEWARDEN_TEST_REDIS_ADDR not set; run through docker compose run --rm dev")
	}
	c := redis.NewClient(&redis.Options{Addr: addr})
	t.Cleanup(func() { _ = c.Close() })
	if err := c.Ping(context.Background()).Err(); err != nil {
		t.Fatalf("redis not reachable at %s: %v", addr, err)
	}
	return c
}

func uniquePrefix(t *testing.T, c *redis.Client) string {
	t.Helper()
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	prefix := "test:limit:" + hex.EncodeToString(b) + ":"
	t.Cleanup(func() {
		ctx := context.Background()
		for key := range c.Scan(ctx, 0, prefix+"*", 200).Iterator().Vals(ctx) {
			_ = c.Del(ctx, key).Err()
		}
	})
	return prefix
}

func TestContract(t *testing.T) {
	c := testClient(t)
	limittest.Run(t, func(t *testing.T, max int, window time.Duration) auth.RateLimiter {
		return New(c, uniquePrefix(t, c), max, window)
	})
}

// Two limiters on one prefix stand for two gateway replicas: together they grant one budget.
func TestReplicasShareOneBudget(t *testing.T) {
	c := testClient(t)
	prefix := uniquePrefix(t, c)
	a, b := New(c, prefix, 4, time.Minute), New(c, prefix, 4, time.Minute)
	ctx := context.Background()
	allowed := 0
	for i := 0; i < 10; i++ {
		l := a
		if i%2 == 1 {
			l = b
		}
		if ok, _, err := l.Allow(ctx, "198.51.100.7"); err != nil {
			t.Fatal(err)
		} else if ok {
			allowed++
		}
	}
	if allowed != 4 {
		t.Fatalf("two replicas allowed %d attempts in total, want 4", allowed)
	}
}

// A Redis that does not answer is an error, never a silent "allowed".
func TestUnreachableRedisIsAnError(t *testing.T) {
	c := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", DialTimeout: 200 * time.Millisecond, MaxRetries: -1})
	defer func() { _ = c.Close() }()
	ok, _, err := New(c, "x:", 10, time.Minute).Allow(context.Background(), "k")
	if err == nil || ok {
		t.Fatalf("allow against a dead Redis = %v, %v; want false and an error", ok, err)
	}
}
