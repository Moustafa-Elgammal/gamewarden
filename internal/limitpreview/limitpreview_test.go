package limitpreview_test

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/connector"
	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/gateway"
	"github.com/Moustafa-Elgammal/gamewarden/internal/limitpreview"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
)

var midnight = time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)

// The live check and the replay decide the same for every call, with days and cooldowns that cross midnight.
func TestReplayDecidesLikeThePolicy(t *testing.T) {
	refused := map[string]int{}
	acrossMidnight := 0
	for seed := range uint64(300) {
		rnd := rand.New(rand.NewPCG(seed, 1)) //nolint:gosec // test data, not a secret
		tools := []string{"build", "sell", "trade"}
		var limits []limitpreview.Limit
		caps := map[string]core.Tool{}
		for _, name := range tools {
			l := limitpreview.Limit{Tool: name, PerDayCalls: rnd.IntN(5), CooldownSeconds: []int{0, 1, 60, 3600, 30 * 3600}[rnd.IntN(5)]}
			limits = append(limits, l)
			caps[name] = core.Tool{Name: name, Caps: core.Caps{PerDayCalls: l.PerDayCalls, CooldownSeconds: l.CooldownSeconds}}
		}
		now := midnight.Add(-time.Duration(rnd.IntN(3*3600)) * time.Second)
		live := policy.NewMemory(policy.DefaultLimits, func() time.Time { return now })
		replay := limitpreview.New(limits, 1000)
		lastKept := map[string]time.Time{}
		for n := range 150 {
			// Often the same second, or exactly the end of a cooldown.
			now = now.Add([]time.Duration{0, 1, time.Second, time.Minute, time.Hour, time.Duration(rnd.IntN(7200)) * time.Second}[rnd.IntN(6)])
			name, player := tools[rnd.IntN(3)], fmt.Sprint("p", rnd.IntN(4))
			res, d, err := live.Reserve(t.Context(), core.Principal{TenantID: "t", PlayerID: player}, caps[name], 0)
			if err != nil {
				t.Fatal(err)
			}
			if d.Allowed {
				if err := live.Settle(t.Context(), res, true); err != nil {
					t.Fatal(err)
				}
				lastKept[name+player] = now
			} else {
				refused[d.Code]++
				if d.Code == "cooldown" && lastKept[name+player].Day() != now.Day() {
					acrossMidnight++
				}
			}
			before := byName(replay.Result(), name)
			if !replay.Add(audit.Call{Player: player, Tool: name, Outcome: "ok", Time: now}) {
				t.Fatal("the bound is not reached")
			}
			after := byName(replay.Result(), name)
			got := ""
			switch {
			case after.RefusedCooldown > before.RefusedCooldown:
				got = "cooldown"
			case after.RefusedDay > before.RefusedDay:
				got = "daily_call_cap"
			}
			if got != d.Code {
				t.Fatalf("seed %d, call %d of %s by %s at %s with %+v: replay %q, live %q", seed, n, name, player, now, caps[name].Caps, got, d.Code)
			}
		}
	}
	if refused["cooldown"] < 1000 || refused["daily_call_cap"] < 1000 || acrossMidnight < 100 {
		t.Errorf("the test proves little: %v, %d cooldowns over midnight", refused, acrossMidnight)
	}
}

func byName(r limitpreview.Result, name string) limitpreview.Tool {
	for _, t := range r.Tools {
		if t.Name == name {
			return t
		}
	}
	return limitpreview.Tool{}
}

const twoTools = `{"version":1,"tools":[
	{"name":"sell","description":"Sell","tier":"medium","caps":{"per_day_calls":1,"cooldown_seconds":60},"http":{"method":"POST","url":"/sell"},"params":{"n":{"type":"integer","optional":true}}},
	{"name":"look","description":"Look","tier":"read","caps":{"cooldown_seconds":60},"http":{"method":"GET","url":"/look"}}]}`

