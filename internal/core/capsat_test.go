package core

import (
	"math/rand/v2"
	"strconv"
	"testing"
	"time"
)

var day0 = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

func stamp(d time.Duration) string { return day0.Add(d).Format(time.RFC3339Nano) }

const hour = time.Hour

func TestCapsAt(t *testing.T) {
	base := Caps{PerDayCalls: 10, PerDayAmount: 300, AmountParam: "q", CooldownSeconds: 30, GamePerDayCalls: 1000, GamePerDayAmount: 9000}
	tool := Tool{Caps: base,
		CapsByGroup: map[string]GroupCaps{"new": {PerDayAmount: 50}, "subscriber": {PerDayAmount: 600, CooldownSeconds: 10}},
		Seasons: []Season{
			{From: stamp(hour), To: stamp(2 * hour), Caps: SeasonCaps{PerDayAmount: 900, PerDayCalls: 20, GamePerDayAmount: 50000},
				CapsByGroup: map[string]GroupCaps{"subscriber": {PerDayAmount: 1500}}},
			{From: "2027-01-01T03:00:00+01:00", To: stamp(3 * hour), Caps: SeasonCaps{CooldownSeconds: 5, GamePerDayCalls: 7000}},
		}}
	with := func(change func(c *Caps)) Caps { c := base; change(&c); return c }
	tests := []struct {
		name, group string
		at          time.Duration
		want        Caps
	}{
		{"none", "", 0, base},
		{"a group that nobody knows", "gone", 0, base},
		{"lower for a group", "new", 0, with(func(c *Caps) { c.PerDayAmount = 50 })},
		{"higher for a group", "subscriber", 0, with(func(c *Caps) { c.PerDayAmount, c.CooldownSeconds = 600, 10 })},
		{"just before a season", "", hour - 1, base},
		{"from is included", "", hour, with(func(c *Caps) { c.PerDayAmount, c.PerDayCalls, c.GamePerDayAmount = 900, 20, 50000 })},
		{"a group keeps its limit in a season", "new", hour, with(func(c *Caps) { c.PerDayAmount, c.PerDayCalls, c.GamePerDayAmount = 50, 20, 50000 })},
		{"the season names the group", "subscriber", hour, with(func(c *Caps) {
			c.PerDayAmount, c.PerDayCalls, c.CooldownSeconds, c.GamePerDayAmount = 1500, 20, 10, 50000
		})},
		{"to is not included, and the next one begins", "", 2 * hour, with(func(c *Caps) { c.CooldownSeconds, c.GamePerDayCalls = 5, 7000 })},
		{"afterwards", "", 3 * hour, base},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now := day0.Add(tt.at).In(time.FixedZone("x", 5*3600))
			if got := tool.CapsAt(tt.group, now); got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
	if tool.Caps != base {
		t.Error("the tool was changed")
	}
}

// The rule for one number, with every case that matters. The cooldown is the same the other way round.
func TestWhichLimitCounts(t *testing.T) {
	tests := []struct {
		name                          string
		tool, group, season, inSeason int // 0: not set
		want                          int
	}{
		{"only the tool", 50, 0, 0, 0, 50},
		{"the group raises", 50, 300, 0, 0, 300},
		{"the group lowers", 50, 20, 0, 0, 20},
		{"the season raises for players without a group", 50, 0, 90, 0, 90},
		{"the season lowers for players without a group", 50, 0, 10, 0, 10},
		{"a season that raises does not reach a group", 50, 300, 900, 0, 300},
		{"also not one with a lower limit", 50, 20, 90, 0, 20},
		{"a season that lowers holds for a group", 50, 300, 10, 0, 10},
		{"a group that is stricter still keeps its limit", 50, 5, 10, 0, 5},
		{"a season with the limit of the tool lowers nothing", 50, 300, 50, 0, 300},
		{"the season names the group and raises", 50, 300, 10, 600, 600},
		{"the season names the group and lowers", 50, 300, 900, 30, 30},
		{"the season names a group without a limit of its own", 50, 0, 10, 80, 80},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mirror := func(n int) int { // a stricter limit is a longer cooldown
				if n == 0 {
					return 0
				}
				return 1000 - n
			}
			tool := Tool{
				Caps:        Caps{PerDayCalls: tt.tool, PerDayAmount: int64(tt.tool), CooldownSeconds: mirror(tt.tool)},
				CapsByGroup: map[string]GroupCaps{"g": {tt.group, int64(tt.group), mirror(tt.group)}},
				Seasons: []Season{{From: stamp(0), To: stamp(hour),
					Caps:        SeasonCaps{PerDayCalls: tt.season, PerDayAmount: int64(tt.season), CooldownSeconds: mirror(tt.season)},
					CapsByGroup: map[string]GroupCaps{"g": {tt.inSeason, int64(tt.inSeason), mirror(tt.inSeason)}}}},
			}
			want := Caps{PerDayCalls: tt.want, PerDayAmount: int64(tt.want), CooldownSeconds: mirror(tt.want)}
			if got := tool.CapsAt("g", day0); got != want {
				t.Errorf("got %+v, want %+v", got, want)
			}
		})
	}
}

