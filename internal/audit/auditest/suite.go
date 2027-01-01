// Package auditest is the behavior contract every audit.Store must pass. Ring and Postgres
// both run it.
package auditest

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
)

// Factory builds a fresh, empty store.
type Factory func(t *testing.T) audit.Store

var base = time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

func ev(tenant, player, tool, outcome string, at time.Duration) audit.Event {
	return audit.Event{Time: base.Add(at), Tenant: tenant, Player: player, Tool: tool, Tier: "action",
		Outcome: outcome, ArgsSHA: "sha"}
}

func ids(es []audit.Stored) []int64 {
	out := make([]int64, len(es))
	for i, e := range es {
		out[i] = e.ID
	}
	return out
}

// Run runs the contract.
func Run(t *testing.T, mk Factory) {
	ctx := context.Background()
	seed := func(t *testing.T, s audit.Store) {
		t.Helper()
		for _, e := range []audit.Event{
			ev("t1", "alice", "get_state", "ok", 0),
			ev("t1", "alice", "build", "denied", time.Minute),
			ev("t1", "bob", "build", "ok", 2*time.Minute),
			ev("t2", "alice", "build", "ok", 3*time.Minute),
			ev("t1", "alice", "sell", "error", 4*time.Minute),
		} {
			s.Record(ctx, e)
		}
	}

	t.Run("active players and usage", func(t *testing.T) {
		s := mk(t)
		seed(t, s)
		admin := ev("t1", "ops-alice", "admin.switch.on", "ok", 5*time.Minute)
		admin.Tier = audit.AdminTier
		s.Record(ctx, admin)                                // an admin is not a player and a switch is not a tool
		for i, player := range []string{"alice", "carol"} { // a decision is not a call, and carol has no agent that calls
			decision := ev("t1", player, "player.approve.build", "ok", time.Duration(6+i)*time.Minute)
			decision.Tier = audit.PlayerTier
			s.Record(ctx, decision)
		}

		players, err := s.ActivePlayers(ctx, "t1", base.Add(time.Minute), 10)
		if err != nil {
			t.Fatal(err)
		}
		want := []audit.PlayerActivity{
			{Player: "alice", LastSeen: base.Add(4 * time.Minute), Counts: audit.Counts{Denied: 1, Error: 1}, Tools: []string{"build", "sell"}},
			{Player: "bob", LastSeen: base.Add(2 * time.Minute), Counts: audit.Counts{OK: 1}, Tools: []string{"build"}},
		}
		if !reflect.DeepEqual(players, want) {
			t.Errorf("players = %+v, want %+v", players, want)
		}
		if one, err := s.ActivePlayers(ctx, "t1", base, 1); err != nil || len(one) != 1 || one[0].Player != "alice" {
			t.Errorf("limit 1 = %+v, %v, want only the most recent", one, err)
		}
		usage, err := s.Usage(ctx, "t1", base)
		if err != nil {
			t.Fatal(err)
		}
		wantUsage := []audit.ToolUsage{
			{Tool: "build", Counts: audit.Counts{OK: 1, Denied: 1}, Players: 2},
			{Tool: "get_state", Counts: audit.Counts{OK: 1}, Players: 1},
			{Tool: "sell", Counts: audit.Counts{Error: 1}, Players: 1},
		}
		if !reflect.DeepEqual(usage, wantUsage) {
			t.Errorf("usage = %+v, want %+v", usage, wantUsage)
		}
		if none, err := s.Usage(ctx, "t1", base.Add(time.Hour)); err != nil || len(none) != 0 {
			t.Errorf("nothing since then: %+v, %v", none, err)
		}
	})

	t.Run("agent players", func(t *testing.T) {
		s := mk(t)
		if at, err := s.Oldest(ctx, "t1"); err != nil || !at.IsZero() {
			t.Errorf("oldest of nothing = %v, %v", at, err)
		}
		at := func(tenant, player, tier, outcome string, d time.Duration) {
			s.Record(ctx, audit.Event{Time: base.Add(d), Tenant: tenant, Player: player, Tool: "build", Tier: tier, Outcome: outcome, ArgsSHA: "sha"})
		}
		from, to := time.Minute, 10*time.Minute
		// Sorted by bytes: upper case before lower case, and what is not ASCII last.
		for _, p := range []string{"b", "a", "\u00e9", "B", "a-1", "a1", "Z"} {
			at("t1", p, "action", "ok", 5*time.Minute)
		}
		at("t1", "a", "read", "ok", 9*time.Minute) // not in the order of time
		at("t1", "a", "action", "ok", from)
		at("t1", "a", "action", "denied", 2*time.Minute)
		at("t1", "a", "action", "ok", to)                    // the end is not in the range
		at("t1", "a", "action", "ok", from-time.Microsecond) // nor is what was before
		at("t1", "only denied", "action", "denied", 5*time.Minute)
		at("t1", "only failed", "action", "error", 5*time.Minute)
		at("t1", "only before", "action", "ok", 0)
		at("t1", "only after", "action", "ok", to)
		at("t1", "staff", audit.AdminTier, "ok", 5*time.Minute)
		at("t1", "decided", audit.PlayerTier, "ok", 5*time.Minute)
		at("t2", "other tenant", "action", "ok", -time.Hour)

		want := []string{"B", "Z", "a", "a-1", "a1", "b", "\u00e9"}
		for _, size := range []int{1, 2, 3, 7, 100} {
			var got []string
			for after := ""; ; {
				page, err := s.AgentPlayers(ctx, "t1", after, base.Add(from), base.Add(to), size)
				if err != nil || len(page) > size {
					t.Fatalf("page of %d (%v), want at most %d", len(page), err, size)
				}
				if len(page) == 0 {
					break
				}
				for _, p := range page {
					got = append(got, p.Player)
				}
				after = page[len(page)-1].Player
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("pages of %d: %q, want %q", size, got, want)
			}
		}
		page, err := s.AgentPlayers(ctx, "t1", "Z", base.Add(from), base.Add(to), 1)
		if want := []audit.AgentPlayer{{Player: "a", First: base.Add(from), Last: base.Add(9 * time.Minute), Calls: 3}}; err != nil || !reflect.DeepEqual(page, want) {
			t.Errorf("got %+v (%v), want %+v", page, err, want)
		}
		if at, err := s.Oldest(ctx, "t1"); err != nil || !at.Equal(base) {
			t.Errorf("oldest = %v, %v, want %v", at, err, base)
		}
	})

	t.Run("calls", func(t *testing.T) {
		s := mk(t)
		at := func(tenant, player, tool, tier string, d time.Duration) {
			s.Record(ctx, audit.Event{Time: base.Add(d), Tenant: tenant, Player: player, Tool: tool, Tier: tier, Outcome: "denied", Code: "cooldown", ArgsSHA: "sha"})
		}
		// Not in the order of time, as when replicas write their batches.
		at("t1", "late", "build", "action", 3*time.Minute)
		at("t1", "to", "build", "action", 4*time.Minute)
		at("t1", "from", "build", "action", time.Minute)
		at("t1", "before", "build", "action", time.Minute-time.Microsecond)
		for _, p := range []string{"same1", "same2", "same3"} {
			at("t1", p, "sell", "action", 2*time.Minute)
		}
		at("t1", "same4", "build", "action", 2*time.Minute)
		at("t1", "other tool", "get_state", "read", 2*time.Minute)
		at("t2", "other tenant", "build", "action", 2*time.Minute)
		at("t1", "ops", "build", audit.AdminTier, 2*time.Minute)
		at("t1", "a player who approves", "build", "player", 2*time.Minute)

		read := func(tenant string, tools []string, most int) (got []audit.Call) {
			t.Helper()
			err := s.Calls(ctx, tenant, tools, base.Add(time.Minute), base.Add(4*time.Minute), func(c audit.Call) bool {
				got = append(got, c)
				return len(got) < most
			})
			if err != nil {
				t.Fatal(err)
			}
			return got
		}
		players := func(calls []audit.Call) (out []string) {
			for _, c := range calls {
				out = append(out, c.Player)
			}
			return out
		}
		both := []string{"build", "sell"}
		all := read("t1", both, 100)
		if want := []string{"from", "same1", "same2", "same3", "same4", "late"}; !reflect.DeepEqual(players(all), want) {
			t.Errorf("got %q, want %q", players(all), want)
		}
		if want := (audit.Call{Player: "from", Tool: "build", Outcome: "denied", Code: "cooldown", Time: base.Add(time.Minute)}); len(all) > 0 && all[0] != want {
			t.Errorf("got %+v, want %+v", all[0], want)
		}
		for _, tc := range []struct {
			tenant string
			tools  []string
			most   int
			want   []string
		}{
			{"t1", both, 1, []string{"from"}}, // stops early, and
			{"t1", both, 3, []string{"from", "same1", "same2"}},
			{"t1", []string{"sell"}, 100, []string{"same1", "same2", "same3"}}, // the store still works
			{"t2", both, 100, []string{"other tenant"}},
			{"t1", nil, 100, nil},
			{"t1", []string{"nope"}, 100, nil},
			{"t3", both, 100, nil},
		} {
			if got := players(read(tc.tenant, tc.tools, tc.most)); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("%+v: got %q", tc, got)
			}
		}

		gone, cancel := context.WithCancel(ctx)
		cancel()
		if err := s.Calls(gone, "t1", both, base, base.Add(time.Hour), func(audit.Call) bool { return true }); err == nil {
			t.Error("a caller who is gone gets an error, or the answer looks complete")
		}
	})

	t.Run("newest first with all fields", func(t *testing.T) {
		s := mk(t)
		e := audit.Event{Time: base, Tenant: "t1", Player: "alice", Tool: "build", Tier: "action",
			Outcome: "denied", Code: "daily_amount_cap", ArgsSHA: "abc"}
		s.Record(ctx, e)
		s.Record(ctx, ev("t1", "alice", "sell", "ok", time.Minute))
		got, err := s.Query(ctx, audit.Query{Tenant: "t1"})
		if err != nil || len(got) != 2 {
			t.Fatalf("got %v, %v", got, err)
		}
		if got[0].ID <= got[1].ID || got[0].Tool != "sell" {
			t.Errorf("not newest first: %v", ids(got))
		}
		last := got[1]
		if last.Tenant != e.Tenant || last.Player != e.Player || last.Tool != e.Tool || last.Tier != e.Tier ||
			last.Outcome != e.Outcome || last.Code != e.Code || last.ArgsSHA != e.ArgsSHA || !last.Time.Equal(e.Time) {
			t.Errorf("round trip lost data: %+v", last)
		}
	})

	t.Run("a player's decisions are in the feed", func(t *testing.T) {
		s := mk(t)
		seed(t, s)
		decision := ev("t1", "alice", "player.deny.build", "ok", 5*time.Minute)
		decision.Tier = audit.PlayerTier
		s.Record(ctx, decision)
		for who, want := range map[string]int{"alice": 4, "bob": 1, "": 5} {
			if got, err := s.Query(ctx, audit.Query{Tenant: "t1", Player: who}); err != nil || len(got) != want {
				t.Errorf("player %q sees %d events (%v), want %d", who, len(got), err, want)
			}
		}
		got, err := s.Query(ctx, audit.Query{Tenant: "t1", Tool: "player.deny.build"})
		if err != nil || len(got) != 1 || got[0].Tier != audit.PlayerTier {
			t.Errorf("filter by the event's name = %+v, %v", got, err)
		}
	})

	t.Run("empty store", func(t *testing.T) {
		got, err := mk(t).Query(ctx, audit.Query{Tenant: "t1"})
		if err != nil || len(got) != 0 {
			t.Errorf("got %v, %v", got, err)
		}
	})

	filters := []struct {
		name string
		q    audit.Query
		want int
	}{
		{"tenant isolation t1", audit.Query{Tenant: "t1"}, 4},
		{"tenant isolation t2", audit.Query{Tenant: "t2"}, 1},
		{"unknown tenant", audit.Query{Tenant: "nope"}, 0},
		{"player", audit.Query{Tenant: "t1", Player: "alice"}, 3},
		{"other player", audit.Query{Tenant: "t1", Player: "bob"}, 1},
		{"player in other tenant only", audit.Query{Tenant: "t2", Player: "bob"}, 0},
		{"tool", audit.Query{Tenant: "t1", Tool: "build"}, 2},
		{"outcome", audit.Query{Tenant: "t1", Outcome: "denied"}, 1},
		{"since is inclusive", audit.Query{Tenant: "t1", Since: base.Add(time.Minute)}, 3},
		{"since after all", audit.Query{Tenant: "t1", Since: base.Add(time.Hour)}, 0},
		{"combined", audit.Query{Tenant: "t1", Player: "alice", Tool: "build", Outcome: "denied"}, 1},
		{"combined no match", audit.Query{Tenant: "t1", Player: "bob", Outcome: "denied"}, 0},
	}
	for _, tt := range filters {
		t.Run("filter "+tt.name, func(t *testing.T) {
			s := mk(t)
			seed(t, s)
			got, err := s.Query(ctx, tt.q)
			if err != nil || len(got) != tt.want {
				t.Fatalf("got %d events (%v), want %d", len(got), err, tt.want)
			}
			for _, e := range got {
				if e.Tenant != tt.q.Tenant {
					t.Errorf("leaked tenant %q", e.Tenant)
				}
			}
		})
	}

	t.Run("cursor paging has no duplicates or gaps", func(t *testing.T) {
		s := mk(t)
		for i := 0; i < 25; i++ {
			s.Record(ctx, ev("t1", "alice", "build", "ok", time.Duration(i)*time.Second))
		}
		s.Record(ctx, ev("t2", "alice", "build", "ok", 0)) // other tenant interleaved
		for i := 0; i < 5; i++ {
			s.Record(ctx, ev("t1", "alice", "build", "ok", time.Duration(25+i)*time.Second))
		}
		seen := map[int64]bool{}
		var all []int64
		q := audit.Query{Tenant: "t1", Limit: 7}
		for pages := 0; pages < 10; pages++ {
			got, err := s.Query(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) == 0 {
				break
			}
			if len(got) > 7 {
				t.Fatalf("page of %d exceeds limit", len(got))
			}
			for _, e := range got {
				if seen[e.ID] {
					t.Fatalf("duplicate id %d", e.ID)
				}
				seen[e.ID] = true
				if n := len(all); n > 0 && e.ID >= all[n-1] {
					t.Fatalf("not strictly descending: %d after %d", e.ID, all[n-1])
				}
				all = append(all, e.ID)
			}
			q.Before = got[len(got)-1].ID
		}
		if len(all) != 30 {
			t.Errorf("paged %d events, want 30", len(all))
		}
	})

	t.Run("limit clamp", func(t *testing.T) {
		s := mk(t)
		for i := 0; i < audit.MaxLimit+20; i++ {
			s.Record(ctx, ev("t1", "alice", "build", "ok", time.Duration(i)*time.Second))
		}
		for _, tt := range []struct{ limit, want int }{
			{0, audit.DefaultLimit}, {-3, audit.DefaultLimit}, {5, 5},
			{audit.MaxLimit + 1000, audit.MaxLimit},
		} {
			got, err := s.Query(ctx, audit.Query{Tenant: "t1", Limit: tt.limit})
			if err != nil || len(got) != tt.want {
				t.Errorf("limit %d: got %d (%v), want %d", tt.limit, len(got), err, tt.want)
			}
		}
	})

	t.Run("prune removes only older events", func(t *testing.T) {
		s := mk(t)
		seed(t, s) // times base+0..4m, t2 included
		n, err := s.Prune(ctx, base.Add(2*time.Minute))
		if err != nil || n != 2 {
			t.Fatalf("pruned %d (%v), want 2", n, err)
		}
		got, _ := s.Query(ctx, audit.Query{Tenant: "t1"})
		if len(got) != 2 {
			t.Errorf("t1 has %d events, want 2", len(got))
		}
		for _, e := range got {
			if e.Time.Before(base.Add(2 * time.Minute)) {
				t.Errorf("old event survived: %+v", e)
			}
		}
		if got, _ := s.Query(ctx, audit.Query{Tenant: "t2"}); len(got) != 1 {
			t.Errorf("t2 event at the cutoff boundary or later must survive, got %d", len(got))
		}
		if n, err := s.Prune(ctx, base.Add(2*time.Minute)); err != nil || n != 0 {
			t.Errorf("second prune = %d, %v", n, err)
		}
	})

	t.Run("ids keep increasing after prune", func(t *testing.T) {
		s := mk(t)
		s.Record(ctx, ev("t1", "alice", "build", "ok", 0))
		first, _ := s.Query(ctx, audit.Query{Tenant: "t1"})
		if _, err := s.Prune(ctx, base.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		s.Record(ctx, ev("t1", "alice", "build", "ok", 0))
		second, _ := s.Query(ctx, audit.Query{Tenant: "t1"})
		if len(first) != 1 || len(second) != 1 || second[0].ID <= first[0].ID {
			t.Errorf("ids must never be reused: %v then %v", ids(first), ids(second))
		}
	})

	t.Run("record never panics on empty fields", func(t *testing.T) {
		s := mk(t)
		s.Record(ctx, audit.Event{})
		s.Record(ctx, audit.Event{Tenant: "t1"})
		if got, err := s.Query(ctx, audit.Query{Tenant: "t1"}); err != nil || len(got) != 1 {
			t.Errorf("got %v, %v", got, err)
		}
	})
}
