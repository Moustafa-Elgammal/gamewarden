package manifest

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

const season = `seasons: [{name: winter-event, from: 2027-01-10T00:00:00Z, to: 2027-01-20T00:00:00Z`

// variantDoc is a manifest with one action tool, with extra as more of its fields.
func variantDoc(groups, caps, extra string) string {
	return "version: 1\ngroups: " + groups + `
tools:
  - name: sell_resource
    description: Sell.
    tier: medium
    caps: {` + caps + `}
    http: {method: POST, url: /s}
    params: {quantity: {type: integer, min: 1, max: 1000}}
    ` + strings.ReplaceAll(extra, "\n", "\n    ") + "\n"
}

const (
	twoGroups = "[new, subscriber]"
	someCaps  = "per_day_calls: 10, per_day_amount: 300, amount_param: quantity, game_per_day_amount: 10000"
)

// The example of the design note, with times that have no quotes, in every way a manifest is read.
func TestVariantsFromYAML(t *testing.T) {
	doc := variantDoc("[established, subscriber]", "per_day_amount: 50, amount_param: quantity, game_per_day_amount: 2000000", `caps_by_group:
  established: {per_day_amount: 300}
  subscriber: {per_day_amount: 600}
seasons:
  - name: winter-event
    from: 2027-01-10T00:00:00Z
    to: 2027-01-20T00:00:00+01:00
    caps: {per_day_amount: 900, game_per_day_amount: 5000000}
    caps_by_group: {subscriber: {per_day_amount: 1500}}`)
	read := map[string]func() (*Manifest, []string, error){
		"ParseYAML":  func() (*Manifest, []string, error) { m, err := ParseYAML(strings.NewReader(doc)); return m, nil, err },
		"ParseDraft": func() (*Manifest, []string, error) { return ParseDraft(strings.NewReader(doc), true) },
		"ParseInUse": func() (*Manifest, []string, error) { return ParseInUse(strings.NewReader(doc), true) },
		"as JSON": func() (*Manifest, []string, error) {
			m, err := ParseYAML(strings.NewReader(doc))
			if err != nil {
				return nil, nil, err
			}
			raw, err := m.Marshal()
			if err != nil {
				return nil, nil, err
			}
			m, err = Parse(strings.NewReader(string(raw)))
			return m, nil, err
		},
	}
	for name, parse := range read {
		t.Run(name, func(t *testing.T) {
			m, breaks, err := parse()
			if err != nil || len(breaks) > 0 {
				t.Fatal(err, breaks)
			}
			if s := m.Tools[0].Seasons[0]; len(m.Groups) != 2 || s.From != "2027-01-10T00:00:00Z" || s.To != "2027-01-20T00:00:00+01:00" {
				t.Fatalf("%+v", m)
			}
			in, before := time.Date(2027, 1, 19, 22, 59, 59, 0, time.UTC), time.Date(2027, 1, 9, 0, 0, 0, 0, time.UTC)
			for _, tt := range []struct {
				group string
				at    time.Time
				want  int64
			}{{"", before, 50}, {"established", before, 300}, {"subscriber", before, 600}, {"", in, 900}, {"established", in, 300}, {"subscriber", in, 1500}, {"subscriber", in.Add(time.Second), 600}} {
				if got := m.Tools[0].CapsAt(tt.group, tt.at).PerDayAmount; got != tt.want {
					t.Errorf("%q at %s: %d, want %d", tt.group, tt.at, got, tt.want)
				}
			}
		})
	}
}

