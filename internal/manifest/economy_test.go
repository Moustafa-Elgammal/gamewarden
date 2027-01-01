package manifest

import (
	"math"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
)

// relay as more makes it a relay tool.
const relay = `,"backend":"relay"`

// economyTool is a manifest with one action tool. JSON is YAML too, so both readers get the same text.
func economyTool(caps, more string) string {
	http := `"http":{"method":"POST","url":"/x"},`
	if strings.HasPrefix(more, relay) {
		http = ""
	}
	return `{"version":1,"tools":[{"name":"sell","description":"d","tier":"medium",` + http + `"caps":{` + caps + `},
		"params":{"q":{"type":"integer","min":0},"free":{"type":"integer"},"maybe":{"type":"integer","min":0,"optional":true},"word":{"type":"string"}}` + more + `}]}`
}

// want is part of the error, "" when the manifest is fine.
func checkBoth(t *testing.T, doc, want string) {
	t.Helper()
	// The same once more, in the block style that people write.
	var v any
	if err := yaml.Unmarshal([]byte(doc), &v); err != nil {
		t.Fatal(err)
	}
	block, err := yaml.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	_, asJSON := Parse(strings.NewReader(doc))
	_, asYAML := ParseYAML(strings.NewReader(string(block)))
	for from, err := range map[string]error{"JSON": asJSON, "YAML": asYAML} {
		if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", from, err, want)
		}
	}
}

func TestGameLimits(t *testing.T) {
	const few = "a few players could use up the day for everybody"
	for _, tc := range []struct{ name, caps, more, want string }{
		{"calls", `"per_day_calls":5,"game_per_day_calls":50`, "", ""},
		{"amount", `"per_day_amount":5,"amount_param":"q","game_per_day_amount":50`, "", ""},
		{"both", `"per_day_calls":1,"game_per_day_calls":10,"per_day_amount":5,"amount_param":"q","game_per_day_amount":5000`, "", ""},
		{"zero is not set", `"game_per_day_calls":0,"game_per_day_amount":0`, "", ""},
		{"calls for 9.8 players", `"per_day_calls":5,"game_per_day_calls":49`, "", "caps.game_per_day_calls is 49, but must be at least 10 times caps.per_day_calls, which is 5. Otherwise " + few},
		{"amount for 9.8 players", `"per_day_amount":5,"amount_param":"q","game_per_day_amount":49`, "", "caps.game_per_day_amount is 49, but must be at least 10 times caps.per_day_amount, which is 5"},
		{"calls without one per player", `"game_per_day_calls":50`, "", "caps.game_per_day_calls needs caps.per_day_calls"},
		{"amount without one per player", `"game_per_day_amount":50,"amount_param":"q"`, "", "caps.game_per_day_amount needs caps.per_day_amount"},
		{"the other kind per player", `"per_day_calls":5,"game_per_day_amount":50`, "", "caps.game_per_day_amount needs caps.per_day_amount"},
		{"amount without a param", `"per_day_amount":5,"game_per_day_amount":50`, "", "needs caps.amount_param"},
		{"negative calls", `"game_per_day_calls":-1`, "", "must not be negative"},
		{"negative amount", `"game_per_day_amount":-1`, "", "must not be negative"},
		{"the largest", `"per_day_amount":900719925474099,"amount_param":"q","game_per_day_amount":9007199254740991`, "", ""},
		{"too large", `"per_day_amount":5,"amount_param":"q","game_per_day_amount":9007199254740992`, "", "caps.game_per_day_amount must not be larger than 9007199254740991"},
		{"no product overflows", `"per_day_calls":9007199254740991,"game_per_day_calls":9007199254740991`, "", "at least 10 times"},
		{"on a relay tool", `"per_day_calls":5,"game_per_day_calls":50`, relay, "relay tools take no limits for the whole game"},
		{"a relay tool without one", `"per_day_calls":5`, relay, ""},
	} {
		t.Run(tc.name, func(t *testing.T) { checkBoth(t, economyTool(tc.caps, tc.more), tc.want) })
	}
	for _, field := range []string{"game_per_day_calls", "game_per_day_amount"} {
		for value, want := range map[string]string{"5": "read tools take no daily caps", "-5": "must not be negative"} {
			doc := strings.Replace(economyTool(`"`+field+`":`+value, ""), `"tier":"medium"`, `"tier":"read"`, 1)
			checkBoth(t, doc, want)
		}
	}
}

// A limit per player above what is counted exactly is refused in anything new, and read when it is in use.
func TestLargeLimitsOfAPlayerAreALaterRule(t *testing.T) {
	for caps, want := range map[string]string{
		`"per_day_calls":9007199254740992`:                     "caps must not be larger than 9007199254740991",
		`"per_day_amount":9007199254740992,"amount_param":"q"`: "caps must not be larger than 9007199254740991",
		`"cooldown_seconds":315360001`:                         "caps.cooldown_seconds must not be above 315360000, which is 10 years",
		`"cooldown_seconds":9223372036854775807`:               "caps.cooldown_seconds must not be above 315360000, which is 10 years",
	} {
		doc := economyTool(caps, "")
		checkBoth(t, doc, want)
		if _, breaks, err := ParseInUse(strings.NewReader(doc), false); err != nil || len(breaks) != 1 {
			t.Errorf("%s in use: %q, %v", caps, breaks, err)
		}
	}
}

