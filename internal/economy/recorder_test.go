package economy

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

const day = "2027-01-01"

var errDown = errors.New("down")

func row(tool string, total int64) Row {
	return Row{Key{"t", tool, "coins", "in", day}, Totals{Calls: 1, Total: total}}
}

// flaky is a Memory that fails as told: before the write, or after it, when nobody hears the answer.
type flaky struct {
	*Memory
	fail func() (before, after error)
}

func (f *flaky) AddOnce(ctx context.Context, w string, seq int64, rows []Row) error {
	before, after := f.fail()
	if before != nil {
		return before
	}
	return errors.Join(f.Memory.AddOnce(ctx, w, seq, rows), after)
}

func stored(t *testing.T, m *Memory) []Row {
	t.Helper()
	rows, err := m.Days(context.Background(), "t", "2000-01-01", "2100-01-01")
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestWritesEveryFiveSecondsAndOnClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewMemory()
		r := NewRecorder(m, RecorderConfig{})
		r.Record(row("sell", 3))
		r.Record(row("sell", 4))
		time.Sleep(4900 * time.Millisecond)
		synctest.Wait()
		if got := stored(t, m); len(got) != 0 {
			t.Errorf("before 5 seconds: %v", got)
		}
		time.Sleep(200 * time.Millisecond)
		synctest.Wait()
		if got := stored(t, m); len(got) != 1 || got[0].Totals != (Totals{Calls: 2, Total: 7}) {
			t.Errorf("after 5 seconds: %v", got)
		}
		r.Record(row("sell", 1))
		for range 2 {
			if err := r.Close(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		if got := stored(t, m); got[0].Totals != (Totals{Calls: 3, Total: 8}) {
			t.Errorf("after Close: %v", got)
		}
	})
}

// A write can fail before or after the store has it. Whatever happens, each call is there once.
func TestNothingIsLostOrCountedTwice(t *testing.T) {
	m := NewMemory()
	var mu sync.Mutex
	rnd := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // chance for a test, not a secret
	dropped := atomic.Int64{}
	r := NewRecorder(&flaky{m, func() (error, error) {
		mu.Lock()
		defer mu.Unlock()
		switch rnd.IntN(3) {
		case 0:
			return errDown, nil
		case 1:
			return nil, errDown
		}
		return nil, nil
	}}, RecorderConfig{Interval: time.Millisecond, OnDrop: func(n int64) { dropped.Add(n) }})
	const callers, each = 8, 500
	var wg sync.WaitGroup
	for range callers {
		wg.Go(func() {
			for i := range each {
				r.Record(row(fmt.Sprint("tool_", i%7), int64(i)))
				if i%50 == 0 {
					time.Sleep(time.Millisecond)
				}
			}
		})
	}
	wg.Wait()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := r.Close(ctx); err != nil {
		t.Fatal(err)
	}
	var got Totals
	for _, s := range stored(t, m) {
		got = got.Plus(s.Totals)
	}
	if want := (Totals{Calls: callers * each, Total: callers * each * (each - 1) / 2}); got != want || dropped.Load() != 0 {
		t.Errorf("got %+v, want %+v, %d dropped", got, want, dropped.Load())
	}
}

type hangs struct{}

func (hangs) AddOnce(ctx context.Context, _ string, _ int64, _ []Row) error {
	<-ctx.Done()
	return ctx.Err()
}

// A store that hangs holds up no call. What does not fit is dropped and counted, and so is what is left when
// the gateway has to stop.
func TestAStoreThatHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var dropped int64
		var said []string
		r := NewRecorder(hangs{}, RecorderConfig{MaxRows: 2, OnDrop: func(n int64) { dropped += n }, OnError: func(err error) { said = append(said, err.Error()) }})
		r.Record(row("a", 1))
		time.Sleep(6 * time.Second) // the write of a runs
		start := time.Now()
		for _, tool := range []string{"b", "c", "d", "b", "e"} { // d and e do not fit
			r.Record(row(tool, 1))
		}
		if time.Since(start) != 0 {
			t.Error("Record waited")
		}
		if dropped != 2 {
			t.Errorf("%d dropped, want 2", dropped)
		}
		time.Sleep(10 * time.Second)
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		start = time.Now()
		if err := r.Close(ctx); err == nil || time.Since(start) != 3*time.Second {
			t.Errorf("Close = %v after %s", err, time.Since(start))
		}
		if dropped != 6 { // and a, b, c, b
			t.Errorf("%d dropped, want 6", dropped)
		}
		r.Record(row("a", 1))
		if dropped != 7 {
			t.Error("a call after Close must be counted as dropped")
		}
		if all := strings.Join(said, "\n"); !strings.Contains(all, "2 calls are not in the daily totals") || !strings.Contains(all, "not written yet") {
			t.Errorf("log: %s", all)
		}
	})
}

// Rows that the store will never take must not hold up those after them.
func TestRefusedRowsAreDropped(t *testing.T) {
	m := NewMemory()
	refuse := true
	var dropped int64
	r := newRecorder(&flaky{m, func() (error, error) {
		if refuse {
			return fmt.Errorf("no: %w", ErrRejected), nil
		}
		return nil, nil
	}}, RecorderConfig{OnDrop: func(n int64) { dropped += n }})
	r.Record(row("a", 1))
	if err := r.flush(t.Context()); err != nil || dropped != 1 {
		t.Fatalf("%v, %d dropped", err, dropped)
	}
	refuse = false
	bad := row("b", 1)
	bad.Unit = "\x00"
	r.Record(bad) // never gets as far as the store
	r.Record(row("c", 1))
	if err := r.flush(t.Context()); err != nil || dropped != 2 {
		t.Fatalf("%v, %d dropped", err, dropped)
	}
	if got := stored(t, m); !slices.Equal(got, []Row{row("c", 1)}) {
		t.Errorf("stored %v", got)
	}
}
