package redisreplay

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Moustafa-Elgammal/gamewarden/internal/studiosig"
	"github.com/Moustafa-Elgammal/gamewarden/internal/studiosig/replaytest"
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
	prefix := "test:replay:" + hex.EncodeToString(b) + ":"
	t.Cleanup(func() {
		ctx := context.Background()
		iter := c.Scan(ctx, 0, prefix+"*", 200).Iterator()
		for key := range iter.Vals(ctx) {
			_ = c.Del(ctx, key).Err()
		}
	})
	return prefix
}

func TestContract(t *testing.T) {
	c := testClient(t)
	replaytest.Run(t, func(t *testing.T) studiosig.ReplayStore { return New(c, uniquePrefix(t, c)) })
}

// Two stores on one prefix stand for two gateway replicas: a pair claimed on one is refused
// on the other. That is the point of this package.
func TestReplicasShareClaims(t *testing.T) {
	c := testClient(t)
	prefix := uniquePrefix(t, c)
	a, b := New(c, prefix), New(c, prefix)
	ctx := context.Background()
	if got, err := a.Claim(ctx, "studio-a|idem-1", time.Minute); err != nil || !got {
		t.Fatalf("replica a: %v, %v", got, err)
	}
	if got, err := b.Claim(ctx, "studio-a|idem-1", time.Minute); err != nil || got {
		t.Fatalf("replica b accepted a pair replica a already accepted: %v, %v", got, err)
	}
}

// A Redis that does not answer is an error, never a silent "first": the verifier fails closed.
func TestUnreachableRedisIsAnError(t *testing.T) {
	c := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", DialTimeout: 200 * time.Millisecond, MaxRetries: -1})
	defer func() { _ = c.Close() }()
	got, err := New(c, "x:").Claim(context.Background(), "k|i", time.Minute)
	if err == nil || got {
		t.Fatalf("claim against a dead Redis = %v, %v; want false and an error", got, err)
	}
}
