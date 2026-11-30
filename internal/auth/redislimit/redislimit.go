// Package redislimit is an auth.RateLimiter in Redis, shared by every gateway replica on the same
// Redis, so N replicas grant one budget, not N. Each key is a sorted set of attempt times. One Lua
// script drops the attempts that left the window, counts the rest and records the new one, so it
// is atomic, and it reads the time from Redis, so replicas with slightly different clocks agree.
package redislimit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"time"

	"github.com/redis/go-redis/v9"
)

// KEYS[1] the set; ARGV[1] window in microseconds; ARGV[2] max; ARGV[3] a unique member suffix.
// Returns {allowed (1 or 0), retry in microseconds}.
var allowScript = redis.NewScript(`
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000000 + tonumber(t[2])
local window = tonumber(ARGV[1])
local max = tonumber(ARGV[2])
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now - window)
local n = redis.call('ZCARD', KEYS[1])
if n >= max then
  local oldest = redis.call('ZRANGE', KEYS[1], 0, 0, 'WITHSCORES')
  local retry = tonumber(oldest[2]) + window - now
  if retry < 0 then retry = 0 end
  return {0, retry}
end
redis.call('ZADD', KEYS[1], now, now .. '-' .. ARGV[3])
redis.call('PEXPIRE', KEYS[1], math.ceil(window / 1000))
return {1, 0}
`)

// Limiter allows max attempts per key in each window, counted in Redis.
type Limiter struct {
	rdb    redis.Scripter
	prefix string
	max    int
	window time.Duration
}

// New builds a Limiter. Give each limit its own prefix, for example
// "gamewarden:limit:attempts:" and "gamewarden:limit:register:".
func New(rdb redis.Scripter, prefix string, max int, window time.Duration) *Limiter {
	return &Limiter{rdb: rdb, prefix: prefix, max: max, window: window}
}

// Allow implements auth.RateLimiter. A Redis error is returned as is: the caller fails closed.
func (l *Limiter) Allow(ctx context.Context, key string) (bool, time.Duration, error) {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	res, err := allowScript.Run(ctx, l.rdb, []string{l.prefix + key},
		l.window.Microseconds(), l.max, hex.EncodeToString(b)).Int64Slice()
	if err != nil {
		return false, 0, err
	}
	return res[0] == 1, time.Duration(res[1]) * time.Microsecond, nil
}
