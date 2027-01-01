// Package policy decides whether a call may proceed.
//
// The three-step protocol matters for fairness and safety:
//
//	Admit   - runs first and counts EVERY attempt, valid or not (rate limits).
//	Reserve - claims daily caps and the cooldown for a validated call.
//	Settle  - keeps the claim of a call that acted or may have, or releases that of one that did not.
package policy

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
)

// Reservation is a pending claim against daily caps. Pass it to Settle. The
// fields are the same for every store; a zero Key means nothing was claimed.
type Reservation struct {
	ID       string        // different for each claim, so that Settle counts once
	Key      string        // daily usage record the claim was added to
	Day      string        // UTC day of the claim
	Amount   int64         // amount that was added to the record
	Calls    int           // calls claimed
	CDKey    string        // cooldown record
	Hold     string        // the claim on the cooldown record, "" without a cooldown
	Cooldown time.Duration // cooldown started by Settle(ok)

	// Unknown is set by the gateway before Settle(ok): nobody knows whether the game did the call.
	Unknown bool

	GameKey    string  // usage record of all players together, "" for a read tool
	GameAmount int64   // amount that was added to it
	Game       GameUse // for the metric. Also set when a limit for the game refused the call
}

// GameUsage is what all players together used of a tool on a UTC day. Calls in flight are in it.
// The unknown ones are part of Calls and Amount: nobody knows whether the game did them.
type GameUsage struct{ Calls, Amount, UnknownCalls, UnknownAmount int64 }

// GameUse is what a Reserve saw of a tool's use by all players together, and the limits it compared that with. A
// limit of 0 means that there is none. Day is empty when Reserve did not look.
type GameUse struct {
	Day                 string
	Calls, Amount       int64
	CallsCap, AmountCap int64
}

// GameUsageReader tells what the stores counted today for all players together. The answer has every tool that
// was asked for.
type GameUsageReader interface {
	GameUsage(ctx context.Context, tenant string, tools []string) (map[string]GameUsage, error)
}

// room is how much of n is added to a sum, which stops at core.MaxLimit. A larger limit works like that one, so a
// sum that stopped never leaves room.
func room(sum, n int64) int64 { return max(0, min(n, core.MaxLimit-sum)) }

// CooldownHold is how long Reserve claims the cooldown for while the call runs. It is longer than a
// call can take (10 seconds for the game, 5 for the bookkeeping), so calls of one tool with a cooldown
// never overlap. A gateway that dies in the middle of a call blocks the tool for this long, not for
// the whole cooldown.
const CooldownHold = 30 * time.Second

// SettledFor is how long the stores remember that a claim was given back, or kept with an unknown outcome. It is
// longer than a Redis client repeats a command whose answer was lost, which the gateway ends after 5 seconds.
const SettledFor = time.Minute

// Policy is the interface the gateway depends on. A Redis-backed implementation
// can replace Memory without changing callers.
type Policy interface {
	Admit(ctx context.Context, p core.Principal, t core.Tool) (Decision, error)
	Reserve(ctx context.Context, p core.Principal, t core.Tool, amount int64) (Reservation, Decision, error)
	Settle(ctx context.Context, r Reservation, ok bool) error
}

// ErrNegativeAmount is the answer of Reserve to an amount below 0, which would make room under a cap.
var ErrNegativeAmount = errors.New("policy: an amount must not be negative")

// Limits are the gateway-wide rate limits per principal.
type Limits struct {
	ActionsPerMinute int
	ReadsPerMinute   int
}

// DefaultLimits mirror the numbers used in the test environment.
var DefaultLimits = Limits{ActionsPerMinute: 30, ReadsPerMinute: 120}

// Memory is an in-process Policy. Good for tests, single-node and local use.
type Memory struct {
	mu       sync.Mutex
	now      func() time.Time
	limits   Limits
	windows  map[string][]time.Time // rate-limit windows, key = principal|kind
	daily    map[string]*usage      // key = principal|tool|day
	game     map[string]*usage      // all players together, see gameKey
	cooldown map[string]cooldownRec // key = principal|tool
	claims   uint64                 // numbers them
	settled  map[string]bool        // claims that count no more
	forget   []settledClaim         // the same, oldest first
	switches map[Switch]bool        // kill switches that are on
	record   SwitchRecord           // where they last, or nil
}

