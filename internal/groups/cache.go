package groups

import (
	"container/list"
	"context"
	"sync"
	"time"
)

const (
	// CacheFor is how long a replica may go on with what it read from the store.
	CacheFor = 15 * time.Second
	// CacheSize is how many players a Cache remembers. An entry is a few hundred bytes.
	CacheSize = 50_000
	// readTimeout bounds one read, so that a store that hangs refuses a call quickly.
	readTimeout = 3 * time.Second
)

// Cache remembers the answers of a Store for CacheFor, also that a player has no group. It never remembers a
// failure, and never goes on with an old answer when the store fails.
type Cache struct {
	store Store
	now   func() time.Time
	size  int

	mu      sync.Mutex
	entries map[key]*list.Element
	oldest  *list.List // of entry, by the time of reading
}

type entry struct {
	key  key
	m    Member
	read time.Time // before the store was asked
}

// NewCache builds a Cache for size players. A nil clock uses time.Now.
func NewCache(s Store, size int, now func() time.Time) *Cache {
	if now == nil {
		now = time.Now
	}
	return &Cache{store: s, now: now, size: max(size, 1), entries: map[key]*list.Element{}, oldest: list.New()}
}

// Group is the group of a player now, "" for none.
func (c *Cache) Group(ctx context.Context, tenant, player string) (string, error) {
	k, now := key{tenant, player}, c.now()
	if m, ok := c.lookup(k, now); ok {
		return m.At(now), nil
	}
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	m, err := c.store.Get(ctx, tenant, player)
	if err != nil {
		return "", err
	}
	c.keep(entry{k, m, now})
	return m.At(c.now()), nil
}

func (c *Cache) lookup(k key, now time.Time) (Member, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el := c.entries[k]
	if el == nil {
		return Member{}, false
	}
	e := el.Value.(entry)
	age := now.Sub(e.read)
	return e.m, age >= 0 && age < CacheFor // below 0 the clock was set back
}

func (c *Cache) keep(e entry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el := c.entries[e.key]; el != nil {
		if later := el.Value.(entry).read; later.After(e.read) && !c.now().Before(later) {
			return // somebody asked after this one did
		}
		c.drop(el)
	}
	for el := c.oldest.Front(); el != nil; el = c.oldest.Front() {
		if len(c.entries) < c.size && e.read.Sub(el.Value.(entry).read) < CacheFor {
			break
		}
		c.drop(el)
	}
	c.entries[e.key] = c.oldest.PushBack(e)
}

func (c *Cache) drop(el *list.Element) {
	delete(c.entries, c.oldest.Remove(el).(entry).key)
}
