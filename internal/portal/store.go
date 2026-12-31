package portal

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"
)

// Errors a Store returns.
var (
	ErrNotFound  = errors.New("portal: not found")
	ErrExists    = errors.New("portal: already exists")
	ErrLastAdmin = errors.New("portal: the last admin cannot be removed")
)

// Identity is a person as the identity provider names them. Issuer and Subject identify the
// account. Login is for display only: an email address can change or be reassigned.
type Identity struct{ Issuer, Subject, Login string }

// Staff is one person with access to the portal.
type Staff struct {
	ID string
	Identity
	Access    Access
	Disabled  bool
	CreatedAt time.Time
}

func (s Staff) isAdmin() bool { return !s.Disabled && s.Access[AllGames] == RoleAdmin }

// Invite lets one person join. It is used once.
type Invite struct {
	Hash      string // Hash of the code in the link
	Access    Access
	CreatedBy string // staff id
	Expires   time.Time
}

// Session is one signed-in browser.
type Session struct {
	Hash     string
	StaffID  string
	Expires  time.Time // fixed at sign-in
	LastSeen time.Time
}

// Game is one game the portal manages: its gateway and the sealed admin key.
type Game struct {
	ID        string
	Name      string
	URL       string // the gateway's base URL
	KeyID     string
	SealedKey []byte
	CreatedAt time.Time
}

// LogEntry is one staff action. Detail never holds a secret.
type LogEntry struct {
	ID      int64
	Time    time.Time
	StaffID string
	Login   string // as it was at the time
	Action  string
	Game    string
	Detail  string
}

// Store keeps the portal's state. Every implementation must pass portaltest.Run.
type Store interface {
	// Bootstrap creates the first admin. ErrExists once there is any staff, disabled or not.
	Bootstrap(ctx context.Context, who Identity, now time.Time) (Staff, error)
	// CreateInvite stores an invite.
	CreateInvite(ctx context.Context, inv Invite) error
	// Redeem uses an invite up and creates the staff member, in one step. ErrNotFound for an
	// unknown, used or expired invite. ErrExists when the person is staff already, and then the
	// invite stays usable.
	Redeem(ctx context.Context, hash string, who Identity, now time.Time) (Staff, error)
	// StaffByIdentity finds a person by issuer and subject and updates the display login.
	StaffByIdentity(ctx context.Context, who Identity) (Staff, error)
	// ListStaff returns everybody, oldest first.
	ListStaff(ctx context.Context) ([]Staff, error)
	// UpdateStaff sets access and disabled. Disabling ends the person's sessions. ErrLastAdmin if
	// no active admin for AllGames would remain, also when two calls race.
	UpdateStaff(ctx context.Context, id string, access Access, disabled bool) error

	CreateSession(ctx context.Context, s Session) error
	// UseSession returns the staff member of a live session and marks it seen. ErrNotFound when it
	// is unknown, past Expires, idle for longer than idle, or its owner is disabled.
	UseSession(ctx context.Context, hash string, idle time.Duration, now time.Time) (Staff, error)
	DeleteSession(ctx context.Context, hash string) error

	// CreateGame adds a game. ErrExists when the id is taken.
	CreateGame(ctx context.Context, g Game) error
	// UpdateGame changes everything but ID and CreatedAt.
	UpdateGame(ctx context.Context, g Game) error
	// DeleteGame removes a game and every access to it, so a later game with the same id does not
	// inherit them.
	DeleteGame(ctx context.Context, id string) error
	Game(ctx context.Context, id string) (Game, error)
	// ListGames returns every game, sorted by id.
	ListGames(ctx context.Context) ([]Game, error)

	AppendLog(ctx context.Context, e LogEntry) error
	// Log returns entries newest first, those with an ID below before when it is not 0.
	Log(ctx context.Context, before int64, limit int) ([]LogEntry, error)
	// Prune deletes expired sessions and invites.
	Prune(ctx context.Context, now time.Time) error
}

// Memory is a Store for tests and demos.
type Memory struct {
	mu       sync.Mutex
	staff    []Staff
	invites  map[string]Invite
	sessions map[string]Session
	games    map[string]Game
	log      []LogEntry
}

// NewMemory returns an empty Memory.
func NewMemory() *Memory {
	return &Memory{invites: map[string]Invite{}, sessions: map[string]Session{}, games: map[string]Game{}}
}

func cloneStaff(s Staff) Staff { s.Access = maps.Clone(s.Access); return s }

func (m *Memory) find(match func(Staff) bool) int { return slices.IndexFunc(m.staff, match) }

func same(who Identity) func(Staff) bool {
	return func(s Staff) bool { return s.Issuer == who.Issuer && s.Subject == who.Subject }
}

func byID(id string) func(Staff) bool { return func(s Staff) bool { return s.ID == id } }

func (m *Memory) add(who Identity, a Access, now time.Time) Staff {
	s := Staff{ID: NewToken()[:16], Identity: who, Access: maps.Clone(a), CreatedAt: now}
	m.staff = append(m.staff, s)
	return cloneStaff(s)
}