func TestVariantRules(t *testing.T) {
	many := func(n int, f string) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, f, i)
		}
		return b.String()
	}
	days := func(n int) string { // n seasons of a day each, touching
		var b strings.Builder
		for i := range n {
			d := time.Date(2027, 1, 1+i, 0, 0, 0, 0, time.UTC)
			fmt.Fprintf(&b, "\n  - {name: s, from: %s, to: %s}", d.Format(time.RFC3339), d.AddDate(0, 0, 1).Format(time.RFC3339))
		}
		return "seasons:" + b.String()
	}
	times := func(from, to string) string { return fmt.Sprintf("seasons: [{name: s, from: %q, to: %q}]", from, to) }
	tests := []struct {
		name, groups, caps, extra string
		want                      string // in the error. "" means the manifest is fine
	}{
		{"groups nobody uses", twoGroups, someCaps, "", ""},
		{"20 groups", "[" + many(20, "g%d,") + "]", someCaps, "", ""},
		{"21 groups", "[" + many(21, "g%d,") + "]", someCaps, "", "groups: at most 20, got 21"},
		{"group with a capital", "[New]", someCaps, "", `groups[0] ("New"): name must match`},
		{"group twice", "[new, new]", someCaps, "", `groups[1] ("new"): duplicate group`},

		{"group not declared", "[new]", someCaps, "caps_by_group: {vip: {per_day_calls: 1}}", `caps_by_group: group "vip" is not in groups`},
		{"group without declaration", "[]", someCaps, "caps_by_group: {new: {per_day_calls: 1}}", `group "new" is not in groups`},
		{"group with nothing set", twoGroups, someCaps, "caps_by_group: {new: {}}", ""},
		{"0 leaves the limit", twoGroups, someCaps, "caps_by_group: {new: {per_day_calls: 0, cooldown_seconds: 0}}", ""},
		{"group limit without one for all", twoGroups, someCaps, "caps_by_group: {new: {cooldown_seconds: 5}}", "caps_by_group.new.cooldown_seconds needs caps.cooldown_seconds"},
		{"negative for a group", twoGroups, someCaps, "caps_by_group: {new: {per_day_calls: -1}}", "caps_by_group.new.per_day_calls must not be negative"},
		{"a group has no game limit", twoGroups, someCaps, "caps_by_group: {new: {game_per_day_amount: 2000}}", "unknown field"},
		{"group over the game limit", twoGroups, someCaps, "caps_by_group: {new: {per_day_amount: 1001}}", "caps_by_group.new: caps.game_per_day_amount is 10000, but must be at least 10 times caps.per_day_amount, which is 1001"},
		{"group at the game limit", twoGroups, someCaps, "caps_by_group: {new: {per_day_amount: 1000}}", ""},

		{"season without limits", twoGroups, someCaps, season + "}]", ""},
		{"season limit without one for all", twoGroups, someCaps, season + ", caps: {game_per_day_calls: 5}}]", `seasons[0] ("winter-event"): caps.game_per_day_calls needs caps.game_per_day_calls`},
		{"negative in a season", twoGroups, someCaps, season + ", caps: {game_per_day_amount: -5}}]", "caps.game_per_day_amount must not be negative"},
		{"season names another param", twoGroups, someCaps, season + ", caps: {amount_param: x}}]", "unknown field"},
		{"group of a season not declared", twoGroups, someCaps, season + ", caps_by_group: {vip: {per_day_calls: 1}}}]", `seasons[0] ("winter-event"): caps_by_group: group "vip" is not in groups`},
		{"season over the game limit", twoGroups, someCaps, season + ", caps: {per_day_amount: 1001}}]", `seasons[0] ("winter-event"): caps.game_per_day_amount is 10000, but must be at least 10 times caps.per_day_amount, which is 1001`},
		{"season with a lower game limit", twoGroups, someCaps, season + ", caps: {game_per_day_amount: 2999}}]", "caps.game_per_day_amount is 2999, but must be at least 10 times caps.per_day_amount, which is 300"},
		{"season raises both", twoGroups, someCaps, season + ", caps: {per_day_amount: 5000, game_per_day_amount: 50000}}]", ""},
		{"group of a season over the game limit", twoGroups, someCaps, season + ", caps_by_group: {new: {per_day_amount: 1001}}}]", `group new: caps.game_per_day_amount is 10000`},
		// Each is fine alone: the group with 10000 for the game, the season with 300 for a player. Together they are not.
		{"group and season together", twoGroups, someCaps, "caps_by_group: {subscriber: {per_day_amount: 600}}\n" + season + ", caps: {game_per_day_amount: 5000}}]",
			`seasons[0] ("winter-event"), group subscriber: caps.game_per_day_amount is 5000, but must be at least 10 times caps.per_day_amount, which is 600`},
		{"the season names the group and fits", twoGroups, someCaps, "caps_by_group: {subscriber: {per_day_amount: 600}}\n" + season + ", caps: {game_per_day_amount: 5000}, caps_by_group: {subscriber: {per_day_amount: 500}}}]", ""},
		{"calls have the same rule", twoGroups, "per_day_calls: 5, game_per_day_calls: 50", "caps_by_group: {new: {per_day_calls: 6}}", "caps.game_per_day_calls is 50, but must be at least 10 times caps.per_day_calls, which is 6"},
		{"the season lowers the group too, so it fits", twoGroups, someCaps, "caps_by_group: {subscriber: {per_day_amount: 600}}\n" + season + ", caps: {per_day_amount: 100, game_per_day_amount: 1000}}]", ""},
		{"too large", twoGroups, "per_day_calls: 5", "caps_by_group: {new: {per_day_calls: 9007199254740992}}", "must not be above 9007199254740991"},
		{"the largest", twoGroups, "per_day_calls: 5", "caps_by_group: {new: {per_day_calls: 9007199254740991}}", ""},
		{"too large in a season", twoGroups, someCaps, season + ", caps: {game_per_day_amount: 9007199254740992}}]", "must not be above 9007199254740991"},
		{"cooldown of 11 years", twoGroups, "cooldown_seconds: 5", "caps_by_group: {new: {cooldown_seconds: 346896000}}", "which is 10 years"},

		{"20 seasons that touch", twoGroups, someCaps, days(20), ""},
		{"21 seasons", twoGroups, someCaps, days(21), "seasons: at most 20, got 21"},
		{"no name", twoGroups, someCaps, "seasons: [{from: 2027-01-10T00:00:00Z, to: 2027-01-20T00:00:00Z}]", "needs a name of 1 to 64"},
		{"name of 64 characters", twoGroups, someCaps, strings.Replace(season, "winter-event", strings.Repeat("ü", 64), 1) + "}]", ""},
		{"name of 65 characters", twoGroups, someCaps, strings.Replace(season, "winter-event", strings.Repeat("ü", 65), 1) + "}]", "needs a name of 1 to 64"},
		{"name with a line break", twoGroups, someCaps, strings.Replace(season, "winter-event", `"a\nb"`, 1) + "}]", "needs a name of 1 to 64"},
		{"no zone", twoGroups, someCaps, times("2027-01-10T00:00:00", "2027-01-20T00:00:00Z"), "must be times with a zone"},
		{"only a day", twoGroups, someCaps, times("2027-01-10T00:00:00Z", "2027-01-20"), "must be times with a zone"},
		{"no times", twoGroups, someCaps, "seasons: [{name: s}]", "must be times with a zone"},
		{"a day that does not exist", twoGroups, someCaps, times("2027-02-30T00:00:00Z", "2027-03-20T00:00:00Z"), "must be times with a zone"},
		{"ends before it begins", twoGroups, someCaps, times("2027-01-20T00:00:00Z", "2027-01-10T00:00:00Z"), "to must be after from"},
		{"ends at once, in other zones", twoGroups, someCaps, times("2027-01-20T01:00:00+01:00", "2027-01-20T00:00:00Z"), "to must be after from"},
		{"92 days", twoGroups, someCaps, times("2027-01-01T00:00:00Z", "2027-04-03T00:00:00Z"), ""},
		{"92 days and a second", twoGroups, someCaps, times("2027-01-01T00:00:00Z", "2027-04-03T00:00:01Z"), "at most 92 days long"},
		{"overlap, not in order", twoGroups, someCaps, "seasons:\n  - {name: b, from: 2027-01-19T00:00:00Z, to: 2027-01-21T00:00:00Z}\n  - {name: a, from: 2027-01-10T00:00:00Z, to: 2027-01-20T00:00:00Z}",
			`seasons[1] ("a") and seasons[0] ("b") overlap`},
		{"overlap of an hour through the zone", twoGroups, someCaps, "seasons:\n  - {name: a, from: 2027-01-10T00:00:00Z, to: 2027-01-20T00:00:00Z}\n  - {name: b, from: 2027-01-20T00:00:00+01:00, to: 2027-01-21T00:00:00Z}", "overlap"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseYAML(strings.NewReader(variantDoc(tt.groups, tt.caps, tt.extra)))
			switch {
			case tt.want == "" && err != nil:
				t.Fatal(err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Fatalf("error %v, want %q", err, tt.want)
			}
		})
	}
}

