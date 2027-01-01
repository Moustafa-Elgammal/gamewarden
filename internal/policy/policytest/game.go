package policytest

import (
	"fmt"
	"math"
	"math/rand/v2"
	"sync"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
)

func who(n int) core.Principal { return core.Principal{TenantID: "t", PlayerID: fmt.Sprint("p", n)} }

func sell(c core.Caps) core.Tool {
	c.AmountParam = "q"
	return core.Tool{Name: "sell", Tier: core.TierMedium, Caps: c}
}

func usage(t *testing.T, s Store, tenant, tool string) policy.GameUsage {
	t.Helper()
	got, err := s.GameUsage(ctx, tenant, []string{tool})
	if err != nil || len(got) != 1 {
		t.Fatalf("GameUsage = %v, %v", got, err)
	}
	return got[tool]
}

func wantUsage(t *testing.T, s Store, calls, amount int64) {
	t.Helper()
	if got := usage(t, s, "t", "sell"); got != (policy.GameUsage{Calls: calls, Amount: amount}) {
		t.Fatalf("the game used %+v, want %d calls and %d", got, calls, amount)
	}
}

// Each step goes on where the one before it stopped.
func gameLimits(t *testing.T, f Factory) {
	type step struct {
		player  int
		caps    core.Caps
		amount  int64
		release bool   // the call did not happen
		want    string // code, "" for a claim
		calls   int64  // what the game used afterwards
		sum     int64
	}
	calls := core.Caps{PerDayCalls: 2, GamePerDayCalls: 3}
	amounts := core.Caps{PerDayAmount: 60, GamePerDayAmount: 100}
	tests := []struct {
		name  string
		steps []step
	}{
		{"calls", []step{{1, calls, 0, false, "", 1, 0}, {1, calls, 0, false, "", 2, 0}, {1, calls, 0, false, "daily_call_cap", 2, 0},
			{2, calls, 0, false, "", 3, 0}, {3, calls, 0, false, "game_daily_call_cap", 3, 0}}},
		{"amounts, a smaller one still fits", []step{{1, amounts, 60, false, "", 1, 60}, {2, amounts, 41, false, "game_daily_amount_cap", 1, 60},
			{2, amounts, 40, false, "", 2, 100}, {3, amounts, 1, false, "game_daily_amount_cap", 2, 100}, {3, amounts, 0, false, "", 3, 100}}},
		{"a released call makes room again", []step{{1, amounts, 60, false, "", 1, 60}, {2, amounts, 40, true, "", 1, 60}, {3, amounts, 40, false, "", 2, 100}}},
		{"the limit of the player is named first", []step{{1, core.Caps{PerDayAmount: 50, GamePerDayAmount: 50}, 50, false, "", 1, 50},
			{1, core.Caps{PerDayAmount: 50, GamePerDayAmount: 50}, 1, false, "daily_amount_cap", 1, 50}}},
		{"the cooldown is named before both", []step{{1, core.Caps{CooldownSeconds: 60, PerDayCalls: 1, GamePerDayCalls: 1}, 0, false, "", 1, 0},
			{1, core.Caps{CooldownSeconds: 60, PerDayCalls: 1, GamePerDayCalls: 1}, 0, false, "cooldown", 1, 0}}},
		{"calls are named before amounts", []step{{1, core.Caps{PerDayCalls: 1, GamePerDayCalls: 1, PerDayAmount: 5, GamePerDayAmount: 5}, 5, false, "", 1, 5},
			{2, core.Caps{PerDayCalls: 1, GamePerDayCalls: 1, PerDayAmount: 5, GamePerDayAmount: 5}, 5, false, "game_daily_call_cap", 1, 5}}},
		{"a limit that is set at noon knows the morning", []step{{1, core.Caps{}, 70, false, "", 1, 70}, {2, core.Caps{}, 20, false, "", 2, 90},
			{3, amounts, 11, false, "game_daily_amount_cap", 2, 90}, {3, amounts, 10, false, "", 3, 100},
			{4, core.Caps{PerDayCalls: 1, GamePerDayCalls: 3}, 0, false, "game_daily_call_cap", 3, 100}}},
		{"a limit that is lowered below the use, and taken away", []step{{1, amounts, 60, false, "", 1, 60},
			{2, core.Caps{PerDayAmount: 10, GamePerDayAmount: 50}, 1, false, "game_daily_amount_cap", 1, 60}, {2, core.Caps{PerDayAmount: 10}, 1, false, "", 2, 61}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := f(t, policy.DefaultLimits, newClock().now)
			for i, st := range tc.steps {
				r, d, err := s.Reserve(ctx, who(st.player), sell(st.caps), st.amount)
				if err != nil || d.Code != st.want || d.Allowed != (st.want == "") {
					t.Fatalf("step %d: got %+v %v, want code %q", i, d, err, st.want)
				}
				if d.Allowed || st.want == "game_daily_call_cap" || st.want == "game_daily_amount_cap" {
					now := policy.GameUse{Day: "2026-01-01", Calls: st.calls, Amount: st.sum, CallsCap: int64(st.caps.GamePerDayCalls), AmountCap: st.caps.GamePerDayAmount}
					if st.release {
						now.Calls++
						now.Amount += st.amount
					}
					if r.Game != now {
						t.Fatalf("step %d: Reserve saw %+v, want %+v", i, r.Game, now)
					}
				}
				if !d.Allowed && (r.Key != "" || r.GameKey != "") {
					t.Fatalf("step %d: a refused call has a claim: %+v", i, r)
				}
				if err := s.Settle(ctx, r, !st.release); err != nil {
					t.Fatal(err)
				}
				wantUsage(t, s, st.calls, st.sum)
			}
		})
	}
}

