package audit

import (
	"context"
	"slices"
	"sort"
	"sync"
	"time"
)

// Stored is an Event as kept by a Store: the event plus an id that orders events and
// serves as the paging cursor. Ids increase with insertion order within one store.
type Stored struct {
	ID int64 `json:"id"`
	Event
}

// Query selects events for the activity feed. Zero fields mean no filter, except Tenant,
// which is always required: a store never returns another tenant's events.
type Query struct {
	Tenant  string
	Player  string    // empty: every player (admin feed only)
	Tool    string    // empty: any tool
	Outcome string    // empty: any of ok, denied, error
	Since   time.Time // zero: no lower bound; events at or after Since
	Before  int64     // 0: start from the newest; otherwise only events with id < Before (cursor)
	Limit   int       // 0 means DefaultLimit; capped at MaxLimit
}

// Feed paging bounds.
const (
	DefaultLimit = 50
	MaxLimit     = 200
)

// Clamp returns the limit to use.
func (q Query) Clamp() int {
	switch {
	case q.Limit <= 0:
		return DefaultLimit
	case q.Limit > MaxLimit:
		return MaxLimit
	}
	return q.Limit
}

// Match reports whether a stored event passes the filters (not the cursor or limit).
func (q Query) Match(e Stored) bool {
	return e.Tenant == q.Tenant &&
		(q.Player == "" || e.Player == q.Player) &&
		(q.Tool == "" || e.Tool == q.Tool) &&
		(q.Outcome == "" || e.Outcome == q.Outcome) &&
		(q.Since.IsZero() || !e.Time.Before(q.Since)) &&
		(q.Before == 0 || e.ID < q.Before)
}

// Store is an Auditor whose events can be read back for the activity feed. Implementations
// must pass auditest.Run.
type Store interface {
	Auditor
	// Query returns matching events, newest first, at most q.Clamp() of them.
	Query(ctx context.Context, q Query) ([]Stored, error)
	// ActivePlayers returns the players whose agents called a tool at or after since, the most
	// recent first, at most limit of them. Events that are not calls (see IsCall) are left out.
	ActivePlayers(ctx context.Context, tenant string, since time.Time, limit int) ([]PlayerActivity, error)
	// Usage counts the calls of each tool at or after since, the most used first, then by name.
	// Events that are not calls are left out.
	Usage(ctx context.Context, tenant string, since time.Time) ([]ToolUsage, error)
	// Prune deletes events older than before and returns how many were removed.
	Prune(ctx context.Context, before time.Time) (int64, error)
	// Calls gives each one the recorded calls of tools in [from, to), oldest first, until each
	// returns false. Events that are not calls are left out. After an error, each has seen the oldest part of them.
	Calls(ctx context.Context, tenant string, tools []string, from, to time.Time, each func(Call) bool) error
	// AgentPlayers returns the players whose agents made a call that succeeded in [from, to), at most limit of
	// them, sorted by the bytes of the id. after is the last player of the page before, or empty. Events that are
	// not calls are left out.
	AgentPlayers(ctx context.Context, tenant, after string, from, to time.Time, limit int) ([]AgentPlayer, error)
	// Oldest returns the time of the tenant's oldest event of any kind, and the zero time when there is none. A store may look only
	// at the events that were recorded first.
	Oldest(ctx context.Context, tenant string) (time.Time, error)
}

// Call is what Calls gives of one event.
type Call struct {
	Player, Tool, Outcome, Code string
	Time                        time.Time
}

// Tiers of events that are not calls of a tool.
const (
	// AdminTier marks what a member of staff did. Player is that person.
	AdminTier = "admin"
	// PlayerTier marks what a player decided about their agents: approvals, links and their end.
	PlayerTier = "player"
)

// NotCalls lists the tiers of events that are not calls. Whoever counts calls leaves them out.
var NotCalls = []string{AdminTier, PlayerTier}

// IsCall reports whether an event of this tier is a call of a tool.
func IsCall(tier string) bool { return !slices.Contains(NotCalls, tier) }

// Counts are calls by outcome.
type Counts struct {
	OK     int64 `json:"ok"`
	Denied int64 `json:"denied"`
	Error  int64 `json:"error"`
}

func (c *Counts) add(outcome string) {
	switch outcome {
	case "ok":
		c.OK++
	case "denied":
		c.Denied++
	default:
		c.Error++
	}
}

// PlayerActivity is what one player's agents did in a period.
type PlayerActivity struct {
	Player   string    `json:"player"`
	LastSeen time.Time `json:"last_seen"`
	Counts
	Tools []string `json:"tools"` // sorted names
}

// ToolUsage is how one tool was used in a period.
type ToolUsage struct {
	Tool string `json:"tool"`
	Counts
	Players int64 `json:"players"` // distinct
}

// AgentPlayer is how a player's agents used the game in a period. Only calls that succeeded count.
type AgentPlayer struct {
	Player string    `json:"player"`
	First  time.Time `json:"first_call"`
	Last   time.Time `json:"last_call"`
	Calls  int64     `json:"calls"`
}

// Ring is an in-process Store that keeps the newest Cap events. For tests and single-process
// dev; events are lost on restart.
type Ring struct {
	Cap int // 0 means 10000

	mu     sync.Mutex
	next   int64
	events []Stored // insertion order
}

