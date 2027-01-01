package groups_test

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/groups"
	"github.com/Moustafa-Elgammal/gamewarden/internal/groups/groupstest"
)

func TestMemoryContract(t *testing.T) {
	groupstest.Run(t, func(_ *testing.T, now func() time.Time) groups.Store { return groups.NewMemory(now) })
}

// spy counts reads, and can fail or wait.
type spy struct {
	groups.Store
	reads atomic.Int64
	err   error
	in    func() // runs after the store was read, before the answer
}

func (s *spy) Get(ctx context.Context, tenant, player string) (groups.Member, error) {
	s.reads.Add(1)
	if s.err != nil {
		return groups.Member{}, s.err
	}
	m, err := s.Store.Get(ctx, tenant, player)
	if s.in != nil {
		s.in()
	}
	return m, err
}

var (
	ctx   = context.Background()
	start = time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
)

func rig(size int) (*spy, *groups.Cache, *time.Time) {
	now := start
	clock := func() time.Time { return now }
	s := &spy{Store: groups.NewMemory(clock)}
	return s, groups.NewCache(s, size, clock), &now
}

func TestCache(t *testing.T) {
	type step struct {
		after time.Duration // since the start
		set   string        // "-" changes nothing, otherwise the new group without an end
		fail  bool
		want  string // "error" for an error
		reads int64  // so far
	}
	tests := []struct {
		name  string
		group string
		until time.Duration
		steps []step
	}{
		{"an answer is good for 15 seconds", "new", 0, []step{
			{0, "-", false, "new", 1}, {0, "subscriber", false, "new", 1}, {15*time.Second - 1, "-", false, "new", 1}, {15 * time.Second, "-", false, "subscriber", 2}}},
		{"so is none", "", 0, []step{
			{0, "-", false, "", 1}, {14 * time.Second, "new", false, "", 1}, {15 * time.Second, "-", false, "new", 2}}},
		{"until is exact", "subscriber", 5 * time.Second, []step{
			{0, "-", false, "subscriber", 1}, {5*time.Second - 1, "-", false, "subscriber", 1}, {5 * time.Second, "-", false, "", 1}}},
		{"a failure is not remembered", "new", 0, []step{
			{0, "-", true, "error", 1}, {0, "-", true, "error", 2}, {0, "-", false, "new", 3}}},
		{"an old answer does not stand in for a failure", "new", 0, []step{
			{0, "-", false, "new", 1}, {14 * time.Second, "-", true, "new", 1}, {15 * time.Second, "-", true, "error", 2}}},
		{"a clock that is set back", "new", 0, []step{
			{0, "-", false, "new", 1}, {-time.Hour, "subscriber", false, "subscriber", 2}, {-time.Hour, "-", false, "subscriber", 2}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, c, now := rig(10)
			var until time.Time
			if tt.until > 0 {
				until = start.Add(tt.until)
			}
			_ = s.Set(ctx, "t", tt.group, until, []string{"p"})
			for i, st := range tt.steps {
				*now = start.Add(st.after)
				if st.set != "-" {
					_ = s.Set(ctx, "t", st.set, time.Time{}, []string{"p"})
				}
				s.err = nil
				if st.fail {
					s.err = errors.New("down")
				}
				got, err := c.Group(ctx, "t", "p")
				if err != nil {
					got = "error"
				}
				if got != st.want || s.reads.Load() != st.reads {
					t.Fatalf("step %d: %q after %d reads, want %q after %d", i, got, s.reads.Load(), st.want, st.reads)
				}
			}
		})
	}
}

// The 15 seconds begin before the store is asked, and a membership can end while it answers.
func TestCacheWithASlowStore(t *testing.T) {
	s, c, now := rig(10)
	_ = s.Set(ctx, "t", "new", start.Add(10*time.Second), []string{"p"})
	s.in = func() { *now = now.Add(10 * time.Second) }
	if g, err := c.Group(ctx, "t", "p"); g != "" || err != nil {
		t.Fatalf("%q, %v: it ended while the store answered", g, err)
	}
	s.in = nil
	*now = start.Add(15 * time.Second)
	_, _ = c.Group(ctx, "t", "p")
	if s.reads.Load() != 2 {
		t.Fatalf("%d reads, want 2", s.reads.Load())
	}
}

func TestCacheHasAFixedSize(t *testing.T) {
	s, c, now := rig(3)
	ask := func(player string, wantReads int64) {
		t.Helper()
		if _, err := c.Group(ctx, "t", player); err != nil {
			t.Fatal(err)
		}
		if got := s.reads.Load(); got != wantReads {
			t.Fatalf("%d reads, want %d", got, wantReads)
		}
	}
	for i := range 4 { // the fourth takes the place of the first
		*now = start.Add(time.Duration(i) * time.Second)
		ask(strconv.Itoa(i), int64(i+1))
	}
	ask("1", 4)
	ask("3", 4)
	ask("0", 5)
	if n := c.Len(); n != 3 {
		t.Fatalf("%d entries, want 3", n)
	}
	*now = start.Add(time.Minute)
	ask("9", 6)
	if n := c.Len(); n != 1 {
		t.Fatalf("%d entries, want 1: old ones go", n)
	}
}

func TestCacheKeepsTenantsApart(t *testing.T) {
	s, c, _ := rig(10)
	_ = s.Set(ctx, "a", "new", time.Time{}, []string{"p"})
	for tenant, want := range map[string]string{"a": "new", "b": ""} {
		if g, _ := c.Group(ctx, tenant, "p"); g != want {
			t.Errorf("%s: %q, want %q", tenant, g, want)
		}
	}
}

func TestCacheInParallel(t *testing.T) {
	s := groups.NewMemory(nil)
	c := groups.NewCache(s, 20, nil)
	var wg sync.WaitGroup
	for w := range 8 {
		wg.Go(func() {
			for i := range 500 {
				p := fmt.Sprintf("p%d", (w+i)%50)
				_ = s.Set(ctx, "t", "new", time.Time{}, []string{p})
				if _, err := c.Group(ctx, "t", p); err != nil {
					t.Error(err)
				}
				if c.Len() > 20 {
					t.Error("too many entries")
				}
			}
		})
	}
	wg.Wait()
}