type settledClaim struct {
	id    string
	until time.Time
}

// cooldownRec is a running cooldown (hold empty) or the claim of a call in flight.
type cooldownRec struct {
	until time.Time
	hold  string
}

type usage struct {
	calls  int
	amount int64

	unknownCalls  int // part of the two above, only counted for the game
	unknownAmount int64
}

// NewMemory builds a Memory policy. A nil clock uses time.Now.
func NewMemory(l Limits, now func() time.Time) *Memory {
	if now == nil {
		now = time.Now
	}
	return &Memory{
		now: now, limits: l,
		windows:  map[string][]time.Time{},
		daily:    map[string]*usage{},
		game:     map[string]*usage{},
		cooldown: map[string]cooldownRec{},
		settled:  map[string]bool{},
		switches: map[Switch]bool{},
	}
}

func principalKey(p core.Principal) string { return p.TenantID + "/" + p.PlayerID }

// Admit enforces the tier switch, kill switches and the per-minute rate limit.
func (m *Memory) Admit(_ context.Context, p core.Principal, t core.Tool) (Decision, error) {
	if t.Tier == core.TierSensitive {
		return TierDisabled(t.Name), nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// Kill switches come first and are not charged to the rate limit: a switched-off
	// tool answers cheaply and the same way every time.
	if m.killed(p, t) {
		return SwitchedOff(t.Name), nil
	}
	kind, max := "read", m.limits.ReadsPerMinute
	if t.Tier.IsAction() {
		kind, max = "action", m.limits.ActionsPerMinute
	}
	now := m.now()
	key := principalKey(p) + "|" + kind
	w := m.windows[key]
	cut := 0
	for cut < len(w) && now.Sub(w[cut]) > time.Minute {
		cut++
	}
	w = w[cut:]
	if len(w) >= max {
		m.windows[key] = w
		return RateLimited(kind, max), nil
	}
	m.windows[key] = append(w, now) // counted before any validation
	return Allow(), nil
}

func (m *Memory) dayKey(p core.Principal, t core.Tool, now time.Time) (string, string) {
	day := now.UTC().Format("2006-01-02")
	return principalKey(p) + "|" + t.Name + "|" + day, day
}

// gameKey starts with the day, so that dropOldGames can tell it.
func gameKey(tenant, tool, day string) string { return day + "|" + tool + "|" + tenant }

// dropOldGames forgets days that no call can still give something back to.
func (m *Memory) dropOldGames(now time.Time) {
	yesterday := now.UTC().AddDate(0, 0, -1).Format("2006-01-02")
	for k := range m.game {
		if k[:len(yesterday)] < yesterday {
			delete(m.game, k)
		}
	}
}

// GameUsage implements GameUsageReader.
func (m *Memory) GameUsage(_ context.Context, tenant string, tools []string) (map[string]GameUsage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	day := m.now().UTC().Format("2006-01-02")
	out := make(map[string]GameUsage, len(tools))
	for _, t := range tools {
		out[t] = m.game[gameKey(tenant, t, day)].read()
	}
	return out, nil
}

func (u *usage) read() GameUsage {
	if u == nil {
		return GameUsage{}
	}
	return GameUsage{Calls: int64(u.calls), Amount: u.amount, UnknownCalls: int64(min(u.unknownCalls, u.calls)), UnknownAmount: min(u.unknownAmount, u.amount)}
}

// add claims one call and returns the amount that was added.
func (u *usage) add(amount int64) int64 {
	took := room(u.amount, amount)
	u.calls++
	u.amount += took
	return took
}

// give takes a claim back.
func (u *usage) give(calls int, amount int64) {
	if u != nil {
		u.calls, u.amount = max(0, u.calls-calls), max(0, u.amount-amount)
	}
}

// Reserve claims the cooldown and daily caps for a call whose arguments are valid.
func (m *Memory) Reserve(_ context.Context, p core.Principal, t core.Tool, amount int64) (Reservation, Decision, error) {
	if amount < 0 {
		return Reservation{}, Decision{}, ErrNegativeAmount
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.killed(p, t) { // switched off between Admit and Reserve
		return Reservation{}, SwitchedOff(t.Name), nil
	}
	now := m.now()
	cdKey := principalKey(p) + "|" + t.Name
	if t.Caps.CooldownSeconds > 0 {
		if c, ok := m.cooldown[cdKey]; ok && now.Before(c.until) {
			return Reservation{}, Cooldown(t.Name, int(c.until.Sub(now).Seconds())+1), nil
		}
	}
	key, day := m.dayKey(p, t, now)
	u := m.daily[key]
	if u == nil {
		u = &usage{}
		m.daily[key] = u
	}
	if t.Caps.PerDayCalls > 0 && u.calls+1 > t.Caps.PerDayCalls {
		return Reservation{}, DailyCallCap(t.Name, t.Caps.PerDayCalls), nil
	}
	if left := min(t.Caps.PerDayAmount, core.MaxLimit) - u.amount; t.Caps.PerDayAmount > 0 && amount > left { // u.amount+amount can overflow
		return Reservation{}, DailyAmountCap(t.Name, amount, left), nil
	}
	r := Reservation{Key: key, Day: day, Calls: 1, CDKey: cdKey, Cooldown: t.Caps.Cooldown()}
	if t.Tier.IsAction() {
		gk := gameKey(p.TenantID, t.Name, day)
		g := m.game[gk]
		had := g.read()
		r.Game = GameUse{Day: day, Calls: had.Calls, Amount: had.Amount, CallsCap: int64(t.Caps.GamePerDayCalls), AmountCap: t.Caps.GamePerDayAmount}
		if t.Caps.GamePerDayCalls > 0 && r.Game.Calls >= int64(t.Caps.GamePerDayCalls) {
			return Reservation{Game: r.Game}, GameDailyCallCap(t.Name), nil
		}
		if t.Caps.GamePerDayAmount > 0 && amount > min(t.Caps.GamePerDayAmount, core.MaxLimit)-r.Game.Amount {
			return Reservation{Game: r.Game}, GameDailyAmountCap(t.Name), nil
		}
		if g == nil {
			m.dropOldGames(now)
			g = &usage{}
			m.game[gk] = g
		}
		r.GameKey, r.GameAmount = gk, g.add(amount)
		r.Game.Calls, r.Game.Amount = had.Calls+1, had.Amount+r.GameAmount
	}
	r.Amount = u.add(amount)
	m.claims++
	r.ID = strconv.FormatUint(m.claims, 10)
	if t.Caps.CooldownSeconds > 0 {
		r.Hold = r.ID
		m.cooldown[cdKey] = cooldownRec{until: now.Add(CooldownHold), hold: r.Hold}
	}
	return r, Allow(), nil
}

// once reports whether the claim id was not settled before, and remembers it.
func (m *Memory) once(id string) bool {
	now := m.now()
	for len(m.forget) > 0 && now.After(m.forget[0].until) {
		delete(m.settled, m.forget[0].id)
		m.forget = m.forget[1:]
	}
	if m.settled[id] {
		return false
	}
	m.settled[id] = true
	m.forget = append(m.forget, settledClaim{id, now.Add(SettledFor)})
	return true
}

// Settle keeps the claim when ok is true and starts the cooldown. Otherwise it releases the claim. Giving the same
// claim back again changes nothing.
func (m *Memory) Settle(_ context.Context, r Reservation, ok bool) error {
	if r.Key == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if (!ok || r.Unknown) && !m.once(r.ID) {
		return nil
	}
	if !ok {
		m.daily[r.Key].give(r.Calls, r.Amount)
		m.game[r.GameKey].give(r.Calls, r.GameAmount)
		if r.Hold != "" && m.cooldown[r.CDKey].hold == r.Hold { // only its own claim
			delete(m.cooldown, r.CDKey)
		}
		return nil
	}
	if g := m.game[r.GameKey]; g != nil && r.Unknown {
		g.unknownCalls += r.Calls
		g.unknownAmount += r.GameAmount
	}
	if r.Cooldown > 0 {
		m.cooldown[r.CDKey] = cooldownRec{until: m.now().Add(r.Cooldown)}
	}
	return nil
}
