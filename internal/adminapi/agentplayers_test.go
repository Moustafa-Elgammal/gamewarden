package adminapi_test

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
)

type agentPlayersPage struct {
	From, To string
	Oldest   *time.Time `json:"oldest_event"`
	Players  []audit.AgentPlayer
	More     bool
}

const agentPlayersPath = "/v1/studio/admin/agent-players?from=2025-12-30&to=2025-12-31"

func TestAgentPlayers(t *testing.T) {
	r := newRig(t)
	var empty agentPlayersPage
	if w := r.call("GET", agentPlayersPath, secret, &empty); w.Code != 200 || empty.Oldest != nil || !strings.Contains(w.Body.String(), `"players":[]`) {
		t.Errorf("nothing recorded: %d %s", w.Code, w.Body)
	}
	from := time.Date(2025, 12, 30, 0, 0, 0, 0, time.UTC)
	add := func(tenant, player, tier, outcome string, at time.Time) {
		r.events.Record(t.Context(), audit.Event{Time: at, Tenant: tenant, Player: player, Tool: "x", Tier: tier, Outcome: outcome})
	}
	add("t", "early", "low", "ok", from.Add(-time.Nanosecond))
	add("t", "first & last", "low", "ok", from)
	add("t", "first & last", "low", "ok", from.Add(48*time.Hour-time.Nanosecond))
	add("t", "late", "low", "ok", from.Add(48*time.Hour))
	add("t", "other", "read", "ok", from.Add(time.Hour))
	add("t", "refused", "low", "denied", from.Add(time.Hour))
	add("t", "staff", audit.AdminTier, "ok", from.Add(time.Hour))
	add("t", "decided", audit.PlayerTier, "ok", from.Add(time.Hour))
	add("someone else", "mallory", "low", "ok", from.Add(time.Hour))

	var got []string
	for after, more := "", true; more; {
		var p agentPlayersPage
		if w := r.call("GET", agentPlayersPath+"&limit=1&after="+url.QueryEscape(after), secret, &p); w.Code != 200 || len(p.Players) != 1 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if p.From != "2025-12-30" || p.To != "2025-12-31" || p.Oldest == nil || !p.Oldest.Equal(from.Add(-time.Nanosecond)) {
			t.Errorf("page %+v", p)
		}
		after, more = p.Players[0].Player, p.More
		got = append(got, fmt.Sprint(after, " ", p.Players[0].Calls))
	}
	if s := strings.Join(got, ", "); s != "first & last 2, other 1" {
		t.Errorf("got %q", s)
	}
}

func TestAgentPlayersBounds(t *testing.T) {
	r := newRig(t)
	for i := range 1005 {
		r.events.Record(t.Context(), audit.Event{Time: now, Tenant: "t", Player: fmt.Sprintf("p%04d", i), Tool: "x", Tier: "low", Outcome: "ok"})
	}
	for query, want := range map[string]int{
		"from=2026-01-02&to=2026-01-02":                                    200,
		"from=2025-12-03&to=2026-01-02":                                    200, // 31 days
		"from=2025-12-02&to=2026-01-02":                                    400,
		"from=2026-01-02&to=2026-01-01":                                    400,
		"from=2026-01-02":                                                  400,
		"to=2026-01-02":                                                    400,
		"from=2026-01-02T00:00:00Z&to=2026-01-02":                          400,
		"from=2026-02-30&to=2026-03-02":                                    400,
		"from=2026-01-02&to=2026-01-02&limit=0":                            400,
		"from=2026-01-02&to=2026-01-02&limit=x":                            400,
		"from=2026-01-02&to=2026-01-02&limit=99999":                        200,
		"from=2026-01-02&to=2026-01-02&after=%00":                          400,
		"from=2026-01-02&to=2026-01-02&after=%ff":                          400,
		"from=2026-01-02&to=2026-01-02&after=" + strings.Repeat("a", 1025): 400,
	} {
		var p agentPlayersPage
		w := r.call("GET", "/v1/studio/admin/agent-players?"+query, secret, &p)
		if w.Code != want || want == 200 && (len(p.Players) != 1000 || !p.More) {
			t.Errorf("%.60s: %d with %d players, want %d", query, w.Code, len(p.Players), want)
		}
	}
}