func gameScopes(t *testing.T, f Factory) {
	c := newClock()
	s := f(t, policy.DefaultLimits, c.now)
	full := sell(core.Caps{PerDayAmount: 10, GamePerDayAmount: 10})
	claim := func(p core.Principal, tool core.Tool, want string) {
		t.Helper()
		if _, d, err := s.Reserve(ctx, p, tool, 10); err != nil || d.Code != want {
			t.Fatalf("got %+v %v, want %q", d, err, want)
		}
	}
	claim(who(1), full, "")
	claim(who(2), full, "game_daily_amount_cap")
	claim(core.Principal{TenantID: "t2", PlayerID: "p2"}, full, "")
	more := full
	more.Name = "sell_more"
	claim(who(2), more, "")
	read := core.Tool{Name: "state", Tier: core.TierRead}
	if r, d, err := s.Reserve(ctx, who(1), read, 0); err != nil || !d.Allowed || r.GameKey != "" || r.Game != (policy.GameUse{}) {
		t.Fatalf("a read is not counted for the game: %+v %+v %v", r, d, err)
	}
	got, err := s.GameUsage(ctx, "t", []string{"sell", "sell_more", "state", "never"})
	one := policy.GameUsage{Calls: 1, Amount: 10}
	if err != nil || len(got) != 4 || got["sell"] != one || got["sell_more"] != one || got["state"] != (policy.GameUsage{}) || got["never"] != (policy.GameUsage{}) {
		t.Fatalf("GameUsage = %+v, %v", got, err)
	}
	if got, err := s.GameUsage(ctx, "t", nil); err != nil || len(got) != 0 {
		t.Fatalf("no tools: %v, %v", got, err)
	}
	c.advance(14 * time.Hour) // midnight, to the second
	wantUsage(t, s, 0, 0)
	claim(who(2), full, "")
	wantUsage(t, s, 1, 10)
}

