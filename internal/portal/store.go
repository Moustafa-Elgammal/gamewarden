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
	ErrStale     = errors.New("portal: changed by somebody else meanwhile")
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
	// Approval makes publishing need a second person: nobody who edited a draft may publish it.
	Approval  bool
	CreatedAt time.Time
}

// States of a Change. Only a draft can still be edited or published.
const (
	Draft     = "draft"
	Published = "published"
	Discarded = "discarded"
)

// Change is a new manifest for a game, kept here until somebody publishes it to the gateway.
type Change struct {
	ID    string
	Game  string
	Title string
	State string
	Rev   int    // counts the edits, from 1
	Doc   []byte // the whole manifest as canonical JSON. Empty in lists.
	SHA   string // as the gateway computes it
	Tools int
	Base  int64 // the version that was live when the draft was made or last compared
	// Editors are the staff ids of everybody who shaped the draft.
	Editors   []string
	Author    string // login of the person who made it
	UpdatedBy string // login of the last person who changed it, its text or its state
	Version   int64  // the gateway's version id once published
	CreatedAt time.Time
	UpdatedAt time.Time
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
	// DeleteGame removes a game with its changes and every access to it, so a later game with the
	// same id does not inherit them.
	DeleteGame(ctx context.Context, id string) error
	Game(ctx context.Context, id string) (Game, error)
	// ListGames returns every game, sorted by id.
	ListGames(ctx context.Context) ([]Game, error)

	// CreateChange stores a new draft. ErrNotFound when the game is gone.
	CreateChange(ctx context.Context, c Change) error
	Change(ctx context.Context, game, id string) (Change, error)
	// ListChanges returns a game's drafts and what became of older ones, last updated first,
	// without their documents.
	ListChanges(ctx context.Context, game string, limit int) ([]Change, error)
	// UpdateChange replaces a draft and adds one to its Rev. c.Rev is the revision the caller has
	// seen: ErrStale when it is no longer the current one, or when the change is not a draft now.
	// ID, Game, Author and CreatedAt stay.
	UpdateChange(ctx context.Context, c Change) error
	// Exclusive runs fn while no other Exclusive call for the same game runs, on any replica.
	Exclusive(ctx context.Context, game string, fn func(context.Context) error) error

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
	changes  []Change
	log      []LogEntry

	publishing sync.Mutex // one for all games is enough for tests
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
	m.changes = slices.DeleteFunc(m.changes, func(c Change) bool { return c.Game == id })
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

func cloneChange(c Change) Change {
	c.Doc, c.Editors = slices.Clone(c.Doc), slices.Clone(c.Editors)
	return c
}

// CreateChange implements Store.
func (m *Memory) CreateChange(_ context.Context, c Change) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.games[c.Game]; !ok {
		return ErrNotFound
	}
	m.changes = append(m.changes, cloneChange(c))
	return nil
}

func (m *Memory) change(game, id string) int {
	return slices.IndexFunc(m.changes, func(c Change) bool { return c.Game == game && c.ID == id })
}

// Change implements Store.
func (m *Memory) Change(_ context.Context, game, id string) (Change, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.change(game, id)
	if i < 0 {
		return Change{}, ErrNotFound
	}
	return cloneChange(m.changes[i]), nil
}

// ListChanges implements Store.
func (m *Memory) ListChanges(_ context.Context, game string, limit int) ([]Change, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Change{}
	for _, c := range m.changes {
		if c.Game == game {
			c = cloneChange(c)
			c.Doc = nil
			out = append(out, c)
		}
	}
	slices.SortStableFunc(out, func(a, b Change) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	return out[:min(limit, len(out))], nil
}

// UpdateChange implements Store.
func (m *Memory) UpdateChange(_ context.Context, c Change) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.change(c.Game, c.ID)
	if i < 0 {
		return ErrNotFound
	}
	old := m.changes[i]
	if old.Rev != c.Rev || old.State != Draft {
		return ErrStale
	}
	c = cloneChange(c)
	c.Rev++
	c.Author, c.CreatedAt = old.Author, old.CreatedAt
	m.changes[i] = c
	return nil
}

// Exclusive implements Store.
func (m *Memory) Exclusive(ctx context.Context, _ string, fn func(context.Context) error) error {
	m.publishing.Lock()
	defer m.publishing.Unlock()
	return fn(ctx)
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