// KeepsReservation must say what the real gateway did, over a real connection to a game. This fails when
// the gateway changes its rule.
func TestKeepsReservationAgreesWithTheGateway(t *testing.T) {
	m, err := manifest.Parse(strings.NewReader(twoTools))
	if err != nil {
		t.Fatal(err)
	}
	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
	}
	cut := func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }
	for _, tc := range []struct {
		name          string
		game          http.HandlerFunc // nil: it holds the request until the caller is gone
		closed        bool             // nothing listens
		tool, args    string
		outcome, code string
		kept          bool
	}{
		{name: "succeeds", game: status(200), tool: "sell", outcome: "ok", kept: true},
		{name: "the game refuses", game: status(409), tool: "sell", outcome: "denied", code: "backend_rejected"},
		{name: "cannot be reached", game: status(200), closed: true, tool: "sell", outcome: "error", code: "backend_unavailable"},
		{name: "not valid", game: status(200), tool: "sell", args: `{"n":"x"}`, outcome: "denied", code: "invalid_arguments"},
		{name: "a read succeeds", game: status(200), tool: "look", outcome: "ok", kept: true},
		{name: "a read fails", game: status(500), tool: "look", outcome: "error", code: "backend_unavailable"},
		{name: "the caller hangs up", tool: "sell", outcome: "error", code: "outcome_unknown", kept: true},
		{name: "the game takes too long", tool: "sell", outcome: "error", code: "outcome_unknown", kept: true},
		{name: "the connection breaks", game: cut, tool: "sell", outcome: "error", code: "outcome_unknown", kept: true},
		{name: "the game fails", game: status(500), tool: "sell", outcome: "error", code: "outcome_unknown", kept: true},
		{name: "a read takes too long", tool: "look", outcome: "error", code: "backend_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, hangUp := context.WithCancel(t.Context())
			defer hangUp()
			game := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				if tc.game != nil {
					tc.game(w, r)
					return
				}
				if !strings.Contains(tc.name, "too long") {
					hangUp()
				}
				<-r.Context().Done()
			}))
			defer game.Close()
			if tc.closed {
				game.Close()
			}
			conn := connector.NewHTTP(game.URL, "k", []byte("s"), connector.AllowPrivate())
			conn.Client.Timeout = 200 * time.Millisecond
			if tc.game != nil || !strings.Contains(tc.name, "too long") {
				conn.Client.Timeout = 10 * time.Second
			}

			now := midnight
			live := policy.NewMemory(policy.DefaultLimits, func() time.Time { return now })
			events := &audit.Memory{}
			who := core.Principal{TenantID: "t", PlayerID: "p", Scope: core.ScopeOperator}
			svc := gateway.New(m, live, conn, events)
			svc.Call(ctx, who, tc.tool, json.RawMessage(cmp.Or(tc.args, `{}`)))
			all := events.Events()
			if len(all) != 1 || all[0].Outcome != tc.outcome || all[0].Code != tc.code {
				t.Fatalf("events %+v, want %s %s", all, tc.outcome, tc.code)
			}

			var tool core.Tool
			for _, one := range svc.Tools() {
				if one.Name == tc.tool {
					tool = one
				}
			}
			reserve := func() string {
				_, d, err := live.Reserve(t.Context(), who, tool, 0)
				if err != nil {
					t.Fatal(err)
				}
				return d.Code
			}
			// What the gateway really kept: the cooldown refuses the next call, and the cap the one after it.
			got := reserve()
			if got != "" {
				now = now.Add(time.Minute)
				got += " " + reserve()
			}
			want := ""
			if tc.kept {
				want = map[string]string{"sell": "cooldown daily_call_cap", "look": "cooldown "}[tc.tool] // a read has no cap
			}
			if got != want {
				t.Errorf("the next calls get %q, want %q", got, want)
			}
			if keeps := limitpreview.KeepsReservation(all[0].Outcome, all[0].Code); keeps != tc.kept {
				t.Errorf("KeepsReservation = %v, want %v", keeps, tc.kept)
			}
		})
	}
}