func gameMidnight(t *testing.T, f Factory) {
	c := newClock()
	s := f(t, policy.DefaultLimits, c.now)
	tool := sell(core.Caps{PerDayAmount: 50, GamePerDayAmount: 50})
	c.advance(14*time.Hour - time.Second)
	old, _, _ := s.Reserve(ctx, who(1), tool, 50)
	c.advance(2 * time.Second)
	if _, d, _ := s.Reserve(ctx, who(2), tool, 50); !d.Allowed {
		t.Fatalf("a new day: %+v", d)
	}
	if err := s.Settle(ctx, old, false); err != nil {
		t.Fatal(err)
	}
	wantUsage(t, s, 1, 50) // today did not change
	c.advance(-2 * time.Second)
	wantUsage(t, s, 0, 0) // yesterday did
}

// The largest integers, with and without limits. One player must not stop a tool for the others with an error, nor
// make room, and releasing gives back exactly what was added.
func gameHuge(t *testing.T, f Factory) {
	const most = core.MaxLimit
	s := f(t, policy.DefaultLimits, newClock().now)
	free := sell(core.Caps{})
	claim := func(p int, tool core.Tool, amount int64, want string) policy.Reservation {
		t.Helper()
		r, d, err := s.Reserve(ctx, who(p), tool, amount)
		if err != nil || d.Code != want {
			t.Fatalf("%d by p%d: got %+v %v, want %q", amount, p, d, err, want)
		}
		return r
	}
	give := func(r policy.Reservation) {
		t.Helper()
		if err := s.Settle(ctx, r, false); err != nil {
			t.Fatal(err)
		}
	}
	claim(1, free, 100, "")
	huge := claim(1, free, math.MaxInt64, "")
	wantUsage(t, s, 2, most)
	again := claim(1, free, math.MaxInt64, "")
	claim(2, free, 7, "")
	wantUsage(t, s, 4, most)
	// A limit that is set now, however large, finds no room for the player or the game.
	claim(1, sell(core.Caps{PerDayAmount: math.MaxInt64}), 1, "daily_amount_cap")
	claim(3, sell(core.Caps{PerDayAmount: 5, GamePerDayAmount: math.MaxInt64}), 1, "game_daily_amount_cap")
	give(again)
	wantUsage(t, s, 3, most)
	give(huge)
	wantUsage(t, s, 2, 100)
	// The player's own sum is right too: 100 of 101 are used.
	claim(1, sell(core.Caps{PerDayAmount: 101}), 2, "daily_amount_cap")
	claim(1, sell(core.Caps{PerDayAmount: 101}), 1, "")
	wantUsage(t, s, 3, 101)
}

// The same claim is settled again, as when the client of a store repeats a command. Other claims stay.
func settledOnce(t *testing.T, f Factory) {
	for _, tc := range []struct {
		name          string
		unknown, keep bool
		want          policy.GameUsage // with two other claims of 10
	}{
		{"given back", false, false, policy.GameUsage{Calls: 2, Amount: 20}},
		{"kept", false, true, policy.GameUsage{Calls: 3, Amount: 30}},
		{"kept with an unknown outcome", true, true, policy.GameUsage{Calls: 3, Amount: 30, UnknownCalls: 1, UnknownAmount: 10}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := f(t, policy.DefaultLimits, newClock().now)
			var claims []policy.Reservation
			seen := map[string]bool{}
			for range 3 {
				r, d, err := s.Reserve(ctx, who(1), sell(core.Caps{}), 10)
				if err != nil || !d.Allowed || r.ID == "" || seen[r.ID] {
					t.Fatalf("got %+v %+v %v, want a claim with an id of its own", r, d, err)
				}
				seen[r.ID] = true
				claims = append(claims, r)
			}
			r := claims[1]
			r.Unknown = tc.unknown
			for range 3 {
				if err := s.Settle(ctx, r, tc.keep); err != nil {
					t.Fatal(err)
				}
			}
			if got := usage(t, s, "t", "sell"); got != tc.want {
				t.Errorf("the game used %+v, want %+v", got, tc.want)
			}
			// The player's own counter says the same.
			left := 40 - tc.want.Amount
			if _, d, err := s.Reserve(ctx, who(1), sell(core.Caps{PerDayAmount: 40}), left+1); err != nil || d.Code != "daily_amount_cap" {
				t.Errorf("one more than is left: %+v, %v", d, err)
			}
			if _, d, err := s.Reserve(ctx, who(1), sell(core.Caps{PerDayAmount: 40}), left); err != nil || !d.Allowed {
				t.Errorf("what is left: %+v, %v", d, err)
			}
		})
	}
}

