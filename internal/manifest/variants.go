package manifest

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
)

// Bounds of groups and seasons.
const (
	MaxGroups     = 20
	MaxSeasons    = 20 // of one tool
	MaxSeason     = 92 * 24 * time.Hour
	MaxSeasonName = 64 // characters
)

// variantProblems checks what gives other limits to a group of players or for a time.
func (m *Manifest) variantProblems(add func(format string, a ...any)) {
	if len(m.Groups) > MaxGroups {
		add("groups: at most %d, got %d", MaxGroups, len(m.Groups))
	}
	declared := map[string]bool{}
	for i, g := range m.Groups {
		if !nameRe.MatchString(g) {
			add("groups[%d] (%.80q): name must match %s", i, g, nameRe)
		}
		if declared[g] {
			add("groups[%d] (%.80q): duplicate group", i, g)
		}
		declared[g] = true
	}
	for i := range m.Tools {
		v := variants{tool: &m.Tools[i], declared: declared}
		v.add = func(format string, a ...any) {
			add("tools[%d] (%.80q): "+format, append([]any{i, m.Tools[i].Name}, a...)...)
		}
		v.check()
	}
}

// variants checks one tool.
type variants struct {
	tool     *core.Tool
	declared map[string]bool
	add      func(format string, a ...any)
}

func (v variants) check() {
	t := v.tool
	if t.Tier == core.TierRead && t.HasGroupCaps() {
		v.add("read tools take no caps_by_group")
	}
	v.groups("caps_by_group", t.CapsByGroup)
	if len(t.Seasons) > MaxSeasons {
		v.add("seasons: at most %d, got %d", MaxSeasons, len(t.Seasons))
		return // the rest would take long for a very long list
	}
	readable := t.HasGroupCaps() || len(t.Seasons) > 0 // otherwise there is nothing to combine
	type span struct {
		at       int
		from, to time.Time
	}
	var spans []span
	for i, s := range t.Seasons {
		if n := utf8.RuneCountInString(s.Name); n > MaxSeasonName || strings.TrimSpace(s.Name) == "" || strings.ContainsFunc(s.Name, unicode.IsControl) {
			v.add("seasons[%d] (%.80q): needs a name of 1 to %d characters on one line", i, s.Name, MaxSeasonName)
		}
		c := s.Caps
		v.limits(seasonField(i, s, "caps"), c.PerDayCalls, c.PerDayAmount, c.CooldownSeconds, c.GamePerDayCalls, c.GamePerDayAmount)
		v.groups(seasonField(i, s, "caps_by_group"), s.CapsByGroup)
		from, to, err := s.Times()
		switch {
		case err != nil:
			v.add("seasons[%d] (%.80q): from and to must be times with a zone, like 2027-01-10T00:00:00Z, got %.40q and %.40q", i, s.Name, s.From, s.To)
			readable = false
			continue
		case !from.Before(to):
			v.add("seasons[%d] (%.80q): to must be after from", i, s.Name)
			readable = false
			continue
		case to.Sub(from) > MaxSeason:
			v.add("seasons[%d] (%.80q): at most %d days long", i, s.Name, int(MaxSeason.Hours()/24))
		}
		spans = append(spans, span{i, from, to})
	}
	slices.SortStableFunc(spans, func(a, b span) int { return a.from.Compare(b.from) })
	for i := 1; i < len(spans); i++ {
		if a, b := spans[i-1], spans[i]; b.from.Before(a.to) {
			v.add("seasons[%d] (%.80q) and seasons[%d] (%.80q) overlap", a.at, t.Seasons[a.at].Name, b.at, t.Seasons[b.at].Name)
			readable = false
		}
	}
	if readable { // otherwise nobody knows which limits count when
		v.gameLimits()
	}
}

func seasonField(i int, s core.Season, field string) string {
	return fmt.Sprintf("seasons[%d] (%.80q): %s", i, s.Name, field)
}

func (v variants) groups(where string, byGroup map[string]core.GroupCaps) {
	for _, g := range slices.Sorted(maps.Keys(byGroup)) {
		if !v.declared[g] {
			v.add("%s: group %.80q is not in groups", where, g)
			continue
		}
		c := byGroup[g]
		v.limits(fmt.Sprintf("%s.%.80s", where, g), c.PerDayCalls, c.PerDayAmount, c.CooldownSeconds, 0, 0)
	}
}

