// Package groupstest is the behavior contract every groups.Store must pass. Memory and Postgres both run it.
package groupstest

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sync"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/groups"
)

// Factory builds a fresh, empty store that reads the time from now.
type Factory func(t *testing.T, now func() time.Time) groups.Store

var start = time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)

// Run runs the contract.
func Run(t *testing.T, mk Factory) {
	ctx := context.Background()
	type rig struct {
		groups.Store
		now *time.Time
	}
	fresh := func(t *testing.T) rig {
		now := start
		return rig{mk(t, func() time.Time { return now }), &now}
	}
	set := func(t *testing.T, s groups.Store, tenant, group string, until time.Time, players ...string) {
		t.Helper()
		if err := s.Set(ctx, tenant, group, until, players); err != nil {
			t.Fatal(err)
		}
	}
	want := func(t *testing.T, s groups.Store, tenant, player, group string, until time.Time) {
		t.Helper()
		m, err := s.Get(ctx, tenant, player)
		if err != nil {
			t.Fatal(err)
		}
		if m.Player != player || m.Group != group || !m.Until.Equal(until) || m.Until.IsZero() != until.IsZero() {
			t.Fatalf("%s/%s = %+v, want %q until %v", tenant, player, m, group, until)
		}
	}
	var never time.Time
	hour := start.Add(time.Hour)

	t.Run("nobody is in a group at first", func(t *testing.T) {
		want(t, fresh(t), "t1", "p1", "", never)
	})
	t.Run("set, change and take out", func(t *testing.T) {
		s := fresh(t)
		set(t, s, "t1", "new", hour, "p1", "p2")
		want(t, s, "t1", "p1", "new", hour)
		want(t, s, "t1", "p2", "new", hour)
		want(t, s, "t1", "P1", "", never) // an id is exact
		set(t, s, "t1", "subscriber", never, "p1")
		want(t, s, "t1", "p1", "subscriber", never) // the earlier end is gone
		want(t, s, "t1", "p2", "new", hour)
		set(t, s, "t1", "", never, "p1", "nobody")
		want(t, s, "t1", "p1", "", never)
		want(t, s, "t1", "p2", "new", hour)
	})
	t.Run("a player named twice", func(t *testing.T) {
		s := fresh(t)
		set(t, s, "t1", "new", never, "p1", "p2", "p1")
		want(t, s, "t1", "p1", "new", never)
		set(t, s, "t1", "", never, "p1", "p1")
		want(t, s, "t1", "p1", "", never)
	})
	t.Run("games are apart", func(t *testing.T) {
		s := fresh(t)
		set(t, s, "t1", "new", never, "p1")
		set(t, s, "t2", "subscriber", never, "p1")
		set(t, s, "t1", "", never, "p1")
		want(t, s, "t1", "p1", "", never)
		want(t, s, "t2", "p1", "subscriber", never)
	})
	t.Run("it ends at until", func(t *testing.T) {
		s := fresh(t)
		set(t, s, "t1", "subscriber", hour.In(time.FixedZone("x", 3600)), "p1")
		*s.now = hour.Add(-time.Microsecond)
		want(t, s, "t1", "p1", "subscriber", hour)
		*s.now = hour
		want(t, s, "t1", "p1", "", never)
		set(t, s, "t1", "subscriber", hour.Add(time.Hour), "p1")
		want(t, s, "t1", "p1", "subscriber", hour.Add(time.Hour))
	})
	t.Run("prune deletes only what has ended", func(t *testing.T) {
		s := fresh(t)
		set(t, s, "t1", "new", hour, "p1", "p2")
		set(t, s, "t2", "new", hour.Add(time.Second), "p1")
		set(t, s, "t1", "subscriber", never, "p3")
		for _, step := range []struct {
			at   time.Time
			want int64
		}{{start, 0}, {hour, 2}, {hour, 0}, {hour.AddDate(50, 0, 0), 1}} {
			if n, err := s.Prune(ctx, step.at); err != nil || n != step.want {
				t.Fatalf("prune at %s = %d, %v, want %d", step.at, n, err, step.want)
			}
		}
		want(t, s, "t1", "p3", "subscriber", never)
	})
	t.Run("a thousand players at once", func(t *testing.T) {
		s := fresh(t)
		ids := make([]string, 1000)
		for i := range ids {
			ids[i] = fmt.Sprintf("player %d ~'\"\\{},", i)
		}
		set(t, s, "t1", "new", never, ids...)
		want(t, s, "t1", ids[0], "new", never)
		want(t, s, "t1", ids[999], "new", never)
	})
	t.Run("changes that overlap do not fail", func(t *testing.T) {
		s := fresh(t)
		ids := make([]string, 200)
		for i := range ids {
			ids[i] = fmt.Sprintf("p%d", i)
		}
		var wg sync.WaitGroup
		for w := range 8 {
			wg.Go(func() {
				mine := append([]string(nil), ids...)
				for i := range 10 {
					rand.Shuffle(len(mine), func(a, b int) { mine[a], mine[b] = mine[b], mine[a] })
					group := []string{"new", "subscriber", ""}[(w+i)%3]
					until := never
					if group == "new" {
						until = start // has ended, so Prune wants it too
					}
					if err := s.Set(ctx, "t1", group, until, mine); err != nil {
						t.Error(err)
					}
					if _, err := s.Prune(ctx, start); err != nil {
						t.Error(err)
					}
				}
			})
		}
		wg.Wait()
		set(t, s, "t1", "new", never, ids...)
		want(t, s, "t1", "p7", "new", never)
	})
}