// Redis may lose its data while a call runs. Its claim is then given back to a record that does not have it. That
// makes no room for more than one day of the player or the game.
func neverBelowZero(t *testing.T, f Factory) {
	s := f(t, policy.DefaultLimits, newClock().now)
	tool := sell(core.Caps{PerDayCalls: 2, PerDayAmount: 60, GamePerDayCalls: 3, GamePerDayAmount: 70})
	claim := func(p int, amount int64, want string) policy.Reservation {
		t.Helper()
		r, d, err := s.Reserve(ctx, who(p), tool, amount)
		if err != nil || d.Code != want {
			t.Fatalf("got %+v %v, want %q", d, err, want)
		}
		return r
	}
	give := func(r policy.Reservation) {
		t.Helper()
		if err := s.Settle(ctx, r, false); err != nil {
			t.Fatal(err)
		}
	}
	lost := claim(1, 60, "")
	give(lost)
	claim(1, 10, "")
	for _, id := range []string{"lost-1", "lost-2"} { // claims that the record does not have
		lost.ID = id
		give(lost)
	}
	wantUsage(t, s, 0, 0)
	claim(1, 61, "daily_amount_cap") // the whole day of the player, and no more
	claim(1, 60, "")
	claim(2, 11, "game_daily_amount_cap")
	claim(1, 0, "")
	claim(1, 0, "daily_call_cap")
	claim(2, 10, "")
	claim(3, 0, "game_daily_call_cap")
}

// What is kept with an unknown outcome is used, and is known to be unknown.
func gameUnknown(t *testing.T, f Factory) {
	c := newClock()
	s := f(t, policy.DefaultLimits, c.now)
	tool := sell(core.Caps{PerDayAmount: 50, GamePerDayAmount: 500, CooldownSeconds: 60})
	for i, st := range []struct{ unknown, keep bool }{{false, true}, {true, true}, {false, false}, {true, false}, {true, true}} {
		r, d, err := s.Reserve(ctx, who(i), tool, 10)
		if err != nil || !d.Allowed {
			t.Fatal(d, err)
		}
		r.Unknown = st.unknown
		if err := s.Settle(ctx, r, st.keep); err != nil {
			t.Fatal(err)
		}
		if _, d, _ := s.Reserve(ctx, who(i), tool, 0); st.keep != (d.Code == "cooldown") {
			t.Errorf("call %d: the next one gets %+v", i, d)
		}
	}
	// The two that were given back left room for the next calls, of 0.
	if got, want := usage(t, s, "t", "sell"), (policy.GameUsage{Calls: 5, Amount: 30, UnknownCalls: 2, UnknownAmount: 20}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	// It belongs to the day of the claim.
	c.advance(14*time.Hour - time.Second)
	r, _, _ := s.Reserve(ctx, who(9), tool, 7)
	c.advance(2 * time.Second)
	r.Unknown = true
	if err := s.Settle(ctx, r, true); err != nil {
		t.Fatal(err)
	}
	wantUsage(t, s, 0, 0)
	c.advance(-2 * time.Second)
	if got, want := usage(t, s, "t", "sell"), (policy.GameUsage{Calls: 6, Amount: 37, UnknownCalls: 3, UnknownAmount: 27}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func concurrentGame(t *testing.T, f Factory) {
	for _, tc := range []struct {
		name         string
		caps         core.Caps
		amount       int64
		calls, total int64 // exactly what fits
	}{
		{"amount", core.Caps{PerDayAmount: 50, GamePerDayAmount: 100}, 7, 14, 98},
		{"calls", core.Caps{PerDayCalls: 10, GamePerDayCalls: 33}, 1, 33, 33},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := f(t, policy.DefaultLimits, newClock().now)
			var mu sync.Mutex
			var kept []policy.Reservation
			var wg sync.WaitGroup
			for i := range 200 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					r, d, err := s.Reserve(ctx, who(i%40), sell(tc.caps), tc.amount)
					if err != nil {
						t.Error(err)
					}
					if d.Allowed {
						mu.Lock()
						kept = append(kept, r)
						mu.Unlock()
					}
				}()
			}
			wg.Wait()
			if int64(len(kept)) != tc.calls {
				t.Fatalf("%d calls passed, want exactly %d", len(kept), tc.calls)
			}
			wantUsage(t, s, tc.calls, tc.total)
			for _, r := range kept {
				wg.Add(1)
				go func() {
					defer wg.Done()
					if err := s.Settle(ctx, r, false); err != nil {
						t.Error(err)
					}
				}()
			}
			wg.Wait()
			wantUsage(t, s, 0, 0)
		})
	}
}