// A call that the limit for the game refuses is recorded as one, and is not judged.
func TestGameLimitsAgreeWithTheGateway(t *testing.T) {
	m, err := manifest.Parse(strings.NewReader(`{"version":1,"tools":[{"name":"sell","description":"Sell","tier":"medium",
		"caps":{"per_day_calls":1,"game_per_day_calls":10},"http":{"method":"POST","url":"/sell"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	game := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer game.Close()
	events := &audit.Memory{}
	svc := gateway.New(m, policy.NewMemory(policy.DefaultLimits, nil), connector.NewHTTP(game.URL, "k", []byte("s"), connector.AllowPrivate()), events)
	replay := limitpreview.New([]limitpreview.Limit{{Tool: "sell", PerDayCalls: 1}}, 100)
	for i := range 12 {
		svc.Call(t.Context(), core.Principal{TenantID: "t", PlayerID: fmt.Sprint("p", i)}, "sell", nil)
	}
	for _, e := range events.Events() {
		replay.Add(audit.Call{Player: e.Player, Tool: e.Tool, Outcome: e.Outcome, Code: e.Code, Time: e.Time})
	}
	if got, want := replay.Result().Tools[0], (limitpreview.Tool{Name: "sell", Calls: 10, Players: 10, RefusedBefore: 2}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestKeepsReservation(t *testing.T) {
	for _, tc := range []struct {
		outcome, code string
		want          bool
	}{
		{"ok", "", true},
		{"error", "outcome_unknown", true},
		{"error", "backend_unavailable", false},
		{"error", "policy_unavailable", false},
		{"denied", "outcome_unknown", false}, // a game's own code. It said no
		{"denied", "cooldown", false},
	} {
		if got := limitpreview.KeepsReservation(tc.outcome, tc.code); got != tc.want {
			t.Errorf("%s %s: %v", tc.outcome, tc.code, got)
		}
	}
}

func at(player, tool, outcome, code string, d time.Duration) audit.Call {
	return audit.Call{Player: player, Tool: tool, Outcome: outcome, Code: code, Time: midnight.Add(d)}
}

func TestCounts(t *testing.T) {
	r := limitpreview.New([]limitpreview.Limit{{Tool: "sell", PerDayCalls: 2, CooldownSeconds: 60}, {Tool: "build", PerDayCalls: 1}, {Tool: "free"}, {Tool: "never"}}, 100)
	for _, c := range []audit.Call{
		at("a", "sell", "denied", "daily_amount_cap", 0), // the oldest call, though not judged
		at("a", "sell", "ok", "", 10*time.Second),
		at("a", "sell", "ok", "", 69*time.Second), // too soon
		at("a", "sell", "ok", "", 70*time.Second), // to the second. The refused one did not extend it
		at("a", "sell", "ok", "", time.Hour),      // the day is full
		at("a", "build", "ok", "", time.Hour),
		at("a", "build", "ok", "", time.Hour), // the same player again
		at("b", "sell", "error", "outcome_unknown", 2*time.Hour),
		at("b", "sell", "error", "backend_unavailable", 3*time.Hour),
		at("b", "sell", "denied", "cooldown", 3*time.Hour),
		at("b", "sell", "denied", "daily_call_cap", 3*time.Hour),
		at("b", "sell", "denied", "game_daily_call_cap", 3*time.Hour),
		at("b", "sell", "denied", "game_daily_amount_cap", 3*time.Hour),
		at("b", "sell", "error", "game_daily_call_cap", 3*time.Hour), // not a refusal
		at("b", "sell", "denied", "rate_limited", 3*time.Hour),
		at("b", "sell", "denied", "switched_off", 3*time.Hour),
		at("b", "sell", "denied", "confirmation_required", 3*time.Hour),
		at("c", "free", "ok", "", 4*time.Hour),
		at("c", "free", "ok", "", 4*time.Hour),
		at("c", "other", "ok", "", 5*time.Hour), // was not asked for
	} {
		if !r.Add(c) {
			t.Fatal("the bound is not reached")
		}
	}
	want := limitpreview.Result{First: midnight, Last: midnight.Add(4 * time.Hour), PlayersRefused: 1, Tools: []limitpreview.Tool{
		{Name: "sell", Calls: 5, Players: 2, RefusedCooldown: 1, RefusedDay: 1, PlayersRefused: 1, RefusedBefore: 5},
		{Name: "build", Calls: 2, Players: 1, RefusedDay: 1, PlayersRefused: 1},
		{Name: "free", Calls: 2, Players: 1},
		{Name: "never"},
	}}
	if got := r.Result(); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestBound(t *testing.T) {
	r := limitpreview.New([]limitpreview.Limit{{Tool: "sell", PerDayCalls: 1}, {Tool: "build"}}, 2)
	for i, tc := range []struct {
		call audit.Call
		want bool
	}{
		{at("a", "sell", "ok", "", 0), true},
		{at("a", "build", "ok", "", 1), true},
		{at("a", "sell", "ok", "", 2), true}, // known
		{at("b", "sell", "ok", "", 3), false},
	} {
		if got := r.Add(tc.call); got != tc.want {
			t.Errorf("call %d: %v", i, got)
		}
	}
	if got := r.Result(); got.Last != midnight.Add(2) || got.Tools[0].Calls != 2 || got.Tools[0].Players != 1 {
		t.Errorf("the refused call was counted: %+v", got)
	}
}
