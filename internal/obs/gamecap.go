package obs

import (
	"sync"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
)

// gameCaps reports how much of the limits for the whole game is used:
//
//	gamewarden_game_cap_used_ratio{tool,kind}   kind is calls or amount, from 0 to 1
//
// It knows what the last Reserve of this replica saw. Once that day is over, the value is 0. Only tools whose
// limits in the manifest have such a limit have a series, so the labels are as many as the manifest has.
type gameCaps struct {
	mu   sync.Mutex
	now  func() time.Time
	caps map[string]core.Caps      // of the tools in the manifest that have a limit for the game
	last map[string]policy.GameUse // by tool, only those in caps
}

func newGameCaps(r *Registry, now func() time.Time) *gameCaps {
	g := &gameCaps{now: now, last: map[string]policy.GameUse{}}
	ratio := r.NewGauge("gamewarden_game_cap_used_ratio", "How much of a tool's daily limit for all players together is used, from 0 to 1, by kind (calls, amount). Seen by the last call on this replica.", "tool", "kind")
	r.OnScrape(func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		today := g.today()
		ratio.Clear()
		for tool, u := range g.last {
			caps := g.caps[tool]
			if u.Day < today {
				u.Calls, u.Amount = 0, 0
			}
			if caps.GamePerDayCalls > 0 && u.CallsCap > 0 {
				ratio.Set(share(u.Calls, u.CallsCap), tool, "calls")
			}
			if caps.GamePerDayAmount > 0 && u.AmountCap > 0 {
				ratio.Set(share(u.Amount, u.AmountCap), tool, "amount")
			}
		}
	})
	return g
}

// share is at most 1: a limit that was lowered may be below what is used.
func share(used, limit int64) float64 { return min(float64(used)/float64(limit), 1) }

func (g *gameCaps) today() string { return g.now().UTC().Format("2006-01-02") }

// ObserveTools implements gateway.GameObserver. What a tool no longer limits is forgotten.
func (g *gameCaps) ObserveTools(tools []core.Tool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.caps = map[string]core.Caps{}
	for _, t := range tools {
		if t.Caps.ForGame() {
			g.caps[t.Name] = t.Caps
		}
	}
	for tool := range g.last {
		if _, ok := g.caps[tool]; !ok {
			delete(g.last, tool)
		}
	}
}

// ObserveGameUse implements gateway.GameObserver.
func (g *gameCaps) ObserveGameUse(tool string, u policy.GameUse) {
	g.mu.Lock()
	defer g.mu.Unlock()
	// A call from before midnight may report late, and one from before a manifest change too.
	if _, limited := g.caps[tool]; limited && u.Day >= g.last[tool].Day {
		g.last[tool] = u
	}
}