// Random calls of some players, releases in any order, and limits that change while the days pass.
func gameRandom(t *testing.T, f Factory) {
	type sum struct{ calls, amount int64 }
	codes := map[string]int{}
	for seed := range uint64(15) {
		rnd := rand.New(rand.NewPCG(seed, 2)) //nolint:gosec // test data, not a secret
		c := newClock()
		s := f(t, policy.DefaultLimits, c.now)
		used := map[string]sum{} // by day, and by day and player
		type open struct {
			r      policy.Reservation
			keys   []string
			amount int64
		}
		var flight []open
		var caps core.Caps
		for n := range 150 {
			if n%25 == 0 {
				caps = core.Caps{PerDayCalls: rnd.IntN(8), PerDayAmount: rnd.Int64N(60), GamePerDayCalls: rnd.IntN(20), GamePerDayAmount: rnd.Int64N(150)}
			}
			if rnd.IntN(10) == 0 {
				c.advance(time.Duration(rnd.IntN(8)) * time.Hour)
			}
			if len(flight) > 0 && rnd.IntN(3) == 0 {
				i := rnd.IntN(len(flight))
				o, keep := flight[i], rnd.IntN(2) == 0
				flight = append(flight[:i], flight[i+1:]...)
				if err := s.Settle(ctx, o.r, keep); err != nil {
					t.Fatal(err)
				}
				if !keep {
					for _, k := range o.keys {
						used[k] = sum{used[k].calls - 1, used[k].amount - o.amount}
					}
				}
			}
			p, amount, day := rnd.IntN(4), rnd.Int64N(25), c.now().Format("2006-01-02")
			keys := []string{day, fmt.Sprint(day, p)}
			game, mine := used[keys[0]], used[keys[1]]
			want := ""
			switch {
			case caps.PerDayCalls > 0 && mine.calls >= int64(caps.PerDayCalls):
				want = "daily_call_cap"
			case caps.PerDayAmount > 0 && mine.amount+amount > caps.PerDayAmount:
				want = "daily_amount_cap"
			case caps.GamePerDayCalls > 0 && game.calls >= int64(caps.GamePerDayCalls):
				want = "game_daily_call_cap"
			case caps.GamePerDayAmount > 0 && game.amount+amount > caps.GamePerDayAmount:
				want = "game_daily_amount_cap"
			}
			r, d, err := s.Reserve(ctx, who(p), sell(caps), amount)
			if err != nil || d.Code != want {
				t.Fatalf("seed %d, call %d with %+v: got %+v %v, want %q", seed, n, caps, d, err, want)
			}
			codes[d.Code]++
			if d.Allowed {
				for _, k := range keys {
					used[k] = sum{used[k].calls + 1, used[k].amount + amount}
				}
				flight = append(flight, open{r, keys, amount})
			}
			wantUsage(t, s, used[day].calls, used[day].amount)
		}
	}
	for _, code := range []string{"", "daily_call_cap", "daily_amount_cap", "game_daily_call_cap", "game_daily_amount_cap"} {
		if codes[code] < 20 {
			t.Errorf("the test proves little: %v", codes)
			break
		}
	}
}
