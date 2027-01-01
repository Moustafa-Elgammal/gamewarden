package compare

import (
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"strconv"
	"strings"
	"time"
)

// MinGroup is the smallest group that gets numbers.
const MinGroup = 30

// Report is the two groups next to each other. It has no player in it.
type Report struct {
	From          string     `json:"from"`
	To            string     `json:"to"`
	SearchedFrom  string     `json:"searched_from"`
	OldestEvent   *time.Time `json:"oldest_event,omitempty"`
	MinGroup      int        `json:"min_group"`
	WithAgent     Group      `json:"with_agent"`
	WithoutAgent  Group      `json:"without_agent"`
	UsedBefore    int        `json:"used_agent_before"`        // players in neither group
	AgentsNotFile int        `json:"agent_players_not_in_csv"` // players with an agent that the file does not have
	// Difference is the change of the group with an agent minus the change of the other. Nil when a group is too small.
	Difference *Difference `json:"difference,omitempty"`
	Notes      []string    `json:"notes"`
}

// Group is one of the two. Numbers is nil when it is smaller than MinGroup.
type Group struct {
	Players int      `json:"players"`
	Numbers *Numbers `json:"numbers,omitempty"`
}

// Numbers of a group. Averages are for each player.
type Numbers struct {
	ActiveBefore int     `json:"active_before"` // players with an active day before
	StayedActive int     `json:"stayed_active"` // those of them with an active day after, too
	ActiveDays   Average `json:"active_days"`
	Spend        Average `json:"spend"`
}

// Average is before, after, and after minus before.
type Average struct {
	Before json.Number `json:"before"`
	After  json.Number `json:"after"`
	Change json.Number `json:"change"`
}

// Difference of the changes.
type Difference struct {
	ActiveDays Range `json:"active_days"`
	Spend      Range `json:"spend"`
}

// Range is a value with its 95 percent range. Low and High are nil when every player changed by the same.
type Range struct {
	Value json.Number  `json:"value"`
	Low   *json.Number `json:"low_95,omitempty"`
	High  *json.Number `json:"high_95,omitempty"`
}

type metric struct{ before, after, change sums }

func (m *metric) add(before, after int64) {
	m.before.add(before)
	m.after.add(after)
	m.change.add(after - before)
}

type tally struct {
	players, active, stayed int
	days, spend             metric
}

func (t *tally) add(p Player) {
	t.players++
	if p.DaysBefore > 0 {
		t.active++
		if p.DaysAfter > 0 {
			t.stayed++
		}
	}
	t.days.add(p.DaysBefore, p.DaysAfter)
	t.spend.add(p.SpendBefore, p.SpendAfter)
}

const moneyUnit = 1_000_000 // millionths, see moneyDecimals

// number rounds v/unit to decimals places, half away from zero.
func number(v *big.Rat, unit int64, decimals int) json.Number {
	s := new(big.Rat).Quo(v, new(big.Rat).SetInt64(unit)).FloatString(decimals)
	if strings.Trim(s, "-0.") == "" {
		s = strings.TrimPrefix(s, "-")
	}
	return json.Number(s)
}

// Averages have enough places for a small change.
const places = 4

func (m *metric) average(unit int64) Average {
	return Average{Before: number(m.before.mean(), unit, places), After: number(m.after.mean(), unit, places), Change: number(m.change.mean(), unit, places)}
}

func (t *tally) group() Group {
	g := Group{Players: t.players}
	if t.players >= MinGroup {
		g.Numbers = &Numbers{ActiveBefore: t.active, StayedActive: t.stayed, ActiveDays: t.days.average(1), Spend: t.spend.average(moneyUnit)}
	}
	return g
}

func difference(a, b *sums, unit int64) Range {
	d := new(big.Rat).Sub(a.mean(), b.mean())
	out := Range{Value: number(d, unit, places)}
	if half, _, ok := welch(a, b); ok {
		h := new(big.Rat)
		h.SetFloat64(half)
		low, high := number(new(big.Rat).Sub(d, h), unit, places), number(h.Add(d, h), unit, places)
		out.Low, out.High = &low, &high
	}
	return out
}

// Build joins the two. A player whose first known call was before their group_date used an agent in the time
// "before" already, or even earlier. That time then shows no life without an agent, so the player is in neither group.
func Build(agents *Agents, players []Player) *Report {
	calls := make(map[string]time.Time, len(agents.Players))
	for _, p := range agents.Players {
		calls[p.Player] = p.First
	}
	r := &Report{From: agents.From, To: agents.To, SearchedFrom: agents.Searched, OldestEvent: agents.Oldest, MinGroup: MinGroup, Notes: []string{}}
	var with, without tally
	found := 0
	for _, p := range players {
		first, used := calls[p.ID]
		switch {
		case !used:
			without.add(p)
			continue
		case first.Before(p.Date):
			r.UsedBefore++
		default:
			with.add(p)
		}
		found++
	}
	r.AgentsNotFile = len(calls) - found
	r.WithAgent, r.WithoutAgent = with.group(), without.group()
	if r.WithAgent.Numbers != nil && r.WithoutAgent.Numbers != nil {
		r.Difference = &Difference{ActiveDays: difference(&with.days.change, &without.days.change, 1),
			Spend: difference(&with.spend.change, &without.spend.change, moneyUnit)}
	}
	r.notes(len(calls), found)
	return r
}

// The words that every report has.
const (
	notProof = "This is a comparison, not a proof. Players who link an agent are often the keener ones, and would perhaps have " +
		"stayed longer and spent more without it. Comparing the change and not the level helps, and is not enough."
	fairTest = "A fair test: choose a random half of the players, offer the agent only to them, and compare the whole halves, " +
		"also the players who were offered it and did not use it."
	fewBig = "A few players who spend very much can move the average spend and its range."
)