// limits allows other numbers only for limits that the tool has for everybody.
func (v variants) limits(where string, calls int, amount int64, cooldown, gameCalls int, gameAmount int64) {
	base := v.tool.Caps
	for _, l := range []struct {
		field     string
		now, have int64
	}{
		{"per_day_calls", int64(calls), int64(base.PerDayCalls)},
		{"per_day_amount", amount, base.PerDayAmount},
		{"cooldown_seconds", int64(cooldown), int64(base.CooldownSeconds)},
		{"game_per_day_calls", int64(gameCalls), int64(base.GamePerDayCalls)},
		{"game_per_day_amount", gameAmount, base.GamePerDayAmount},
	} {
		switch {
		case l.now < 0:
			v.add("%s.%s must not be negative", where, l.field)
		case l.now > core.MaxLimit:
			v.add("%s.%s must not be above %d", where, l.field, int64(core.MaxLimit))
		case l.field == "cooldown_seconds" && l.now > core.MaxCooldownSeconds:
			v.add("%s.%s must not be above %d, which is 10 years", where, l.field, core.MaxCooldownSeconds)
		case l.now > 0 && strings.HasPrefix(l.field, "game_") && v.tool.Backend == core.BackendRelay:
			v.add("%s.%s: relay tools take no limit for the game, because the player's own client says what happened", where, l.field)
		case l.now > 0 && l.have <= 0:
			v.add("%s.%s needs caps.%s, because a player without a group and outside of a season must have a limit too", where, l.field, l.field)
		}
	}
}

// gameLimits checks for every season and every group that a few players cannot use up the day for everybody.
// The caps of the tool alone are checked in problems, so what is wrong there is not said again.
func (v variants) gameLimits() {
	if len(v.declared) > MaxGroups || len(gameCapProblems(v.tool.Caps)) > 0 { // already an error
		return
	}
	for _, c := range combinations(*v.tool) {
		for _, p := range gameCapProblems(c.caps) {
			v.add("%s: %s", c.when, p)
		}
	}
}

// combination is what CapsAt gives for a season or none, and a group or none.
type combination struct {
	when string
	caps core.Caps
}

// combinations has all of them except the caps of the tool alone. A group appears where something names it. A
// season whose times cannot be read is left out.
func combinations(t core.Tool) (out []combination) {
	always := t
	always.Seasons = nil
	for _, g := range slices.Sorted(maps.Keys(t.CapsByGroup)) {
		out = append(out, combination{fmt.Sprintf("caps_by_group.%.80s", g), always.CapsAt(g, time.Time{})})
	}
	for i, s := range t.Seasons {
		from, _, err := s.Times()
		if err != nil {
			continue
		}
		only := t
		only.Seasons = t.Seasons[i : i+1]
		when := fmt.Sprintf("seasons[%d] (%.80q)", i, s.Name)
		out = append(out, combination{when, only.CapsAt("", from)})
		named := maps.Clone(t.CapsByGroup)
		if named == nil {
			named = map[string]core.GroupCaps{}
		}
		maps.Copy(named, s.CapsByGroup)
		for _, g := range slices.Sorted(maps.Keys(named)) {
			out = append(out, combination{fmt.Sprintf("%s, group %.80s", when, g), only.CapsAt(g, from)})
		}
	}
	return out
}

// Warnings says what is allowed and rarely meant: a group with a stricter limit than players without a group
// have. The gateway cannot tell a player without a group from one that the studio has not told it about yet. So
// the strict limit belongs in caps, and groups raise it. The manifest has to be valid.
func (m *Manifest) Warnings() []string {
	var out found
	for i, t := range m.Tools {
		compare := func(where string, byGroup map[string]core.GroupCaps, without core.Caps) {
			for _, g := range slices.Sorted(maps.Keys(byGroup)) {
				c := byGroup[g]
				for _, l := range []struct {
					field        string
					group, other int64
					stricter     bool
				}{
					{"per_day_calls", int64(c.PerDayCalls), int64(without.PerDayCalls), c.PerDayCalls < without.PerDayCalls},
					{"per_day_amount", c.PerDayAmount, without.PerDayAmount, c.PerDayAmount < without.PerDayAmount},
					{"cooldown_seconds", int64(c.CooldownSeconds), int64(without.CooldownSeconds), c.CooldownSeconds > without.CooldownSeconds},
				} {
					if l.group > 0 && l.stricter {
						out.add("tools[%d] (%.80q): %s.%s.%s (%d) is stricter than what players without a group have (%d). A player the gateway was not told about gets the looser limit. Put the strict limit in caps and raise it for groups",
							i, t.Name, where, g, l.field, l.group, l.other)
					}
				}
			}
		}
		always := t
		always.Seasons = nil
		compare("caps_by_group", t.CapsByGroup, always.CapsAt("", time.Time{}))
		for j, s := range t.Seasons {
			if from, _, err := s.Times(); err == nil {
				compare(seasonField(j, s, "caps_by_group"), s.CapsByGroup, t.CapsAt("", from))
			}
		}
	}
	return out.list()
}
