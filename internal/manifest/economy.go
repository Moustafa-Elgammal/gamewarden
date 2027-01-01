package manifest

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
)

// MaxUnit is the longest economy.unit, in characters.
const MaxUnit = 32

// GameLimit is a limit for the whole game, and how many players at their own limit use it up.
type GameLimit struct {
	Tool, Name       string // of the field in caps
	Limit, PerPlayer int64  // PerPlayer is the largest limit that a player can have
	Players          int64
}

// GameLimits lists the limits for the game of a valid manifest. When groups or seasons change them, it is the
// combination that the fewest players use up.
func (m *Manifest) GameLimits() (out []GameLimit) {
	for _, t := range m.Tools {
		worst := gameLimits(t.Caps)
		for _, c := range combinations(t) {
			for i, l := range gameLimits(c.caps) {
				if l.players() > 0 && l.players() < worst[i].players() {
					worst[i] = l
				}
			}
		}
		for _, l := range worst {
			if n := l.players(); n > 0 {
				l.Tool, l.Players = t.Name, n
				out = append(out, l)
			}
		}
	}
	return out
}

// players is how many use up the limit, rounded up. 0 is without a limit.
func (l GameLimit) players() int64 {
	if l.Limit <= 0 || l.PerPlayer <= 0 {
		return 0
	}
	return (l.Limit-1)/l.PerPlayer + 1
}

func gameLimits(c core.Caps) []GameLimit {
	return []GameLimit{
		{Name: "game_per_day_calls", Limit: int64(c.GamePerDayCalls), PerPlayer: int64(c.PerDayCalls)},
		{Name: "game_per_day_amount", Limit: c.GamePerDayAmount, PerPlayer: c.PerDayAmount},
	}
}

// gameCapProblems returns what is wrong with the limits for the whole game in c. Anything that replaces numbers of
// caps for some players or for a time checks the result with it, once for each combination.
func gameCapProblems(c core.Caps) (out []string) {
	for _, l := range gameLimits(c) {
		switch {
		case l.Limit <= 0:
		case l.Limit > core.MaxLimit:
			out = append(out, fmt.Sprintf("caps.%s must not be larger than %d", l.Name, int64(core.MaxLimit)))
		case l.PerPlayer <= 0:
			out = append(out, fmt.Sprintf("caps.%s needs caps.%s, or one player could use up the day for everybody", l.Name, strings.TrimPrefix(l.Name, "game_")))
		case l.Limit/core.MinGamePlayers < l.PerPlayer: // a product could overflow
			out = append(out, fmt.Sprintf("caps.%s is %d, but must be at least %d times caps.%s, which is %d. Otherwise a few players could use up the day for everybody",
				l.Name, l.Limit, core.MinGamePlayers, strings.TrimPrefix(l.Name, "game_"), l.PerPlayer))
		}
	}
	return out
}

// amountParamCounts reports whether caps.amount_param names a param that every call has with a number of 0 or
// more, so that it can be added up.
func amountParamCounts(t core.Tool) bool {
	p, ok := t.Params[t.Caps.AmountParam]
	return ok && p.Type == "integer" && !p.Optional && p.Min != nil && *p.Min >= 0
}

// economyProblems returns what is wrong with the economy field of t.
func economyProblems(t core.Tool) (out []string) {
	e := t.Economy
	if e == nil {
		return nil
	}
	add := func(format string, a ...any) { out = append(out, fmt.Sprintf(format, a...)) }
	if t.Tier == core.TierRead {
		add("read tools change nothing, so they take no economy")
	}
	if e.Flow != core.FlowIn && e.Flow != core.FlowOut {
		add("economy.flow must be %q (into the game) or %q (out of it), got %.80q", core.FlowIn, core.FlowOut, e.Flow)
	}
	if n := utf8.RuneCountInString(e.Unit); n < 1 || n > MaxUnit || !plain(e.Unit) {
		add("economy.unit must be 1 to %d characters that can be printed, without spaces at the ends, got %.80q", MaxUnit, e.Unit)
	}
	switch {
	case e.ResultField != "" && t.Backend == core.BackendRelay:
		add("economy.result_field is not for relay tools: the player's own client writes that answer")
	case e.ResultField != "" && !plain(e.ResultField):
		add("economy.result_field must be the name of a field in the game's answer, got %.80q", e.ResultField)
	case e.ResultField == "" && t.Caps.AmountParam == "" && t.Backend == core.BackendRelay:
		add("economy needs caps.amount_param, so that there is something to add up")
	case e.ResultField == "" && t.Caps.AmountParam == "":
		add("economy needs economy.result_field or caps.amount_param, so that there is something to add up")
	case e.ResultField == "" && !amountParamCounts(t):
		add("economy adds up caps.amount_param, so it must name an integer param with min of 0 or more that is not optional, got %.80q", t.Caps.AmountParam)
	}
	return out
}

// plain reports whether s can be read by a person as it is: no control or invisible characters, and no spaces
// that make two texts look the same.
func plain(s string) bool {
	return s == strings.TrimSpace(s) && !strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) })
}
