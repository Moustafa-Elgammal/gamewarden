package audit

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// slowStore answers when it is let go, and counts the queries that run.
type slowStore struct {
	Ring
	running, most atomic.Int64
	goOn          chan struct{}
}

func (s *slowStore) wait(ctx context.Context) error {
	n := s.running.Add(1)
	defer s.running.Add(-1)
	for m := s.most.Load(); n > m && !s.most.CompareAndSwap(m, n); m = s.most.Load() {
	}
	select {
	case <-s.goOn:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *slowStore) Query(ctx context.Context, _ Query) ([]Stored, error) {
	return []Stored{{ID: 7}}, s.wait(ctx)
}

func (s *slowStore) ActivePlayers(ctx context.Context, _ string, _ time.Time, limit int) ([]PlayerActivity, error) {
	return make([]PlayerActivity, limit), s.wait(ctx)
}

func (s *slowStore) Usage(ctx context.Context, tenant string, _ time.Time) ([]ToolUsage, error) {
	return []ToolUsage{{Tool: tenant}}, s.wait(ctx)
}

func (s *slowStore) Calls(ctx context.Context, tenant string, _ []string, _, _ time.Time, each func(Call) bool) error {
	each(Call{Player: tenant})
	return s.wait(ctx)
}

func (s *slowStore) AgentPlayers(ctx context.Context, _, after string, _, _ time.Time, _ int) ([]AgentPlayer, error) {
	return []AgentPlayer{{Player: after}}, s.wait(ctx)
}

func (s *slowStore) Oldest(ctx context.Context, _ string) (time.Time, error) {
	return time.Unix(7, 0), s.wait(ctx)
}

func TestThrottledRunsAFewAtATime(t *testing.T) {
	s := &slowStore{goOn: make(chan struct{})}
	st := Throttled(s, 2, time.Minute)
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			var err error
			switch i % 6 {
			case 0:
				var got []Stored
				if got, err = st.Query(t.Context(), Query{}); len(got) != 1 || got[0].ID != 7 {
					t.Errorf("query: %v", got)
				}
			case 1:
				var got []PlayerActivity
				if got, err = st.ActivePlayers(t.Context(), "t", time.Time{}, 3); len(got) != 3 {
					t.Errorf("players: %v", got)
				}
			case 2:
				var got Call
				if err = st.Calls(t.Context(), "t", nil, time.Time{}, time.Time{}, func(c Call) bool { got = c; return true }); got.Player != "t" {
					t.Errorf("calls: %v", got)
				}
			case 3:
				var got []AgentPlayer
				if got, err = st.AgentPlayers(t.Context(), "t", "p", time.Time{}, time.Time{}, 3); len(got) != 1 || got[0].Player != "p" {
					t.Errorf("agent players: %v", got)
				}
			case 4:
				var got time.Time
				if got, err = st.Oldest(t.Context(), "t"); got.Unix() != 7 {
					t.Errorf("oldest: %v", got)
				}
			default:
				var got []ToolUsage
				if got, err = st.Usage(t.Context(), "t", time.Time{}); len(got) != 1 || got[0].Tool != "t" {
					t.Errorf("usage: %v", got)
				}
			}
			if err != nil {
				t.Error(err)
			}
		})
	}
	for s.running.Load() < 2 {
		time.Sleep(time.Millisecond)
	}
	st.Record(t.Context(), Event{Tool: "x"}) // a player's call does not wait
	if len(s.events) != 1 {
		t.Error("not recorded")
	}
	close(s.goOn)
	wg.Wait()
	if s.most.Load() != 2 {
		t.Errorf("%d at once", s.most.Load())
	}
}

func TestThrottledGivesUp(t *testing.T) {
	st := Throttled(&slowStore{goOn: make(chan struct{})}, 1, 20*time.Millisecond)
	var wg sync.WaitGroup
	for range 3 { // one runs too long, the others wait too long
		wg.Go(func() {
			if _, err := st.Usage(t.Context(), "t", time.Time{}); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("got %v", err)
			}
		})
	}
	wg.Wait()
}
