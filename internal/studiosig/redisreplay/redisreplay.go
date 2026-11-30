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

// Claim implements studiosig.ReplayStore. The key is hashed, so the Redis key has a fixed
// length whatever idempotency key a studio sends. An error is returned as is: the verifier
// fails closed.
func (s *Store) Claim(ctx context.Context, key string, ttl time.Duration) (bool, error) {
	sum := sha256.Sum256([]byte(key))
	return s.rdb.SetNX(ctx, s.prefix+hex.EncodeToString(sum[:]), 1, ttl).Result()
}
