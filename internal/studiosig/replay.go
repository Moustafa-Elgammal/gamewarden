package studiosig

import (
	"context"
	"errors"
	"sync"
	"time"
)

// ReplayStore records accepted (key id, idempotency key) pairs, so each is accepted once.
//
// Claim records key for ttl and reports whether this call was the first to claim it. It must
// be atomic across every process that shares the store: of any number of concurrent claims of
// one key, exactly one returns true. It must never forget a key before ttl, because that would
// reopen replay. An error means the store could not answer, and the Verifier fails closed.
//
// MemoryReplay is the default and protects one process. A shared store (redisreplay) protects
// every gateway replica that uses it. New stores must pass replaytest.Run.
type ReplayStore interface {
	Claim(ctx context.Context, key string, ttl time.Duration) (first bool, err error)
}

// ReplayReleaser is a ReplayStore that can forget a key it accepted. Release is for a caller
// whose action failed after the claim, so a retry of the same request can run. Never release a
// key whose action succeeded: that would reopen replay.
type ReplayReleaser interface {
	Release(ctx context.Context, key string) error
}

// ReadClaimer is a ReplayStore with limited room, a part of which it keeps for requests that change
// something. ClaimRead is Claim for a read. Both share one memory, so a key works once, whichever of
// them saw it first. Without this, a flood of reads would make the kill switch unavailable.
type ReadClaimer interface {
	ClaimRead(ctx context.Context, key string, ttl time.Duration) (first bool, err error)
}

// errReplayFull is returned by MemoryReplay at its cap. The Verifier turns every store error
// into ErrBusy.
var errReplayFull = errors.New("studiosig: replay cache full")

type replayEntry struct {
	key    string
	expiry time.Time
}

// MemoryReplay is a ReplayStore for one process. It holds at most max keys, and reads get at most three
// quarters of the room. At the cap, after dropping expired keys, Claim fails (the Verifier answers 503)
// and never evicts a key early.
type MemoryReplay struct {
	now     func() time.Time
	max     int
	mu      sync.Mutex
	seen    map[string]struct{}
	pending []replayEntry // FIFO by insertion time; with one ttl, expiry is non-decreasing
}

// NewMemoryReplay builds a MemoryReplay. max <= 0 means DefaultMaxEntries; a nil now means
// time.Now.
func NewMemoryReplay(max int, now func() time.Time) *MemoryReplay {
	if max <= 0 {
		max = DefaultMaxEntries
	}
	if now == nil {
		now = time.Now
	}
	return &MemoryReplay{now: now, max: max, seen: map[string]struct{}{}}
}

// Claim implements ReplayStore.
func (m *MemoryReplay) Claim(_ context.Context, key string, ttl time.Duration) (bool, error) {
	return m.claim(key, ttl, m.max)
}

// ClaimRead implements ReadClaimer.
func (m *MemoryReplay) ClaimRead(_ context.Context, key string, ttl time.Duration) (bool, error) {
	return m.claim(key, ttl, m.max-m.max/4)
}

func (m *MemoryReplay) claim(key string, ttl time.Duration, room int) (bool, error) {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	i := 0
	for i < len(m.pending) && !m.pending[i].expiry.After(now) {
		delete(m.seen, m.pending[i].key)
		i++
	}
	m.pending = m.pending[i:] // append reallocates as the head advances, so old slots are freed
	if _, dup := m.seen[key]; dup {
		return false, nil
	}
	if len(m.seen) >= room {
		return false, errReplayFull
	}
	m.seen[key] = struct{}{}
	m.pending = append(m.pending, replayEntry{key: key, expiry: now.Add(ttl)})
	return true, nil
}

// Release implements ReplayReleaser. The key's queue entry stays and expires as usual; deleting
// an absent key then is harmless.
func (m *MemoryReplay) Release(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.seen, key)
	return nil
}
