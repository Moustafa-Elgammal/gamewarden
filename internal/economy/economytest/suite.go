// Package economytest is the behavior contract every economy.Store must pass, and its economy.Writer side.
package economytest

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"sync"
	"testing"

	"github.com/Moustafa-Elgammal/gamewarden/internal/economy"
)

// Store is what the gateway needs.
type Store interface {
	economy.Store
	economy.Writer
}

// Factory builds a fresh, empty store.
type Factory func(t *testing.T) Store

// Row builds a row of tenant t.
func Row(day, tool, unit, flow string, calls, total, unknown, unmeasured int64) economy.Row {
	return economy.Row{Key: economy.Key{Tenant: "t", Tool: tool, Unit: unit, Flow: flow, Day: day},
		Totals: economy.Totals{Calls: calls, Total: total, UnknownCalls: unknown, Unmeasured: unmeasured}}
}

func want(t *testing.T, s economy.Store, from, to string, rows ...economy.Row) {
	t.Helper()
	got, err := s.Days(t.Context(), "t", from, to)
	if err != nil || !slices.Equal(got, rows) {
		t.Errorf("%s to %s:\n got %v, %v\nwant %v", from, to, got, err, rows)
	}
}

// Run runs the contract.
func Run(t *testing.T, mk Factory) {
	const d1, d2, d3 = "2026-12-31", "2027-01-01", "2027-01-02"
	add := func(t *testing.T, s economy.Store, rows ...economy.Row) {
		t.Helper()
		if err := s.Add(t.Context(), rows); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("adds up each key on its own", func(t *testing.T) {
		s := mk(t)
		other := Row(d1, "sell", "coins", "in", 9, 9, 9, 9)
		other.Tenant = "other"
		add(t, s, Row(d1, "sell", "coins", "in", 1, 10, 0, 0), other)
		add(t, s, Row(d1, "sell", "coins", "in", 2, 5, 3, 1), Row(d1, "sell", "coins", "in", 1, 1, 1, 1)) // twice in one batch
		add(t, s, Row(d1, "sell", "coins", "out", 1, 2, 0, 0), Row(d1, "sell", "wood", "in", 1, 3, 0, 0), Row(d2, "sell", "coins", "in", 1, 4, 0, 0))
		add(t, s)
		want(t, s, d1, d1, Row(d1, "sell", "coins", "in", 4, 16, 4, 2), Row(d1, "sell", "coins", "out", 1, 2, 0, 0), Row(d1, "sell", "wood", "in", 1, 3, 0, 0))
	})

	t.Run("days are included, by day and then by the bytes of the tool", func(t *testing.T) {
		s := mk(t)
		b, a, c := Row(d2, "b", "x", "in", 1, 1, 0, 0), Row(d3, "a", "x", "in", 1, 1, 0, 0), Row(d2, "a_c", "x", "in", 1, 1, 0, 0)
		ab, upper := Row(d2, "ab", "x", "in", 1, 1, 0, 0), Row(d2, "b", "X", "in", 1, 1, 0, 0)
		old := Row(d1, "z", "x", "in", 1, 1, 0, 0)
		add(t, s, a, b, c, ab, upper, old)
		want(t, s, d1, d3, old, c, ab, upper, b, a)
		want(t, s, d2, d2, c, ab, upper, b)
		want(t, s, d3, d1)
		want(t, s, "2020-01-01", "2020-12-31")
	})

	t.Run("sums stop at the largest number", func(t *testing.T) {
		s := mk(t)
		const most = math.MaxInt64
		add(t, s, Row(d1, "a", "x", "in", most, most-1, most, most))
		add(t, s, Row(d1, "a", "x", "in", 1, 1, most, 0))
		want(t, s, d1, d1, Row(d1, "a", "x", "in", most, most, most, most))
		add(t, s, Row(d1, "a", "x", "in", 1, most, 1, 1), Row(d1, "a", "x", "in", 1, most, 1, 1))
		want(t, s, d1, d1, Row(d1, "a", "x", "in", most, most, most, most))
	})

	t.Run("all rows or none", func(t *testing.T) {
		s := mk(t)
		for name, bad := range map[string]economy.Row{
			"negative": Row(d1, "a", "x", "in", 1, -1, 0, 0), "no day": Row("", "a", "x", "in", 1, 1, 0, 0),
			"no such day": Row("2027-02-30", "a", "x", "in", 1, 1, 0, 0), "flow": Row(d1, "a", "x", "up", 1, 1, 0, 0),
			"no unit": Row(d1, "a", "", "in", 1, 1, 0, 0), "NUL": Row(d1, "a", "x\x00", "in", 1, 1, 0, 0), "not text": Row(d1, "a", "\xff", "in", 1, 1, 0, 0),
		} {
			rows := []economy.Row{Row(d1, "good", "x", "in", 1, 1, 0, 0), bad}
			if err := s.Add(t.Context(), rows); !errors.Is(err, economy.ErrRejected) {
				t.Errorf("%s: Add = %v", name, err)
			}
			if err := s.AddOnce(t.Context(), "w", 1, rows); !errors.Is(err, economy.ErrRejected) {
				t.Errorf("%s: AddOnce = %v", name, err)
			}
		}
		want(t, s, d1, d1)
		good := Row(d1, "good", "x", "in", 1, 1, 0, 0)
		if err := s.AddOnce(t.Context(), "w", 1, []economy.Row{good}); err != nil { // the refused batch did not use up the number
			t.Fatal(err)
		}
		want(t, s, d1, d1, good)
	})

	t.Run("prune", func(t *testing.T) {
		s := mk(t)
		add(t, s, Row(d1, "a", "x", "in", 1, 1, 0, 0), Row(d1, "b", "x", "in", 1, 1, 0, 0), Row(d2, "a", "x", "in", 1, 1, 0, 0))
		for _, n := range []int64{2, 0} {
			if got, err := s.Prune(t.Context(), d2); err != nil || got != n {
				t.Errorf("Prune = %d, %v, want %d", got, err, n)
			}
		}
		want(t, s, d1, d3, Row(d2, "a", "x", "in", 1, 1, 0, 0))
	})

	t.Run("a day that is none is an error", func(t *testing.T) {
		s := mk(t)
		for _, d := range []string{"", "2027-1-1", "yesterday", "-infinity"} {
			_, err1 := s.Days(t.Context(), "t", d, d1)
			_, err2 := s.Days(t.Context(), "t", d1, d)
			_, err3 := s.Prune(t.Context(), d)
			if err1 == nil || err2 == nil || err3 == nil {
				t.Errorf("%q: %v, %v, %v", d, err1, err2, err3)
			}
		}
	})

	t.Run("a context that ended adds nothing", func(t *testing.T) {
		s := mk(t)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if s.Add(ctx, []economy.Row{Row(d1, "a", "x", "in", 1, 1, 0, 0)}) == nil {
			t.Error("no error")
		}
		want(t, s, d1, d1)
	})

	t.Run("a batch counts once", func(t *testing.T) {
		s := mk(t)
		one := []economy.Row{Row(d1, "a", "x", "in", 1, 1, 0, 0)}
		for _, b := range []struct {
			writer string
			seq    int64
		}{{"w1", 1}, {"w1", 1}, {"w1", 2}, {"w1", 1}, {"w2", 1}, {"w1", 2}, {"w2", 1}, {"w1", 7}} { // 4 new ones
			if err := s.AddOnce(t.Context(), b.writer, b.seq, one); err != nil {
				t.Fatal(err)
			}
		}
		want(t, s, d1, d1, Row(d1, "a", "x", "in", 4, 4, 0, 0))
	})

	// Every writer sends each batch several times at the same moment, with rows in any order.
	t.Run("many writers at once", func(t *testing.T) {
		s := mk(t)
		const writers, batches, tries, tools = 6, 8, 3, 5
		var wg sync.WaitGroup
		for w := range writers {
			wg.Go(func() {
				for seq := range batches {
					var again sync.WaitGroup
					for range tries {
						again.Go(func() {
							var rows []economy.Row
							for _, i := range rand.Perm(tools) { //nolint:gosec // chance for a test, not a secret
								rows = append(rows, Row(d1, fmt.Sprintf("tool_%d", i), "x", "in", 1, int64(i), 2, 0))
							}
							if err := s.AddOnce(t.Context(), fmt.Sprint("w", w), int64(seq+1), rows); err != nil {
								t.Error(err)
							}
						})
					}
					again.Wait()
				}
			})
		}
		wg.Wait()
		var all []economy.Row
		for i := range int64(tools) {
			all = append(all, Row(d1, fmt.Sprintf("tool_%d", i), "x", "in", writers*batches, writers*batches*i, 2*writers*batches, 0))
		}
		want(t, s, d1, d1, all...)
	})
}
