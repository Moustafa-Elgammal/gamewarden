package auth

import (
	"context"
	"sort"
	"sync"
	"time"
)

// Memory is an in-process Store for tests and single-process use.
type Memory struct {
	// ClientGrace is how long a client without a grant stays live. Zero means
	// DefaultClientGrace. Set it before the store is used.
	ClientGrace time.Duration

	mu      sync.Mutex
	now     func() time.Time
	clients map[string]Client
	codes   map[string]*codeEntry
	grants  map[string]*grantEntry
	access  map[string]tokenEntry
	refresh map[string]*refreshEntry
	tickets map[string]*ticketEntry
}

type ticketEntry struct {
	tenant, player string
	expires        time.Time
	used           bool
}

type codeEntry struct {
	Code
	used bool
}

type grantEntry struct {
	Grant
	revoked   bool
	revokedAt time.Time
}

type tokenEntry struct {
	grantID string
	expires time.Time
}

type refreshEntry struct {
	grantID string
	expires time.Time
	rotated bool
}

// NewMemory builds a Memory store. A nil clock uses time.Now.
func NewMemory(now func() time.Time) *Memory {
	if now == nil {
		now = time.Now
	}
	return &Memory{now: now, clients: map[string]Client{}, codes: map[string]*codeEntry{},
		grants: map[string]*grantEntry{}, access: map[string]tokenEntry{}, refresh: map[string]*refreshEntry{}, tickets: map[string]*ticketEntry{}}
}

// PutTicket implements Store.
func (m *Memory) PutTicket(_ context.Context, hash, tenant, player string, expires time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tickets[hash] = &ticketEntry{tenant: tenant, player: player, expires: expires}
	return nil
}

// TakeTicket implements Store.
func (m *Memory) TakeTicket(_ context.Context, hash string) (string, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.tickets[hash]
	if !ok || e.used || !m.now().Before(e.expires) {
		return "", "", ErrNotFound
	}
	e.used = true
	return e.tenant, e.player, nil
}

// RegisterClient implements Store.
func (m *Memory) RegisterClient(_ context.Context, c Client) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c.CreatedAt.IsZero() {
		c.CreatedAt = m.now()
	}
	m.clients[c.ID] = c
	return nil
}

// RegisterClientCapped implements Store. The mutex makes the count and the insert one step.
func (m *Memory) RegisterClientCapped(_ context.Context, c Client, limit int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if limit > 0 && m.liveClients() >= limit {
		return ErrClientCap
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = m.now()
	}
	m.clients[c.ID] = c
	return nil
}

// CountLiveClients implements Store.
func (m *Memory) CountLiveClients(_ context.Context) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.liveClients(), nil
}

func (m *Memory) grace() time.Duration {
	if m.ClientGrace > 0 {
		return m.ClientGrace
	}
	return DefaultClientGrace
}

// liveClients counts live clients. The caller holds mu.
func (m *Memory) liveClients() int {
	granted := m.grantedClients()
	since := m.now().Add(-m.grace())
	n := 0
	for id, c := range m.clients {
		if granted[id] || c.CreatedAt.After(since) {
			n++
		}
	}
	return n
}

// grantedClients is the set of client ids with an active grant. The caller holds mu.
func (m *Memory) grantedClients() map[string]bool {
	out := map[string]bool{}
	for _, g := range m.grants {
		if !g.revoked {
			out[g.ClientID] = true
		}
	}
	return out
}

// Client implements Store.
func (m *Memory) Client(_ context.Context, id string) (Client, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.clients[id]
	if !ok {
		return Client{}, ErrNotFound
	}
	return c, nil
}

// PutCode implements Store.
func (m *Memory) PutCode(_ context.Context, c Code) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.codes[c.Hash] = &codeEntry{Code: c}
	return nil
}

// TakeCode implements Store.
func (m *Memory) TakeCode(_ context.Context, hash string) (Code, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.codes[hash]
	if !ok || e.used || !m.now().Before(e.Expires) {
		return Code{}, ErrNotFound
	}
	e.used = true
	return e.Code, nil
}

