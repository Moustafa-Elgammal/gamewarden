package audit

import (
	"context"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/turns"
)

// Throttled is s for staff: at most n of its queries run at a time, and each ends after limit, the wait
// for its turn included. A summary or a search reads every event of up to a day or more, over the same
// database connections that the calls of players need. Record and Prune are not held up.
func Throttled(s Store, n int, limit time.Duration) Store {
	return ThrottledIn(s, turns.New(n), limit)
}

// ThrottledIn is Throttled with turns that other queries of staff take as well.
func ThrottledIn(s Store, t turns.Turns, limit time.Duration) Store {
	return &throttled{Store: s, turns: t, limit: limit}
}

type throttled struct {
	Store
	turns turns.Turns
	limit time.Duration
}

func inTurn[T any](ctx context.Context, t *throttled, query func(context.Context) (T, error)) (out T, err error) {
	ctx, cancel := context.WithTimeout(ctx, t.limit)
	defer cancel()
	leave, err := t.turns.Wait(ctx)
	if err != nil {
		return out, err
	}
	defer leave()
	return query(ctx)
}

// Query implements Store.
func (t *throttled) Query(ctx context.Context, q Query) ([]Stored, error) {
	return inTurn(ctx, t, func(ctx context.Context) ([]Stored, error) { return t.Store.Query(ctx, q) })
}

// ActivePlayers implements Store.
func (t *throttled) ActivePlayers(ctx context.Context, tenant string, since time.Time, limit int) ([]PlayerActivity, error) {
	return inTurn(ctx, t, func(ctx context.Context) ([]PlayerActivity, error) {
		return t.Store.ActivePlayers(ctx, tenant, since, limit)
	})
}

// Usage implements Store.
func (t *throttled) Usage(ctx context.Context, tenant string, since time.Time) ([]ToolUsage, error) {
	return inTurn(ctx, t, func(ctx context.Context) ([]ToolUsage, error) { return t.Store.Usage(ctx, tenant, since) })
}

// Calls implements Store. It has its turn until each has seen the last call.
func (t *throttled) Calls(ctx context.Context, tenant string, tools []string, from, to time.Time, each func(Call) bool) error {
	_, err := inTurn(ctx, t, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, t.Store.Calls(ctx, tenant, tools, from, to, each)
	})
	return err
}

// AgentPlayers implements Store.
func (t *throttled) AgentPlayers(ctx context.Context, tenant, after string, from, to time.Time, limit int) ([]AgentPlayer, error) {
	return inTurn(ctx, t, func(ctx context.Context) ([]AgentPlayer, error) {
		return t.Store.AgentPlayers(ctx, tenant, after, from, to, limit)
	})
}

// Oldest implements Store.
func (t *throttled) Oldest(ctx context.Context, tenant string) (time.Time, error) {
	return inTurn(ctx, t, func(ctx context.Context) (time.Time, error) { return t.Store.Oldest(ctx, tenant) })
}
