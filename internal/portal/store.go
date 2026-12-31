package portal

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/turns"
)

// Errors a Store returns.
var (
	ErrNotFound  = errors.New("portal: not found")
	ErrExists    = errors.New("portal: already exists")
	ErrLastAdmin = errors.New("portal: the last admin cannot be removed")
	ErrLocked    = errors.New("portal: too many wrong tries")
	ErrInUse     = errors.New("portal: still in use")
	ErrStale     = errors.New("portal: changed by somebody else meanwhile")
	ErrAbove     = errors.New("portal: more than the person who asks may give or change")
	ErrOldKey    = errors.New("portal: the value is encrypted with a key that may not write any more")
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
	// Roles are the studio's own roles. The server fills them in for the person who asks. Stores
	// leave them empty.
	Roles Roles
}

// LocalIssuer is the Issuer of accounts with a password here. An identity provider's issuer is a
// URL, so the two never meet. Their Subject and Login are the email address in lower case.
const LocalIssuer = "local"

// Local reports whether the person signs in with a password.
func (s Staff) Local() bool { return s.Issuer == LocalIssuer }

// Credential is what a local account signs in with.
type Credential struct {
	Password string   // from hashPassword
	Secret   []byte   // of the authenticator app, sealed
	Step     int64    // the last used time step: a code works once
	Recovery []string // hashes of the recovery codes left
}

// Login is a local account while it signs in.
type Login struct {
	Staff
	Credential
}

// Proof says what a sign-in used up. A store accepts it once, and only while the password is still
// the one that was checked.
type Proof struct {
	StaffID  string
	Password string // the stored hash that matched
	Step     int64  // the authenticator code's time step, or 0 when Recovery is set
	Recovery string // hash of a recovery code
}

// Wrong tries before a local account is locked, and for how long.
const (
	MaxTries = 5
	LockTime = 15 * time.Minute
)

func (s Staff) isAdmin() bool { return !s.Disabled && s.Access[AllGames] == RoleAdmin }

// Invite lets one person join. It is used once.
type Invite struct {
	Hash      string // Hash of the code in the link
	Access    Access
	CreatedBy string // staff id, or Operator
	Expires   time.Time
}

