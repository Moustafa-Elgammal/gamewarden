// Package groups knows which group a player is in. Only the studio's server says so, in requests that it signs
// (Handler). A tool may have other limits for a group, see core.Tool.CapsAt.
package groups

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Member is a player in a group. The zero Group is none, and the zero Until is without an end.
type Member struct {
	Player, Group string
	Until         time.Time
}

// At is the group at a time, which ends at Until.
func (m Member) At(now time.Time) string {
	if !m.Until.IsZero() && !now.Before(m.Until) {
		return ""
	}
	return m.Group
}

// Store keeps the groups of players. A player is in one group at most. Implementations must pass
// groupstest.Run.
type Store interface {
	// Set puts players into group until a time, or without an end when until is zero. An empty group takes
	// them out. All of them are changed or none. A player may be named twice.
	Set(ctx context.Context, tenant, group string, until time.Time, players []string) error
	// Get returns the player with a zero Group and Until when the player is in none, or not any more.
	Get(ctx context.Context, tenant, player string) (Member, error)
	// Prune deletes the members whose Until is over at now, and returns how many. It is never needed for Get.
	Prune(ctx context.Context, now time.Time) (int64, error)
}

// ErrUnavailable is the answer of Unavailable.
var ErrUnavailable = errors.New("groups of players need Postgres (--postgres-url)")

// Unavailable is a Store that always fails. A gateway without Postgres has it: a group kept in one process
// would be unknown to the others and after a restart, and a player would silently get other limits.
type Unavailable struct{}

// Set implements Store.
func (Unavailable) Set(context.Context, string, string, time.Time, []string) error {
	return ErrUnavailable
}

// Get implements Store.
func (Unavailable) Get(context.Context, string, string) (Member, error) {
	return Member{}, ErrUnavailable
}

// Prune implements Store. There is nothing to delete.
func (Unavailable) Prune(context.Context, time.Time) (int64, error) { return 0, nil }

type key struct{ tenant, player string }

// Memory is a Store for one process. A restart forgets it.
type Memory struct {
	mu      sync.Mutex
	now     func() time.Time
	members map[key]Member
}

// NewMemory builds a Memory. A nil clock uses time.Now.
func NewMemory(now func() time.Time) *Memory {
	if now == nil {
		now = time.Now
	}
	return &Memory{now: now, members: map[key]Member{}}
}

// Set implements Store.
func (m *Memory) Set(_ context.Context, tenant, group string, until time.Time, players []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range players {
		if group == "" {
			delete(m.members, key{tenant, p})
		} else {
			m.members[key{tenant, p}] = Member{Player: p, Group: group, Until: until}
		}
	}
	return nil
}

// Get implements Store.
func (m *Memory) Get(_ context.Context, tenant, player string) (Member, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if got := m.members[key{tenant, player}]; got.At(m.now()) != "" {
		return got, nil
	}
	return Member{Player: player}, nil
}

// Prune implements Store.
func (m *Memory) Prune(_ context.Context, now time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := int64(0)
	for k, v := range m.members {
		if v.At(now) == "" {
			delete(m.members, k)
			n++
		}
	}
	return n, nil
}
