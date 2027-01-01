// Package core holds the domain types shared by every other package.
package core

import (
	"encoding/json"
	"time"
)

// Tier classifies how risky a tool is. It decides which policy controls apply.
type Tier string

const (
	TierRead      Tier = "read"      // state and prices; rate limit only
	TierSafe      Tier = "safe"      // same rules as a human player; cooldowns and rate limit
	TierMedium    Tier = "medium"    // spends in-game currency; daily caps
	TierSensitive Tier = "sensitive" // paid currency, gifts, deletion; disabled in v1
)

// Tiers lists every valid tier, from least to most risky.
var Tiers = []Tier{TierRead, TierSafe, TierMedium, TierSensitive}

// Valid reports whether t is a known tier.
func (t Tier) Valid() bool {
	switch t {
	case TierRead, TierSafe, TierMedium, TierSensitive:
		return true
	}
	return false
}

// IsAction reports whether tools of this tier change game state.
func (t Tier) IsAction() bool { return t != TierRead }

// Scope is what a player's grant allows the agent to do.
type Scope string

const (
	// ScopeCoach allows read tools only.
	ScopeCoach Scope = "coach"
	// ScopeOperator allows read tools and action tools.
	ScopeOperator Scope = "operator"
)

// Valid reports whether s is a known scope.
func (s Scope) Valid() bool { return s == ScopeCoach || s == ScopeOperator }

// Cap returns s limited to at most max. It is how an operator turns every grant into coach
// during a pilot: Cap(ScopeCoach) lowers operator, and the empty (not scope-limited) scope,
// to coach. An empty or operator max changes nothing. An unknown s stays as it is, so a corrupt
// grant still allows nothing.
func (s Scope) Cap(max Scope) Scope {
	if max != ScopeCoach {
		return s
	}
	switch s {
	case "", ScopeOperator:
		return ScopeCoach
	}
	return s
}

// Allows reports whether a grant with scope s may call a tool of tier t. The empty
// scope means the caller is not scope-limited (dev auth, tests). Any other unknown
// value allows nothing, so a corrupt grant fails closed.
func (s Scope) Allows(t Tier) bool {
	switch s {
	case "", ScopeOperator:
		return true
	case ScopeCoach:
		return !t.IsAction()
	}
	return false
}

// Principal identifies who a call is made for. The gateway derives it from the
// player's authorization, never from tool arguments.
type Principal struct {
	TenantID string
	PlayerID string
	ClientID string
	Scope    Scope // what the player's grant allows. Empty means not scope-limited (dev auth).
}

// Caps are optional per-tool limits. Zero means "not set".
type Caps struct {
	PerDayCalls     int    `json:"per_day_calls,omitempty"`
	PerDayAmount    int64  `json:"per_day_amount,omitempty"`
	AmountParam     string `json:"amount_param,omitempty"` // integer argument that is added to the daily amount
	CooldownSeconds int    `json:"cooldown_seconds,omitempty"`

	// For all players of the game together.
	GamePerDayCalls  int   `json:"game_per_day_calls,omitempty"`
	GamePerDayAmount int64 `json:"game_per_day_amount,omitempty"`
}

// MaxLimit is the largest limit, and where the amount of a day stops: the largest whole number that Lua in
// Redis, JavaScript and JSON all hold exactly.
const MaxLimit = 1<<53 - 1

// MinGamePlayers is how many times as large as the limit for one player a limit for the game is at least, so
// that a few players cannot use up the day for everybody.
const MinGamePlayers = 10

// MaxCooldownSeconds is the longest cooldown, 10 years.
const MaxCooldownSeconds = 10 * 365 * 24 * 60 * 60

// Cooldown is cooldown_seconds as a duration. A manifest from an earlier version may have a longer one in use, which
// counts as the longest, so that it always fits.
func (c Caps) Cooldown() time.Duration {
	return time.Duration(min(c.CooldownSeconds, MaxCooldownSeconds)) * time.Second
}

// ForGame reports whether c has a limit for all players together.
func (c Caps) ForGame() bool { return c.GamePerDayCalls > 0 || c.GamePerDayAmount > 0 }

// GroupCaps are other limits for a group of players. 0 leaves the limit as it is.
type GroupCaps struct {
	PerDayCalls     int   `json:"per_day_calls,omitempty"`
	PerDayAmount    int64 `json:"per_day_amount,omitempty"`
	CooldownSeconds int   `json:"cooldown_seconds,omitempty"`
}

// SeasonCaps are other limits for a time. 0 leaves the limit as it is.
type SeasonCaps struct {
	PerDayCalls      int   `json:"per_day_calls,omitempty"`
	PerDayAmount     int64 `json:"per_day_amount,omitempty"`
	CooldownSeconds  int   `json:"cooldown_seconds,omitempty"`
	GamePerDayCalls  int   `json:"game_per_day_calls,omitempty"`
	GamePerDayAmount int64 `json:"game_per_day_amount,omitempty"`
}

// Season is a time with other limits. It begins at From and ends before To.
type Season struct {
	Name        string               `json:"name"`
	From        string               `json:"from"` // RFC 3339 with a zone
	To          string               `json:"to"`
	Caps        SeasonCaps           `json:"caps,omitempty"`
	CapsByGroup map[string]GroupCaps `json:"caps_by_group,omitempty"`
}

// The directions of Economy.
const (
	FlowIn  = "in"  // brings something into the game's economy
	FlowOut = "out" // takes something out of it
)

// Economy says what a tool does to the game's economy, for the daily totals. No limit depends on it.
type Economy struct {
	Flow        string `json:"flow"`
	Unit        string `json:"unit"`
	ResultField string `json:"result_field,omitempty"` // whole number in the game's answer. Empty: the amount_param
}

// HTTPBinding describes how a tool maps onto a backend REST endpoint (level 0).
type HTTPBinding struct {
	Method string `json:"method"`
	URL    string `json:"url"` // path, may contain {param} placeholders
}

// Param describes one tool argument.
type Param struct {
	Type     string   `json:"type"` // string | integer | number | boolean
	Enum     []string `json:"enum,omitempty"`
	Min      *int64   `json:"min,omitempty"`
	Max      *int64   `json:"max,omitempty"`
	Optional bool     `json:"optional,omitempty"`
}

// Backend names how a tool reaches the game. The zero value means BackendHTTP.
const (
	BackendHTTP  = "http"  // signed REST call to the studio's backend (levels 0 and 1)
	BackendRelay = "relay" // call sent over the game client's WebSocket (M5)
)

// Tool is one capability a player's agent may call.
type Tool struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Tier        Tier             `json:"tier"`
	Caps        Caps             `json:"caps,omitempty"`
	Confirm     bool             `json:"confirm,omitempty"` // every call needs the player's approval
	Backend     string           `json:"backend,omitempty"` // BackendHTTP (default) or BackendRelay
	HTTP        HTTPBinding      `json:"http"`
	Params      map[string]Param `json:"params,omitempty"`
	Economy     *Economy         `json:"economy,omitempty"`

	CapsByGroup map[string]GroupCaps `json:"caps_by_group,omitempty"`
	Seasons     []Season             `json:"seasons,omitempty"`
}

// Result is what a call returns to the caller (and later to the agent).
// Expected failures are results with OK=false and a machine-readable Code, so
// the agent can correct itself; they are not Go errors.
type Result struct {
	OK      bool            `json:"ok"`
	Code    string          `json:"code,omitempty"`
	Message string          `json:"message,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Denied builds a failed Result.
func Denied(code, message string) Result {
	return Result{OK: false, Code: code, Message: message}
}