// Reset is an open link that resets a local account.
type Reset struct {
	StaffID, CreatedBy string // staff ids. CreatedBy can be Operator
	Expires            time.Time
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
	// cred is set for a local account.
	Bootstrap(ctx context.Context, who Identity, cred *Credential, now time.Time) (Staff, error)
	// CreateInvite stores an invite. ErrNotFound when it gives a role that does not exist.
	CreateInvite(ctx context.Context, inv Invite) error
	// Redeem uses an invite up and creates the staff member, in one step. ErrNotFound for an
	// unknown, used or expired invite. ErrExists when the person is staff already, and then the
	// invite stays usable.
	Redeem(ctx context.Context, hash string, who Identity, cred *Credential, now time.Time) (Staff, error)
	// StaffByIdentity finds a person by issuer and subject and updates the display login.
	StaffByIdentity(ctx context.Context, who Identity) (Staff, error)
	// ListStaff returns everybody, oldest first.
	ListStaff(ctx context.Context) ([]Staff, error)
	// UpdateStaff sets access and disabled. by is the staff id of who does it, or Operator: ErrAbove
	// unless they may still give the old and the new access (see Staff.MayStillGive). Disabling, and
	// ending that, ends the person's sessions. ErrLastAdmin if no active admin for AllGames would
	// remain. All of it holds when two calls race.
	UpdateStaff(ctx context.Context, by, id string, access Access, disabled bool) error

	// TryLogin finds a local account by email and counts one try before anything is checked, so
	// parallel guesses cannot get around the limit. ErrLocked after MaxTries, for LockTime.
	TryLogin(ctx context.Context, email string, now time.Time) (Login, error)
	// FinishLogin uses the proof up, forgets the wrong tries and creates the session. ErrStale when
	// the code was used already or the password has changed.
	FinishLogin(ctx context.Context, p Proof, s Session) error
	// ChangePassword uses the proof up, sets the new hash, ends every session but keep, and drops an
	// open reset link.
	ChangePassword(ctx context.Context, p Proof, password, keep string) error
	// CreateReset stores the hash of a reset link and replaces an older one. ErrNotFound unless the
	// person has a local account.
	CreateReset(ctx context.Context, staffID, maker, hash string, expires time.Time) error
	// CheckCode says whose reset link a hash is, or returns "" for an invite. ErrNotFound for
	// anything unknown, used or expired, and when the maker may not give this any more (see
	// Staff.MayStillGive; it goes for Redeem and UseReset too). It uses nothing up.
	CheckCode(ctx context.Context, hash string, now time.Time) (login string, err error)
	// UseReset uses a reset link up, replaces the credential, lifts a lock and ends every session.
	// ErrNotFound also when the person is disabled.
	UseReset(ctx context.Context, hash string, cred Credential, now time.Time) (Staff, error)

	// Roles returns the studio's own roles, sorted by name.
	Roles(ctx context.Context) ([]Role, error)
	// CreateRole adds a role. ErrExists when the name is taken, whatever its case.
	CreateRole(ctx context.Context, r Role) error
	// UpdateRole changes the name and permissions, for everybody who has the role.
	UpdateRole(ctx context.Context, r Role) error
	// DeleteRole removes a role. ErrInUse while a person or an open invite has it.
	DeleteRole(ctx context.Context, id string) error

	CreateSession(ctx context.Context, s Session) error
	// UseSession returns the staff member of a live session and marks it seen. ErrNotFound when it
	// is unknown, past Expires, idle for longer than idle, or its owner is disabled.
	UseSession(ctx context.Context, hash string, idle time.Duration, now time.Time) (Staff, error)
	DeleteSession(ctx context.Context, hash string) error

	// CreateGame adds a game. ErrExists when the id is taken.
	CreateGame(ctx context.Context, g Game) error
	// UpdateGame changes everything but ID and CreatedAt. An empty SealedKey keeps the stored key, and
	// then the address must be the stored one: ErrStale when somebody moved the game meanwhile, because a
	// key goes only to the address it was entered for.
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
	// Exclusive runs fn while no other Exclusive call for the same game runs, on any replica. However
	// many calls for one game wait, calls for another do not wait for them.
	Exclusive(ctx context.Context, game string, fn func(context.Context) error) error

	AppendLog(ctx context.Context, e LogEntry) error
	// Log returns entries newest first, those with an ID below before when it is not 0.
	Log(ctx context.Context, before int64, limit int) ([]LogEntry, error)
	// Prune deletes expired sessions, invites and reset links.
	Prune(ctx context.Context, now time.Time) error

	// SetWriteKey makes keyID the only key that new sealed values may carry. From its return on,
	// every write of another one gives ErrOldKey, on any replica.
	SetWriteKey(ctx context.Context, keyID string) error
	WriteKey(ctx context.Context) (string, error) // "" before the first replacement
	// ListSealed returns every sealed value: the games' keys and the authenticator secrets.
	ListSealed(ctx context.Context) ([]Sealed, error)
	// ReplaceSealed stores value if the row still holds old.Value, and reports whether it did.
	ReplaceSealed(ctx context.Context, old Sealed, value []byte) (bool, error)

	// ListInvites returns the invites that are not expired, first to expire first.
	ListInvites(ctx context.Context, now time.Time) ([]Invite, error)
	// DeleteInvite cancels an invite. ErrNotFound when it is gone, ErrAbove when by may not give its
	// access (see UpdateStaff). When it races with Redeem, one of them wins.
	DeleteInvite(ctx context.Context, by, hash string) error
	// ListResets returns the reset links that are not expired, first to expire first.
	ListResets(ctx context.Context, now time.Time) ([]Reset, error)
	// DeleteReset cancels a person's reset link, by the same rules for the access of that person.
	DeleteReset(ctx context.Context, by, staffID string) error
}

// Memory is a Store for tests and demos.
type Memory struct {
	mu       sync.Mutex
	staff    []Staff
	invites  map[string]Invite
	sessions map[string]Session
	games    map[string]Game
	changes  []Change
	creds    map[string]*memCredential // by staff id
	resets   map[string]memReset       // by hash
	roles    []Role
	log      []LogEntry
	writeKey string

	publishing *turns.Named
}

// NewMemory returns an empty Memory.
func NewMemory() *Memory {
	return &Memory{invites: map[string]Invite{}, sessions: map[string]Session{}, games: map[string]Game{},
		creds: map[string]*memCredential{}, resets: map[string]memReset{}, publishing: turns.NewNamed(1)}
}

type memCredential struct {
	Credential
	tries  int
	locked time.Time
}

type memReset struct {
	staffID, maker string
	expires        time.Time
}

