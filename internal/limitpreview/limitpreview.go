// Package limitpreview answers what limits on calls a day and cooldowns would have refused, by replaying
// recorded calls against them. It is about the past only: with other limits, players would have done
// other things.
package limitpreview

import (
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
)

// Limit is what a tool would be limited to. 0 means no limit.
type Limit struct {
	Tool                         string
	PerDayCalls, CooldownSeconds int
}

// KeepsReservation reports whether a recorded call kept its place in the caps and started the
// cooldown. It is the only place that knows this. It must agree with internal/gateway.
//
// A call that was cut off may have changed the game, so it counts like one that succeeded.
func KeepsReservation(outcome, code string) bool {
	return outcome == "ok" || (outcome == "error" && code == "outcome_unknown")
}

// refusedByLimits reports whether the tool's limits of that time refused a recorded call. The limit a
// minute is not one of them: it is the gateway's, not the tool's. The limits for the whole game are, though New
// takes none: how much all players used is not in the calls of some of them.
func refusedByLimits(outcome, code string) bool {
	if outcome != "denied" {
		return false
	}
	switch code {
	case "cooldown", "daily_call_cap", "daily_amount_cap", "game_daily_call_cap", "game_daily_amount_cap":
		return true
	}
	return false
}

// Tool is the result for one tool.
type Tool struct {
	Name            string `json:"name"`
	Calls           int64  `json:"calls"`            // judged
	Players         int64  `json:"players"`          // who made them
	RefusedCooldown int64  `json:"refused_cooldown"` // judged calls that the new limits refuse, by the first rule that does
	RefusedDay      int64  `json:"refused_day"`
	PlayersRefused  int64  `json:"players_refused"` // with at least one of those
	RefusedBefore   int64  `json:"refused_before"`  // refused by the limits of that time, so not judged
}

// Result is what a Replay found.
type Result struct {
	First, Last    time.Time // of the calls that were looked at, judged or not. Zero without any
	PlayersRefused int64     // across all tools, each counted once
	Tools          []Tool    // in the order of the limits
}

type pair struct {
	tool   int
	player string
}

// use is what one player used of one tool.
type use struct {
	day     int64 // UTC, days since 1970
	calls   int   // kept on that day
	until   time.Time
	refused bool
}

// Replay judges calls one after the other, the way policy.Policy's Reserve does.
type Replay struct {
	limits   []Limit
	at       map[string]int // index in limits and in result.Tools
	uses     map[pair]*use
	refused  map[string]struct{} // players
	maxPairs int
	result   Result
}

// New returns a Replay for limits, one for each tool. It remembers at most maxPairs pairs of player and tool.
func New(limits []Limit, maxPairs int) *Replay {
	r := &Replay{limits: limits, at: map[string]int{}, uses: map[pair]*use{}, refused: map[string]struct{}{},
		maxPairs: maxPairs, result: Result{Tools: make([]Tool, len(limits))}}
	for i, l := range limits {
		r.at[l.Tool] = i
		r.result.Tools[i].Name = l.Tool
	}
	return r
}

// Add takes the next call, oldest first. False means that the bound is reached and c is not counted.
func (r *Replay) Add(c audit.Call) bool {
	i, ok := r.at[c.Tool]
	if !ok {
		return true
	}
	l, t := r.limits[i], &r.result.Tools[i]
	if KeepsReservation(c.Outcome, c.Code) {
		who := pair{i, c.Player}
		u := r.uses[who]
		if u == nil {
			if len(r.uses) >= r.maxPairs {
				return false
			}
			u = &use{}
			r.uses[who] = u
			t.Players++
		}
		t.Calls++
		if refused := u.judge(l, t, c.Time); refused != nil {
			*refused++
			r.refused[c.Player] = struct{}{}
			if !u.refused {
				u.refused = true
				t.PlayersRefused++
			}
		}
	} else if refusedByLimits(c.Outcome, c.Code) {
		t.RefusedBefore++
	}
	if r.result.First.IsZero() {
		r.result.First = c.Time
	}
	r.result.Last = c.Time
	return true
}

// judge keeps the call and returns nil, or returns the count of refused calls in t that it belongs to. A
// refused call uses nothing.
func (u *use) judge(l Limit, t *Tool, at time.Time) *int64 {
	if l.CooldownSeconds > 0 && at.Before(u.until) {
		return &t.RefusedCooldown
	}
	if day := at.Unix() / 86400; day != u.day {
		u.day, u.calls = day, 0
	}
	if l.PerDayCalls > 0 && u.calls >= l.PerDayCalls {
		return &t.RefusedDay
	}
	u.calls++
	u.until = at.Add(time.Duration(l.CooldownSeconds) * time.Second)
	return nil
}

// Result is what was found so far.
func (r *Replay) Result() Result {
	out := r.result
	out.PlayersRefused = int64(len(r.refused))
	out.Tools = append([]Tool{}, r.result.Tools...)
	return out
}