// Record implements Auditor.
func (r *Ring) Record(_ context.Context, e Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	max := r.Cap
	if max <= 0 {
		max = 10000
	}
	r.next++
	r.events = append(r.events, Stored{ID: r.next, Event: e})
	if len(r.events) > max {
		r.events = append([]Stored(nil), r.events[len(r.events)-max:]...)
	}
}

// Query implements Store.
func (r *Ring) Query(_ context.Context, q Query) ([]Stored, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []Stored{}
	for i := len(r.events) - 1; i >= 0 && len(out) < q.Clamp(); i-- {
		if q.Match(r.events[i]) {
			out = append(out, r.events[i])
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

// ActivePlayers implements Store.
func (r *Ring) ActivePlayers(_ context.Context, tenant string, since time.Time, limit int) ([]PlayerActivity, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	by := map[string]*PlayerActivity{}
	for _, e := range r.events {
		if e.Tenant != tenant || !IsCall(e.Tier) || e.Time.Before(since) {
			continue
		}
		p := by[e.Player]
		if p == nil {
			p = &PlayerActivity{Player: e.Player}
			by[e.Player] = p
		}
		p.add(e.Outcome)
		if e.Time.After(p.LastSeen) {
			p.LastSeen = e.Time.UTC()
		}
		if !slices.Contains(p.Tools, e.Tool) {
			p.Tools = append(p.Tools, e.Tool)
		}
	}
	out := make([]PlayerActivity, 0, len(by))
	for _, p := range by {
		sort.Strings(p.Tools)
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LastSeen.Equal(out[j].LastSeen) {
			return out[i].LastSeen.After(out[j].LastSeen)
		}
		return out[i].Player < out[j].Player
	})
	return out[:min(len(out), limit)], nil
}

// Usage implements Store.
func (r *Ring) Usage(_ context.Context, tenant string, since time.Time) ([]ToolUsage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	by, seen := map[string]*ToolUsage{}, map[[2]string]bool{}
	for _, e := range r.events {
		if e.Tenant != tenant || !IsCall(e.Tier) || e.Time.Before(since) {
			continue
		}
		u := by[e.Tool]
		if u == nil {
			u = &ToolUsage{Tool: e.Tool}
			by[e.Tool] = u
		}
		u.add(e.Outcome)
		if k := [2]string{e.Tool, e.Player}; !seen[k] {
			seen[k] = true
			u.Players++
		}
	}
	out := make([]ToolUsage, 0, len(by))
	for _, u := range by {
		out = append(out, *u)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].OK+out[i].Denied+out[i].Error, out[j].OK+out[j].Denied+out[j].Error
		if a != b {
			return a > b
		}
		return out[i].Tool < out[j].Tool
	})
	return out, nil
}

// Prune implements Store.
func (r *Ring) Prune(_ context.Context, before time.Time) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	kept := r.events[:0:0]
	for _, e := range r.events {
		if !e.Time.Before(before) {
			kept = append(kept, e)
		}
	}
	n := int64(len(r.events) - len(kept))
	r.events = kept
	return n, nil
}

// Calls implements Store. each runs on a copy, so that it does not hold up Record.
func (r *Ring) Calls(ctx context.Context, tenant string, tools []string, from, to time.Time, each func(Call) bool) error {
	r.mu.Lock()
	var found []Stored
	for _, e := range r.events {
		if e.Tenant == tenant && IsCall(e.Tier) && slices.Contains(tools, e.Tool) && !e.Time.Before(from) && e.Time.Before(to) {
			found = append(found, e)
		}
	}
	r.mu.Unlock()
	slices.SortStableFunc(found, func(a, b Stored) int { return a.Time.Compare(b.Time) }) // by id within a time
	for _, e := range found {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !each(Call{Player: e.Player, Tool: e.Tool, Outcome: e.Outcome, Code: e.Code, Time: e.Time.UTC()}) {
			return nil
		}
	}
	return nil
}

// AgentPlayers implements Store.
func (r *Ring) AgentPlayers(_ context.Context, tenant, after string, from, to time.Time, limit int) ([]AgentPlayer, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	by := map[string]*AgentPlayer{}
	for _, e := range r.events {
		if e.Tenant != tenant || e.Player <= after || e.Outcome != "ok" || !IsCall(e.Tier) || e.Time.Before(from) || !e.Time.Before(to) {
			continue
		}
		p := by[e.Player]
		if p == nil {
			p = &AgentPlayer{Player: e.Player, First: e.Time.UTC(), Last: e.Time.UTC()}
			by[e.Player] = p
		}
		p.Calls++
		if e.Time.Before(p.First) {
			p.First = e.Time.UTC()
		}
		if e.Time.After(p.Last) {
			p.Last = e.Time.UTC()
		}
	}
	out := make([]AgentPlayer, 0, len(by))
	for _, p := range by {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Player < out[j].Player })
	return out[:min(len(out), limit)], nil
}

// Oldest implements Store.
func (r *Ring) Oldest(_ context.Context, tenant string) (oldest time.Time, _ error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.events {
		if e.Tenant == tenant && (oldest.IsZero() || e.Time.Before(oldest)) {
			oldest = e.Time.UTC()
		}
	}
	return oldest, nil
}