// mayWrite refuses a value of a key that was replaced.
func (m *Memory) mayWrite(sealed []byte) error {
	if m.writeKey != "" && m.writeKey != SealedKeyID(sealed) {
		return ErrOldKey
	}
	return nil
}

func (m *Memory) ownRoles() Roles {
	out := Roles{}
	for _, r := range m.roles {
		out[r.ID] = r.Permissions
	}
	return out
}

// mayStillGive looks at the maker of a link as they are now.
func (m *Memory) mayStillGive(maker string, a Access) bool {
	if maker == Operator {
		return true
	}
	i := m.find(byID(maker))
	if i < 0 {
		return false
	}
	s := m.staff[i]
	s.Roles = m.ownRoles()
	return s.MayStillGive(a)
}

func cloneStaff(s Staff) Staff { s.Access = maps.Clone(s.Access); return s }

func (m *Memory) find(match func(Staff) bool) int { return slices.IndexFunc(m.staff, match) }

func same(who Identity) func(Staff) bool {
	return func(s Staff) bool { return s.Issuer == who.Issuer && s.Subject == who.Subject }
}

func byID(id string) func(Staff) bool { return func(s Staff) bool { return s.ID == id } }

func (m *Memory) add(who Identity, a Access, cred *Credential, now time.Time) Staff {
	s := Staff{ID: NewToken()[:16], Identity: who, Access: maps.Clone(a), CreatedAt: now}
	m.staff = append(m.staff, s)
	if cred != nil {
		m.creds[s.ID] = &memCredential{Credential: *cred}
	}
	return cloneStaff(s)
}

// Bootstrap implements Store.
func (m *Memory) Bootstrap(_ context.Context, who Identity, cred *Credential, now time.Time) (Staff, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.staff) > 0 {
		return Staff{}, ErrExists
	}
	if cred != nil {
		if err := m.mayWrite(cred.Secret); err != nil {
			return Staff{}, err
		}
	}
	return m.add(who, Access{AllGames: RoleAdmin}, cred, now), nil
}

// CreateInvite implements Store.
func (m *Memory) CreateInvite(_ context.Context, inv Invite) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.ownRoles().Knows(inv.Access) {
		return ErrNotFound
	}
	inv.Access = maps.Clone(inv.Access)
	m.invites[inv.Hash] = inv
	return nil
}