// UpsertGrant implements Store.
func (m *Memory) UpsertGrant(_ context.Context, g Grant) (Grant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.grants {
		if !e.revoked && e.Tenant == g.Tenant && e.Player == g.Player && e.ClientID == g.ClientID && e.Resource == g.Resource {
			e.Scope = g.Scope
			return e.Grant, nil
		}
	}
	if g.ID == "" {
		g.ID = NewID()
	}
	if g.CreatedAt.IsZero() {
		g.CreatedAt = m.now()
	}
	m.grants[g.ID] = &grantEntry{Grant: g}
	return g, nil
}

// Grants implements Store.
func (m *Memory) Grants(_ context.Context, tenant, player string) ([]Grant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Grant
	for _, e := range m.grants {
		if !e.revoked && e.Tenant == tenant && e.Player == player {
			out = append(out, e.Grant)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// RevokeGrant implements Store.
func (m *Memory) RevokeGrant(_ context.Context, tenant, player, grantID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.grants[grantID]
	if !ok || e.revoked || e.Tenant != tenant || e.Player != player {
		return ErrNotFound
	}
	e.revoked, e.revokedAt = true, m.now()
	return nil
}

// PutAccess implements Store.
func (m *Memory) PutAccess(_ context.Context, hash, grantID string, expires time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.access[hash] = tokenEntry{grantID, expires}
	return nil
}

func (m *Memory) liveGrant(id string) (Grant, bool) {
	e, ok := m.grants[id]
	if !ok || e.revoked {
		return Grant{}, false
	}
	return e.Grant, true
}

// Access implements Store.
func (m *Memory) Access(_ context.Context, hash string) (Grant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.access[hash]
	if !ok || !m.now().Before(t.expires) {
		return Grant{}, ErrNotFound
	}
	g, ok := m.liveGrant(t.grantID)
	if !ok {
		return Grant{}, ErrNotFound
	}
	return g, nil
}

// PutRefresh implements Store.
func (m *Memory) PutRefresh(_ context.Context, hash, grantID string, expires time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.refresh[hash] = &refreshEntry{grantID: grantID, expires: expires}
	return nil
}

// RotateRefresh implements Store.
func (m *Memory) RotateRefresh(_ context.Context, oldHash, newHash string, newExpires time.Time) (Grant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.refresh[oldHash]
	if !ok {
		return Grant{}, ErrNotFound
	}
	g, live := m.liveGrant(r.grantID)
	if !live {
		return Grant{}, ErrNotFound
	}
	if r.rotated {
		e := m.grants[r.grantID] // a stolen token was replayed: kill the grant
		e.revoked, e.revokedAt = true, m.now()
		return Grant{}, ErrReuse
	}
	if !m.now().Before(r.expires) {
		return Grant{}, ErrNotFound
	}
	r.rotated = true
	m.refresh[newHash] = &refreshEntry{grantID: r.grantID, expires: newExpires}
	return g, nil
}

// Prune implements Store, with the same rules as the Postgres store.
func (m *Memory) Prune(_ context.Context) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	var n int64
	for h, t := range m.tickets {
		if !now.Before(t.expires) {
			delete(m.tickets, h)
			n++
		}
	}
	for h, c := range m.codes {
		if !now.Before(c.Expires) {
			delete(m.codes, h)
			n++
		}
	}
	for h, t := range m.access {
		if !now.Before(t.expires) {
			delete(m.access, h)
			n++
		}
	}
	for h, t := range m.refresh {
		if !now.Before(t.expires) {
			delete(m.refresh, h)
			n++
		}
	}
	old := now.Add(-RevokedRetention)
	for id, g := range m.grants {
		if g.revoked && !g.revokedAt.After(old) {
			delete(m.grants, id)
			n++
			// Tokens go with the grant, like ON DELETE CASCADE. They are not counted, as in Postgres.
			for h, t := range m.access {
				if t.grantID == id {
					delete(m.access, h)
				}
			}
			for h, t := range m.refresh {
				if t.grantID == id {
					delete(m.refresh, h)
				}
			}
		}
	}
	granted := m.grantedClients()
	since := now.Add(-m.grace())
	for id, c := range m.clients {
		if granted[id] || c.CreatedAt.After(since) {
			continue
		}
		delete(m.clients, id)
		n++
		for h, code := range m.codes {
			if code.ClientID == id {
				delete(m.codes, h)
				n++
			}
		}
	}
	return n, nil
}