// The gateway reads the group for action tools only, so on a read tool it would do nothing.
func TestReadToolsTakeNoGroups(t *testing.T) {
	doc := `{"version":1,"groups":["new"],"tools":[{"name":"look","description":"d","tier":"read","caps":{"cooldown_seconds":5},"http":{"method":"GET","url":"/x"},%s}]}`
	times := `"name":"s","from":"2027-01-01T00:00:00Z","to":"2027-01-02T00:00:00Z"`
	for extra, ok := range map[string]bool{
		`"caps_by_group":{"new":{"cooldown_seconds":9}}`:                             false,
		`"seasons":[{` + times + `,"caps_by_group":{"new":{"cooldown_seconds":9}}}]`: false,
		`"seasons":[{` + times + `,"caps":{"cooldown_seconds":9}}]`:                  true,
	} {
		if _, err := Parse(strings.NewReader(fmt.Sprintf(doc, extra))); (err == nil) != ok {
			t.Errorf("%s: %v", extra, err)
		}
	}
}

func TestNoLimitForTheGameInASeasonOfARelayTool(t *testing.T) {
	doc := `{"version":1,"tools":[{"name":"dig","description":"d","tier":"safe","backend":"relay","caps":{"per_day_calls":5},
	 "seasons":[{"name":"s","from":"2027-01-01T00:00:00Z","to":"2027-01-02T00:00:00Z","caps":{%s}}]}]}`
	for caps, want := range map[string]string{`"per_day_calls":9`: "", `"game_per_day_calls":90`: "relay tools take no limit for the game"} {
		_, err := Parse(strings.NewReader(fmt.Sprintf(doc, caps)))
		if (err == nil) != (want == "") || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v", caps, err)
		}
	}
}

