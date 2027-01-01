package obs

import (
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/gateway"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
)

var _ gateway.GameObserver = (*Metrics)(nil)

// Each step goes on where the one before it stopped.
func TestGameCapRatio(t *testing.T) {
	now := time.Date(2026, 1, 1, 23, 0, 0, 0, time.UTC)
	r := NewRegistry()
	g := newGameCaps(r, func() time.Time { return now })
	both := core.Caps{GamePerDayCalls: 10, GamePerDayAmount: 200}
	use := func(tool, day string, calls, amount int64, c core.Caps) func() {
		return func() {
			g.ObserveGameUse(tool, policy.GameUse{Day: day, Calls: calls, Amount: amount, CallsCap: int64(c.GamePerDayCalls), AmountCap: c.GamePerDayAmount})
		}
	}
	tools := func(sell core.Caps) func() {
		return func() { g.ObserveTools([]core.Tool{{Name: "sell", Caps: sell}, {Name: "free"}}) }
	}
	for _, st := range []struct {
		name string
		do   func()
		want string
	}{
		{"no call yet", tools(both), ""},
		{"a call", use("sell", "2026-01-01", 1, 50, both), `{tool="sell",kind="amount"} 0.25 {tool="sell",kind="calls"} 0.1`},
		{"a tool without a limit, and one that the manifest does not have", func() {
			use("free", "2026-01-01", 1, 1, core.Caps{})()
			use("made_up", "2026-01-01", 1, 1, both)()
		}, `{tool="sell",kind="amount"} 0.25 {tool="sell",kind="calls"} 0.1`},
		{"more than a limit that was lowered", use("sell", "2026-01-01", 2, 999, both), `{tool="sell",kind="amount"} 1 {tool="sell",kind="calls"} 0.2`},
		{"midnight", func() { now = now.Add(time.Hour) }, `{tool="sell",kind="amount"} 0 {tool="sell",kind="calls"} 0`},
		{"the new day", use("sell", "2026-01-02", 1, 20, both), `{tool="sell",kind="amount"} 0.1 {tool="sell",kind="calls"} 0.1`},
		{"a call of yesterday reports late", use("sell", "2026-01-01", 9, 180, both), `{tool="sell",kind="amount"} 0.1 {tool="sell",kind="calls"} 0.1`},
		{"one limit goes", tools(core.Caps{GamePerDayCalls: 10}), `{tool="sell",kind="calls"} 0.1`},
		{"the other goes", tools(core.Caps{}), ""},
		{"a call that began before that", use("sell", "2026-01-02", 2, 40, both), ""},
		{"it comes back", tools(both), ""},
	} {
		st.do()
		var got []string
		for _, line := range strings.Split(render(r), "\n") {
			if rest, ok := strings.CutPrefix(line, "gamewarden_game_cap_used_ratio"); ok {
				got = append(got, rest)
			}
		}
		if strings.Join(got, " ") != st.want {
			t.Fatalf("%s: got %q, want %q", st.name, got, st.want)
		}
	}
}