// Redeem implements Store.
func (m *Memory) Redeem(_ context.Context, hash string, who Identity, cred *Credential, now time.Time) (Staff, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inv, ok := m.invites[hash]
	if !ok || !now.Before(inv.Expires) || !m.mayStillGive(inv.CreatedBy, inv.Access) {
		return Staff{}, ErrNotFound
	}
	if m.find(same(who)) >= 0 || (cred != nil && m.find(func(s Staff) bool { return !s.Disabled && strings.EqualFold(s.Login, who.Login) }) >= 0) {
		return Staff{}, ErrExists
	}
	if cred != nil {
		if err := m.mayWrite(cred.Secret); err != nil {
			return Staff{}, err
		}
	}
	delete(m.invites, hash)
	return m.add(who, inv.Access, cred, now), nil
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
func (m *Memory) UpdateStaff(_ context.Context, by, id string, access Access, disabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.find(byID(id))
	if i < 0 {
		return ErrNotFound
	}
	if !m.ownRoles().Knows(access) {
		return ErrNotFound
	}
	next := m.staff[i]
	if !m.mayStillGive(by, next.Access) || !m.mayStillGive(by, access) {
		return ErrAbove
	}
	was := next.Disabled
	next.Access, next.Disabled = maps.Clone(access), disabled
	others := slices.ContainsFunc(m.staff, func(s Staff) bool { return s.ID != id && s.isAdmin() })
	if !next.isAdmin() && !others {
		return ErrLastAdmin
	}
	m.staff[i] = next
	if disabled || was {
		m.endSessions(id, "")
		m.dropReset(id)
	}
	return nil
}

// TryLogin implements Store.
func (m *Memory) TryLogin(_ context.Context, email string, now time.Time) (Login, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.find(same(Identity{Issuer: LocalIssuer, Subject: email}))
	if i < 0 || m.creds[m.staff[i].ID] == nil {
		return Login{}, ErrNotFound
	}
	c := m.creds[m.staff[i].ID]
	if now.Before(c.locked) {
		return Login{}, ErrLocked
	}
	if c.tries++; c.tries >= MaxTries {
		c.tries, c.locked = 0, now.Add(LockTime)
	}
	return Login{Staff: cloneStaff(m.staff[i]), Credential: c.Credential}, nil
}

func (m *Memory) use(p Proof) error {
	c := m.creds[p.StaffID]
	if c == nil || c.Password != p.Password {
		return ErrStale
	}
	if p.Recovery != "" {
		i := slices.Index(c.Recovery, p.Recovery)
		if i < 0 {
			return ErrStale
		}
		c.Recovery = slices.Delete(slices.Clone(c.Recovery), i, i+1)
	} else {
		if p.Step <= c.Step {
			return ErrStale
		}
		c.Step = p.Step
	}
	c.tries, c.locked = 0, time.Time{}
	return nil
}

// FinishLogin implements Store.
func (m *Memory) FinishLogin(_ context.Context, p Proof, s Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.use(p); err != nil {
		return err
	}
	m.sessions[s.Hash] = s
	return nil
}

func (m *Memory) endSessions(staffID, keep string) {
	maps.DeleteFunc(m.sessions, func(h string, s Session) bool { return s.StaffID == staffID && h != keep })
}

func (m *Memory) dropReset(staffID string) {
	maps.DeleteFunc(m.resets, func(_ string, r memReset) bool { return r.staffID == staffID })
}

// ChangePassword implements Store.
func (m *Memory) ChangePassword(_ context.Context, p Proof, password, keep string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.use(p); err != nil {
		return err
	}
	m.creds[p.StaffID].Password = password
	m.endSessions(p.StaffID, keep)
	m.dropReset(p.StaffID)
	return nil
}

// CreateReset implements Store.
func (m *Memory) CreateReset(_ context.Context, staffID, maker, hash string, expires time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.creds[staffID] == nil {
		return ErrNotFound
	}
	m.dropReset(staffID)
	m.resets[hash] = memReset{staffID, maker, expires}
	return nil
}

// CheckCode implements Store.
func (m *Memory) CheckCode(_ context.Context, hash string, now time.Time) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if inv, ok := m.invites[hash]; ok && now.Before(inv.Expires) && m.mayStillGive(inv.CreatedBy, inv.Access) {
		return "", nil
	}
	if r, ok := m.resets[hash]; ok && now.Before(r.expires) {
		if s := m.staff[m.find(byID(r.staffID))]; !s.Disabled && m.mayStillGive(r.maker, s.Access) {
			return s.Login, nil
		}
	}
	return "", ErrNotFound
}

// UseReset implements Store.
func (m *Memory) UseReset(_ context.Context, hash string, cred Credential, now time.Time) (Staff, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.resets[hash]
	if !ok || !now.Before(r.expires) {
		return Staff{}, ErrNotFound
	}
	s := m.staff[m.find(byID(r.staffID))]
	if s.Disabled || !m.mayStillGive(r.maker, s.Access) {
		return Staff{}, ErrNotFound
	}
	if err := m.mayWrite(cred.Secret); err != nil {
		return Staff{}, err
	}
	delete(m.resets, hash)
	m.creds[s.ID] = &memCredential{Credential: cred}
	m.endSessions(s.ID, "")
	return cloneStaff(s), nil
}

// Roles implements Store.
func (m *Memory) Roles(context.Context) ([]Role, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := slices.Clone(m.roles)
	slices.SortFunc(out, func(a, b Role) int { return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out, nil
}

func (m *Memory) roleTaken(r Role) bool {
	return slices.ContainsFunc(m.roles, func(o Role) bool { return o.ID != r.ID && strings.EqualFold(o.Name, r.Name) })
}

// CreateRole implements Store.
func (m *Memory) CreateRole(_ context.Context, r Role) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.roleTaken(r) {
		return ErrExists
	}
	m.roles = append(m.roles, r)
	return nil
}

// UpdateRole implements Store.
func (m *Memory) UpdateRole(_ context.Context, r Role) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.roles, func(o Role) bool { return o.ID == r.ID })
	if i < 0 {
		return ErrNotFound
	}
	if m.roleTaken(r) {
		return ErrExists
	}
	m.roles[i].Name, m.roles[i].Permissions = r.Name, r.Permissions
	return nil
}