// Bootstrap implements Store.
func (m *Memory) Bootstrap(_ context.Context, who Identity, now time.Time) (Staff, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.staff) > 0 {
		return Staff{}, ErrExists
	}
	return m.add(who, Access{AllGames: RoleAdmin}, now), nil
}

// CreateInvite implements Store.
func (m *Memory) CreateInvite(_ context.Context, inv Invite) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	inv.Access = maps.Clone(inv.Access)
	m.invites[inv.Hash] = inv
	return nil
}

// Redeem implements Store.
func (m *Memory) Redeem(_ context.Context, hash string, who Identity, now time.Time) (Staff, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inv, ok := m.invites[hash]
	if !ok || !now.Before(inv.Expires) {
		return Staff{}, ErrNotFound
	}
	if m.find(same(who)) >= 0 {
		return Staff{}, ErrExists
	}
	delete(m.invites, hash)
	return m.add(who, inv.Access, now), nil
}

// StaffByIdentity implements Store.
func (m *Memory) StaffByIdentity(_ context.Context, who Identity) (Staff, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.find(same(who))
	if i < 0 {
		return Staff{}, ErrNotFound
	}
	m.staff[i].Login = who.Login
	return cloneStaff(m.staff[i]), nil
}

// ListStaff implements Store.
func (m *Memory) ListStaff(context.Context) ([]Staff, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Staff, 0, len(m.staff))
	for _, s := range m.staff {
		out = append(out, cloneStaff(s))
	}
	return out, nil
}

// UpdateStaff implements Store.
func (m *Memory) UpdateStaff(_ context.Context, id string, access Access, disabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.find(byID(id))
	if i < 0 {
		return ErrNotFound
	}
	next := m.staff[i]
	next.Access, next.Disabled = maps.Clone(access), disabled
	others := slices.ContainsFunc(m.staff, func(s Staff) bool { return s.ID != id && s.isAdmin() })
	if !next.isAdmin() && !others {
		return ErrLastAdmin
	}
	m.staff[i] = next
	if disabled {
		maps.DeleteFunc(m.sessions, func(_ string, s Session) bool { return s.StaffID == id })
	}
	return nil
}

// CreateSession implements Store.
func (m *Memory) CreateSession(_ context.Context, s Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[s.Hash] = s
	return nil
}

// UseSession implements Store.
func (m *Memory) UseSession(_ context.Context, hash string, idle time.Duration, now time.Time) (Staff, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[hash]
	i := m.find(byID(s.StaffID))
	if !ok || i < 0 || m.staff[i].Disabled || !now.Before(s.Expires) || now.Sub(s.LastSeen) > idle {
		return Staff{}, ErrNotFound
	}
	s.LastSeen = now
	m.sessions[hash] = s
	return cloneStaff(m.staff[i]), nil
}

// DeleteSession implements Store.
func (m *Memory) DeleteSession(_ context.Context, hash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, hash)
	return nil
}

// CreateGame implements Store.
func (m *Memory) CreateGame(_ context.Context, g Game) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.games[g.ID]; ok {
		return ErrExists
	}
	g.SealedKey = slices.Clone(g.SealedKey)
	m.games[g.ID] = g
	return nil
}

// UpdateGame implements Store.
func (m *Memory) UpdateGame(_ context.Context, g Game) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.games[g.ID]
	if !ok {
		return ErrNotFound
	}
	g.CreatedAt, g.SealedKey = old.CreatedAt, slices.Clone(g.SealedKey)
	m.games[g.ID] = g
	return nil
}

// DeleteGame implements Store.
func (m *Memory) DeleteGame(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.games[id]; !ok {
		return ErrNotFound
	}
	delete(m.games, id)
	for _, s := range m.staff {
		delete(s.Access, id)
	}
	for _, inv := range m.invites {
		delete(inv.Access, id)
	}
	return nil
}

// Game implements Store.
func (m *Memory) Game(_ context.Context, id string) (Game, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.games[id]
	if !ok {
		return Game{}, ErrNotFound
	}
	g.SealedKey = slices.Clone(g.SealedKey)
	return g, nil
}

// ListGames implements Store.
func (m *Memory) ListGames(context.Context) ([]Game, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.SortedFunc(maps.Values(m.games), func(a, b Game) int { return cmp.Compare(a.ID, b.ID) }), nil
}

// AppendLog implements Store.
func (m *Memory) AppendLog(_ context.Context, e LogEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e.ID = int64(len(m.log)) + 1
	m.log = append(m.log, e)
	return nil
}

// Log implements Store.
func (m *Memory) Log(_ context.Context, before int64, limit int) ([]LogEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []LogEntry{}
	for _, e := range slices.Backward(m.log) {
		if len(out) == limit {
			break
		}
		if before == 0 || e.ID < before {
			out = append(out, e)
		}
	}
	return out, nil
}

// Prune implements Store.
func (m *Memory) Prune(_ context.Context, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	maps.DeleteFunc(m.sessions, func(_ string, s Session) bool { return !now.Before(s.Expires) })
	maps.DeleteFunc(m.invites, func(_ string, i Invite) bool { return !now.Before(i.Expires) })
	return nil
}
