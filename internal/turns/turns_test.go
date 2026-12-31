package turns

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTurns(t *testing.T) {
	for _, tc := range []struct{ places, most int }{{0, 1}, {1, 1}, {3, 3}} {
		all := New(tc.places)
		var inside, most atomic.Int64
		var wg sync.WaitGroup
		for range 20 {
			wg.Go(func() {
				leave, err := all.Wait(t.Context())
				if err != nil {
					t.Error(err)
					return
				}
				defer leave()
				n := inside.Add(1)
				for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
				}
				time.Sleep(time.Millisecond)
				inside.Add(-1)
			})
		}
		wg.Wait()
		if got := most.Load(); got != int64(tc.most) {
			t.Errorf("%d places: %d at once, want %d", tc.places, got, tc.most)
		}
	}
}

func TestWaitEndsWithItsContext(t *testing.T) {
	one := New(1)
	leave, err := one.Wait(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if _, err := one.Wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
	leave()
	if _, err := one.Wait(t.Context()); err != nil {
		t.Fatalf("the place is free again: %v", err)
	}
}

func TestNamesDoNotWaitForEachOther(t *testing.T) {
	all := NewNamed(2)
	short := func() context.Context {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
		t.Cleanup(cancel)
		return ctx
	}
	var leave []func()
	for _, name := range []string{"a", "a", "b", "b"} {
		l, err := all.Wait(short(), name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		leave = append(leave, l)
	}
	if _, err := all.Wait(short(), "a"); err == nil {
		t.Fatal("a third place for a")
	}
	leave[0]()
	if _, err := all.Wait(short(), "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := all.Wait(short(), "b"); err == nil {
		t.Fatal("b took the place of a")
	}
}