// DeleteRole implements Store.
func (m *Memory) DeleteRole(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.roles, func(o Role) bool { return o.ID == id })
	if i < 0 {
		return ErrNotFound
	}
	has := func(a Access) bool { return slices.Contains(slices.Collect(maps.Values(a)), id) }
	for _, s := range m.staff {
		if has(s.Access) {
			return ErrInUse
		}
	}
	for _, inv := range m.invites {
		if has(inv.Access) {
			return ErrInUse
		}
	}
	m.roles = slices.Delete(m.roles, i, i+1)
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
	if err := m.mayWrite(g.SealedKey); err != nil {
		return err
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
	if len(g.SealedKey) == 0 {
		if g.URL != old.URL {
			return ErrStale
		}
		g.SealedKey = old.SealedKey
	} else if err := m.mayWrite(g.SealedKey); err != nil {
		return err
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
func (m *Memory) Exclusive(ctx context.Context, game string, fn func(context.Context) error) error {
	leave, err := m.publishing.Wait(ctx, game)
	if err != nil {
		return err
	}
	defer leave()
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
	maps.DeleteFunc(m.resets, func(_ string, r memReset) bool { return !now.Before(r.expires) })
	return nil
}

// SetWriteKey implements Store.
func (m *Memory) SetWriteKey(_ context.Context, keyID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.writeKey = keyID
	return nil
}

// WriteKey implements Store.
func (m *Memory) WriteKey(context.Context) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.writeKey, nil
}

// ListSealed implements Store.
func (m *Memory) ListSealed(context.Context) ([]Sealed, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Sealed{}
	for _, id := range slices.Sorted(maps.Keys(m.games)) {
		out = append(out, Sealed{Kind: SealedGame, ID: id, Name: id, Value: slices.Clone(m.games[id].SealedKey)})
	}
	for _, s := range m.staff {
		if c := m.creds[s.ID]; c != nil {
			out = append(out, Sealed{Kind: SealedCredential, ID: s.ID, Name: SecretName(s.Subject), Value: slices.Clone(c.Secret)})
		}
	}
	return out, nil
}

// ReplaceSealed implements Store.
func (m *Memory) ReplaceSealed(_ context.Context, old Sealed, value []byte) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.mayWrite(value); err != nil {
		return false, err
	}
	switch old.Kind {
	case SealedGame:
		g, ok := m.games[old.ID]
		if !ok || !bytes.Equal(g.SealedKey, old.Value) {
			return false, nil
		}
		g.SealedKey = slices.Clone(value)
		m.games[old.ID] = g
	case SealedCredential:
		c := m.creds[old.ID]
		if c == nil || !bytes.Equal(c.Secret, old.Value) {
			return false, nil
		}
		c.Secret = slices.Clone(value)
	default:
		return false, errors.New("portal: unknown kind of sealed value")
	}
	return true, nil
}

// ListInvites implements Store.
func (m *Memory) ListInvites(_ context.Context, now time.Time) ([]Invite, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Invite{}
	for _, inv := range m.invites {
		if now.Before(inv.Expires) {
			inv.Access = maps.Clone(inv.Access)
			out = append(out, inv)
		}
	}
	slices.SortFunc(out, func(a, b Invite) int { return cmp.Or(a.Expires.Compare(b.Expires), cmp.Compare(a.Hash, b.Hash)) })
	return out, nil
}

// DeleteInvite implements Store.
func (m *Memory) DeleteInvite(_ context.Context, by, hash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	inv, ok := m.invites[hash]
	if !ok {
		return ErrNotFound
	}
	if !m.mayStillGive(by, inv.Access) {
		return ErrAbove
	}
	delete(m.invites, hash)
	return nil
}

// ListResets implements Store.
func (m *Memory) ListResets(_ context.Context, now time.Time) ([]Reset, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Reset{}
	for _, r := range m.resets {
		if now.Before(r.expires) {
			out = append(out, Reset{StaffID: r.staffID, CreatedBy: r.maker, Expires: r.expires})
		}
	}
	slices.SortFunc(out, func(a, b Reset) int { return cmp.Or(a.Expires.Compare(b.Expires), cmp.Compare(a.StaffID, b.StaffID)) })
	return out, nil
}

// DeleteReset implements Store.
func (m *Memory) DeleteReset(_ context.Context, by, staffID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	open := false
	for _, r := range m.resets {
		open = open || r.staffID == staffID
	}
	if !open {
		return ErrNotFound
	}
	if !m.mayStillGive(by, m.staff[m.find(byID(staffID))].Access) {
		return ErrAbove
	}
	m.dropReset(staffID)
	return nil
}