func (r *Report) notes(agents, found int) {
	from, _ := time.Parse(time.DateOnly, r.From) // checked when the file was read
	searched, _ := time.Parse(time.DateOnly, r.SearchedFrom)
	add := func(format string, a ...any) { r.Notes = append(r.Notes, fmt.Sprintf(format, a...)) }
	r.Notes = append(r.Notes, notProof, fairTest)
	switch {
	case r.OldestEvent == nil:
		add("The gateway had no events at all. Use of an agent cannot be seen, so some players may be in the wrong group.")
	case r.OldestEvent.After(from):
		add("The gateway's oldest event is of %s, after the range begins. If it deleted older ones (--audit-retention), players with an "+
			"agent are missing from their group and are counted as players without one.", r.OldestEvent.UTC().Format("2006-01-02 15:04 UTC"))
	case r.OldestEvent.After(searched):
		add("The gateway's oldest event is of %s, and not of %s, where the search began. Earlier use of an agent cannot be seen, so some "+
			"players may be in the wrong group. Events are kept for --audit-retention, 30 days if nobody changed it.",
			r.OldestEvent.UTC().Format("2006-01-02 15:04 UTC"), r.SearchedFrom)
	}
	if r.UsedBefore > 0 {
		add("Players who used an agent already before their group_date are in neither group, because their time before is not one without an agent: %d.", r.UsedBefore)
	}
	if agents > 0 && found == 0 {
		add("No player with an agent is in the CSV. Check that it has the same player ids as the gateway.")
	}
	if r.WithAgent.Numbers == nil || r.WithoutAgent.Numbers == nil {
		add("A group with fewer than %d players gets no numbers, and then there is no difference to show.", MinGroup)
	} else {
		r.Notes = append(r.Notes, fewBig)
		if r.Difference.ActiveDays.Low == nil || r.Difference.Spend.Low == nil {
			add("Where there is no range, the players of each group all changed by the same.")
		}
	}
}

// short rounds a number of the report for people.
func short(n json.Number) string {
	v, ok := new(big.Rat).SetString(n.String())
	if !ok {
		return "?"
	}
	return number(v, 1, 2).String()
}

func signed(n json.Number) string {
	s := short(n)
	if s[0] != '-' && strings.Trim(s, "0.") != "" {
		s = "+" + s
	}
	return s
}

// Text writes the report for people.
func (r *Report) Text(w io.Writer) error {
	var b strings.Builder
	line := func(format string, a ...any) { b.WriteString(strings.TrimRight(fmt.Sprintf(format, a...), " ") + "\n") }
	row := func(name string, cell func(*Numbers) string) {
		cells := [2]string{}
		for i, g := range []Group{r.WithAgent, r.WithoutAgent} {
			if cells[i] = "-"; g.Numbers != nil {
				cells[i] = cell(g.Numbers)
			}
		}
		line("%-26s  %18s  %18s", name, cells[0], cells[1])
	}
	line("Players with and without an agent, %s to %s (UTC days)\n", r.From, r.To)
	line("%-26s  %18s  %18s", "", "with an agent", "without")
	line("%-26s  %18d  %18d", "players", r.WithAgent.Players, r.WithoutAgent.Players)
	row("active before", func(n *Numbers) string { return strconv.Itoa(n.ActiveBefore) })
	row("  and stayed active", func(n *Numbers) string {
		if n.ActiveBefore == 0 {
			return "0"
		}
		return fmt.Sprintf("%d (%.1f%%)", n.StayedActive, 100*float64(n.StayedActive)/float64(n.ActiveBefore))
	})
	for _, m := range []struct {
		name string
		of   func(*Numbers) Average
	}{{"active days", func(n *Numbers) Average { return n.ActiveDays }}, {"spend", func(n *Numbers) Average { return n.Spend }}} {
		row(m.name+", before", func(n *Numbers) string { return short(m.of(n).Before) })
		row(m.name+", after", func(n *Numbers) string { return short(m.of(n).After) })
		row(m.name+", change", func(n *Numbers) string { return signed(m.of(n).Change) })
	}
	line("\nActive days and spend are averages for each player of the group.")
	line("In neither group, because they used an agent before: %d", r.UsedBefore)
	line("Players with an agent who are not in the CSV: %d", r.AgentsNotFile)
	if r.Difference != nil {
		line("\nDifference of the changes, with an agent minus without, and its 95 percent range:")
		for _, d := range []struct {
			name string
			Range
		}{{"active days", r.Difference.ActiveDays}, {"spend", r.Difference.Spend}} {
			text := "no range"
			if d.Low != nil {
				text = signed(*d.Low) + " to " + signed(*d.High)
				if strings.HasPrefix(d.Low.String(), "-") != strings.HasPrefix(d.High.String(), "-") {
					text += " (it includes 0, so there may be no difference)"
				}
			}
			line("%-26s  %18s  %s", d.name, signed(d.Value), text)
		}
	}
	line("")
	for _, n := range r.Notes {
		line("%s", wrap("* "+n, 100))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// wrap breaks text at spaces, and indents all lines but the first.
func wrap(s string, width int) string {
	var b strings.Builder
	n := 0
	for i, word := range strings.Fields(s) {
		switch {
		case i == 0:
		case n+1+len(word) > width:
			b.WriteString("\n  ")
			n = 2
		default:
			b.WriteByte(' ')
			n++
		}
		b.WriteString(word)
		n += len(word)
	}
	return b.String()
}