func TestEconomy(t *testing.T) {
	for _, tc := range []struct{ name, caps, more, want string }{
		{"the amount", `"amount_param":"q"`, `,"economy":{"flow":"in","unit":"coins"}`, ""},
		{"the answer", ``, `,"economy":{"flow":"out","unit":"coins","result_field":"paid"}`, ""},
		{"the answer before the amount", `"amount_param":"free"`, `,"economy":{"flow":"out","unit":"coins","result_field":"paid"}`, ""},
		{"32 characters that are more bytes", `"amount_param":"q"`, `,"economy":{"flow":"in","unit":"` + strings.Repeat("ä", 32) + `"}`, ""},
		{"two words", `"amount_param":"q"`, `,"economy":{"flow":"in","unit":"gold coins"}`, ""},
		{"nothing in it", `"amount_param":"q"`, `,"economy":{}`, `economy.flow must be "in"`},
		{"no flow", `"amount_param":"q"`, `,"economy":{"unit":"coins"}`, `economy.flow must be "in"`},
		{"another flow", `"amount_param":"q"`, `,"economy":{"flow":"IN","unit":"coins"}`, `got "IN"`},
		{"no unit", `"amount_param":"q"`, `,"economy":{"flow":"in"}`, "economy.unit must be 1 to 32"},
		{"33 characters", `"amount_param":"q"`, `,"economy":{"flow":"in","unit":"` + strings.Repeat("x", 33) + `"}`, "economy.unit must be 1 to 32"},
		{"a blank unit", `"amount_param":"q"`, `,"economy":{"flow":"in","unit":" "}`, "economy.unit"},
		{"a unit that looks like another", `"amount_param":"q"`, `,"economy":{"flow":"in","unit":"coins "}`, "economy.unit"},
		{"a unit with an invisible character", `"amount_param":"q"`, `,"economy":{"flow":"in","unit":"co\u200bins"}`, "economy.unit"},
		{"a unit with a line end", `"amount_param":"q"`, `,"economy":{"flow":"in","unit":"a\nb"}`, "economy.unit"},
		{"nothing to add up", ``, `,"economy":{"flow":"in","unit":"coins"}`, "economy needs economy.result_field or caps.amount_param"},
		{"a param that does not exist", `"amount_param":"no"`, `,"economy":{"flow":"in","unit":"coins"}`, "must name an integer param"},
		{"a param without min", `"amount_param":"free"`, `,"economy":{"flow":"in","unit":"coins"}`, "must name an integer param"},
		{"an optional param", `"amount_param":"maybe"`, `,"economy":{"flow":"in","unit":"coins"}`, "must name an integer param"},
		{"text", `"amount_param":"word"`, `,"economy":{"flow":"in","unit":"coins"}`, "must name an integer param"},
		{"a blank field", `"amount_param":"q"`, `,"economy":{"flow":"in","unit":"coins","result_field":" "}`, "economy.result_field must be the name"},
		{"an unknown field", `"amount_param":"q"`, `,"economy":{"flow":"in","unit":"coins","fild":"x"}`, "fild"},
		{"relay with the amount", `"amount_param":"q"`, relay + `,"economy":{"flow":"in","unit":"coins"}`, ""},
		{"relay with the answer", `"amount_param":"q"`, relay + `,"economy":{"flow":"in","unit":"coins","result_field":"x"}`, "economy.result_field is not for relay tools"},
		{"relay with nothing", ``, relay + `,"economy":{"flow":"in","unit":"coins"}`, "economy needs caps.amount_param"},
	} {
		t.Run(tc.name, func(t *testing.T) { checkBoth(t, economyTool(tc.caps, tc.more), tc.want) })
	}
	checkBoth(t, strings.Replace(economyTool("", `,"economy":{"flow":"in","unit":"coins","result_field":"x"}`), `"tier":"medium"`, `"tier":"read"`, 1), "take no economy")
}

func TestHowManyPlayersUseUpAGameLimit(t *testing.T) {
	for _, tc := range []struct{ game, player, want int64 }{{100, 10, 10}, {101, 10, 11}, {109, 10, 11}, {math.MaxInt64, 1, math.MaxInt64}} {
		m := Manifest{Tools: []core.Tool{{Name: "a"}, {Name: "b", Caps: core.Caps{PerDayAmount: tc.player, GamePerDayAmount: tc.game, PerDayCalls: 3}}}}
		got := m.GameLimits()
		if len(got) != 1 || got[0] != (GameLimit{Tool: "b", Name: "game_per_day_amount", Limit: tc.game, PerPlayer: tc.player, Players: tc.want}) {
			t.Errorf("%+v: got %+v", tc, got)
		}
	}
}