// What cannot be read must never give more than any reading of it.
func TestCapsAtNeverLoosensWhatItCannotRead(t *testing.T) {
	base := Caps{PerDayCalls: 10, CooldownSeconds: 30, GamePerDayCalls: 100}
	higher := SeasonCaps{PerDayCalls: 99, CooldownSeconds: 1, GamePerDayCalls: 999}
	lower := SeasonCaps{PerDayCalls: 2, CooldownSeconds: 300, GamePerDayCalls: 20}
	strict := Caps{PerDayCalls: 2, CooldownSeconds: 300, GamePerDayCalls: 20}
	good := Season{From: stamp(0), To: stamp(hour), Caps: higher}
	tests := []struct {
		name    string
		seasons []Season
		want    Caps
	}{
		{"higher, no zone", []Season{{From: "2027-01-01T00:00:00", To: stamp(hour), Caps: higher}}, base},
		{"higher, empty", []Season{{Caps: higher}}, base},
		{"lower, no zone", []Season{{From: stamp(0), To: "2027-02-01T00:00:00", Caps: lower}}, strict},
		{"lower, before one that runs", []Season{{From: "soon", Caps: lower}, good}, strict},
		{"lower, after one that runs", []Season{good, {From: "soon", Caps: lower}}, strict},
		{"two run", []Season{good, {From: stamp(0), To: stamp(hour), Caps: lower}}, strict},
		{"ends before it begins", []Season{{From: stamp(hour), To: stamp(-hour), Caps: higher}}, base},
		{"negative numbers are not set", []Season{{From: stamp(0), To: stamp(hour), Caps: SeasonCaps{PerDayCalls: -1, CooldownSeconds: -1}}}, base},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := (Tool{Caps: base, Seasons: tt.seasons}).CapsAt("", day0); got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

// reference is the rule of the design note written down once more without sharing code: every limit becomes a
// number where less is stricter, and "not set" is missing.
func reference(t Tool, group string, now time.Time) map[string]int64 {
	type layer map[string]int64
	set := func(calls int, amount int64, cooldown, gameCalls int, gameAmount int64) layer {
		l := layer{}
		for k, v := range map[string]int64{"calls": int64(calls), "amount": amount, "cooldown": -int64(cooldown), "game calls": int64(gameCalls), "game amount": gameAmount} {
			if v != 0 {
				l[k] = v
			}
		}
		return l
	}
	ofGroup := func(m map[string]GroupCaps) layer {
		g := m[group]
		return set(g.PerDayCalls, g.PerDayAmount, g.CooldownSeconds, 0, 0)
	}
	c := t.Caps
	tool, always := set(c.PerDayCalls, c.PerDayAmount, c.CooldownSeconds, c.GamePerDayCalls, c.GamePerDayAmount), ofGroup(t.CapsByGroup)
	season, named := layer{}, layer{}
	for _, s := range t.Seasons {
		from, _ := time.Parse(time.RFC3339, s.From)
		to, _ := time.Parse(time.RFC3339, s.To)
		if now.UnixNano() >= from.UnixNano() && now.UnixNano() < to.UnixNano() {
			season = set(s.Caps.PerDayCalls, s.Caps.PerDayAmount, s.Caps.CooldownSeconds, s.Caps.GamePerDayCalls, s.Caps.GamePerDayAmount)
			named = ofGroup(s.CapsByGroup)
		}
	}
	for k, s := range season {
		g, hasGroup := always[k]
		base, hasBase := tool[k]
		if k == "cooldown" && !hasBase {
			base, hasBase = 0, true // no cooldown is the loosest one
		}
		if hasGroup && (!hasBase || s < base) && s < g {
			always[k] = s
		}
	}
	out := map[string]int64{}
	for _, l := range []layer{tool, season, always, named} { // a later one replaces the earlier ones
		for k, v := range l {
			out[k] = v
		}
	}
	out["cooldown"] = -out["cooldown"]
	return out
}

func TestCapsAtAgainstASecondImplementation(t *testing.T) {
	seed := uint64(time.Now().UnixNano())               //nolint:gosec // any number will do
	r := rand.New(rand.NewPCG(seed, 1))                 //nolint:gosec // not for secrets
	n := func() int { return r.IntN(4) * r.IntN(1000) } // often 0
	names := []string{"", "a", "b", "c", "gone"}
	byGroup := func() map[string]GroupCaps {
		m := map[string]GroupCaps{}
		for _, g := range names[1:4] {
			if r.IntN(2) == 0 {
				m[g] = GroupCaps{n(), int64(n()), n()}
			}
		}
		return m
	}
	for i := range 50_000 {
		tool := Tool{Caps: Caps{n(), int64(n()), "q", n(), n(), int64(n())}, CapsByGroup: byGroup()}
		at := 0
		for s := range r.IntN(5) { // one after the other, sometimes touching
			from := at + r.IntN(3)
			at = from + 1 + r.IntN(5)
			zone := time.FixedZone("z", (r.IntN(27)-13)*3600)
			tool.Seasons = append(tool.Seasons, Season{Name: strconv.Itoa(s),
				From: day0.Add(time.Duration(from) * hour).In(zone).Format(time.RFC3339),
				To:   day0.Add(time.Duration(at) * hour).In(zone).Format(time.RFC3339),
				Caps: SeasonCaps{n(), int64(n()), n(), n(), int64(n())}, CapsByGroup: byGroup()})
		}
		r.Shuffle(len(tool.Seasons), func(i, j int) { tool.Seasons[i], tool.Seasons[j] = tool.Seasons[j], tool.Seasons[i] })
		group := names[r.IntN(len(names))]
		now := day0.Add(time.Duration(r.IntN(at+2))*hour - time.Duration(r.IntN(2)))
		want := reference(tool, group, now)
		got := tool.CapsAt(group, now)
		if int64(got.PerDayCalls) != want["calls"] || got.PerDayAmount != want["amount"] || int64(got.CooldownSeconds) != want["cooldown"] ||
			int64(got.GamePerDayCalls) != want["game calls"] || got.GamePerDayAmount != want["game amount"] || got.AmountParam != "q" {
			t.Fatalf("seed %d, round %d, group %q, %s: got %+v, want %v\n%+v", seed, i, group, now, got, want, tool)
		}
	}
}

func TestHasGroupCaps(t *testing.T) {
	g := map[string]GroupCaps{"a": {PerDayCalls: 1}}
	for name, tt := range map[string]struct {
		tool Tool
		want bool
	}{
		"none":        {Tool{Seasons: []Season{{Name: "x"}}}, false},
		"always":      {Tool{CapsByGroup: g}, true},
		"in a season": {Tool{Seasons: []Season{{}, {CapsByGroup: g}}}, true},
	} {
		if got := tt.tool.HasGroupCaps(); got != tt.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// A call pays for this, with the most seasons that a tool may have.
func BenchmarkCapsAt(b *testing.B) {
	tool := Tool{Caps: Caps{PerDayCalls: 1}}
	for i := range 20 {
		tool.Seasons = append(tool.Seasons, Season{From: stamp(time.Duration(i) * hour), To: stamp(time.Duration(i+1) * hour)})
	}
	b.ReportAllocs()
	for b.Loop() {
		tool.CapsAt("", day0)
	}
}