func TestWarnings(t *testing.T) {
	const caps = "per_day_calls: 10, per_day_amount: 50, amount_param: quantity, cooldown_seconds: 60"
	tests := []struct {
		name, extra string
		want        []string // one for each warning
	}{
		{"nothing", "", nil},
		{"groups raise", "caps_by_group: {new: {per_day_amount: 300, cooldown_seconds: 5}, subscriber: {per_day_amount: 600}}", nil},
		{"the same limit", "caps_by_group: {new: {per_day_calls: 10, per_day_amount: 50, cooldown_seconds: 60}}", nil},
		{"stricter in every way", "caps_by_group: {new: {per_day_calls: 9, per_day_amount: 49, cooldown_seconds: 61}}",
			[]string{"caps_by_group.new.per_day_calls (9) is stricter than what players without a group have (10)", "per_day_amount (49)", "cooldown_seconds (61)"}},
		{"a season raises for everybody else", "caps_by_group: {new: {per_day_amount: 300}}\n" + season + ", caps: {per_day_amount: 900}}]", nil},
		{"stricter than the season", season + ", caps: {per_day_amount: 900}, caps_by_group: {new: {per_day_amount: 300}}}]",
			[]string{`seasons[0] ("winter-event"): caps_by_group.new.per_day_amount (300) is stricter than what players without a group have (900)`}},
		{"looser than a season that lowers", season + ", caps: {per_day_amount: 20}, caps_by_group: {new: {per_day_amount: 30}}}]", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, err := ParseYAML(strings.NewReader(variantDoc(twoGroups, caps, tt.extra)))
			if err != nil {
				t.Fatal(err)
			}
			got := m.Warnings()
			if len(got) != len(tt.want) {
				t.Fatalf("%d warnings, want %d: %q", len(got), len(tt.want), got)
			}
			for i := range got {
				if !strings.Contains(got[i], tt.want[i]) {
					t.Errorf("%q, want %q", got[i], tt.want[i])
				}
			}
		})
	}
}

// The number of players that gwctl shows is for the worst moment.
func TestGameLimitsOfTheWorstCombination(t *testing.T) {
	tests := []struct {
		name, extra       string
		limit, each, want int64
	}{
		{"only caps", "", 10000, 300, 34},
		{"a group with more", "caps_by_group: {new: {per_day_amount: 900}}", 10000, 900, 12},
		{"a group with less", "caps_by_group: {new: {per_day_amount: 9}}", 10000, 300, 34},
		{"a season with less for the game", season + ", caps: {game_per_day_amount: 3000}}]", 3000, 300, 10},
		{"a season for a group", "caps_by_group: {new: {per_day_amount: 400}}\n" + season + ", caps: {game_per_day_amount: 50000}, caps_by_group: {new: {per_day_amount: 5000}}}]", 50000, 5000, 10},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, err := ParseYAML(strings.NewReader(variantDoc(twoGroups, someCaps, tt.extra)))
			if err != nil {
				t.Fatal(err)
			}
			want := GameLimit{Tool: "sell_resource", Name: "game_per_day_amount", Limit: tt.limit, PerPlayer: tt.each, Players: tt.want}
			if got := m.GameLimits(); len(got) != 1 || got[0] != want {
				t.Errorf("got %+v, want %+v", got, want)
			}
		})
	}
}
