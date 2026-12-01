// Package redisreplay is a studiosig.ReplayStore in Redis, shared by every gateway replica
// that points at the same Redis. A claim is one SET with NX and PX: atomic, first wins, and
// Redis drops the key when its time is up.
package redisreplay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/redis/go-redis/v9"
)

// Store claims keys in Redis under a prefix.
type Store struct {
	rdb    redis.Cmdable
	prefix string
}

// New builds a Store. Use a different prefix for each verifier that keeps its own pairs
// (the studio key and the admin key), for example "gamewarden:replay:studio:".
func New(rdb redis.Cmdable, prefix string) *Store {
	return &Store{rdb: rdb, prefix: prefix}
}

func (s *Store) key(k string) string {
	sum := sha256.Sum256([]byte(k))
	return s.prefix + hex.EncodeToString(sum[:])
}

// Release implements studiosig.ReplayReleaser: it deletes the key, so a retry can claim it.
func (s *Store) Release(ctx context.Context, key string) error {
	return s.rdb.Del(ctx, s.key(key)).Err()
}

// Claim implements studiosig.ReplayStore. The key is hashed, so the Redis key has a fixed
// length whatever idempotency key a studio sends. An error is returned as is: the verifier
// fails closed.
func (s *Store) Claim(ctx context.Context, key string, ttl time.Duration) (bool, error) {
	return s.rdb.SetNX(ctx, s.key(key), 1, ttl).Result()
}
