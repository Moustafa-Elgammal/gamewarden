// Package turns limits how many callers do something costly at the same time. The others wait.
package turns

import (
	"context"
	"sync"
)

// Turns has a fixed number of places. Everybody who waits gets one in the order they came.
type Turns chan struct{}

// New returns Turns with n places, and with one when n is smaller.
func New(n int) Turns { return make(Turns, max(1, n)) }

// Wait returns when the caller has a place, or with ctx's error. The caller must call leave once.
func (t Turns) Wait(ctx context.Context) (leave func(), err error) {
	select {
	case t <- struct{}{}:
		return func() { <-t }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Named has its own places for each name. It never forgets a name, so use it with names from a small set.
type Named struct {
	n  int
	mu sync.Mutex
	of map[string]Turns
}

// NewNamed returns Named with n places for each name.
func NewNamed(n int) *Named { return &Named{n: n, of: map[string]Turns{}} }

// Wait is Turns.Wait among the callers with the same name.
func (n *Named) Wait(ctx context.Context, name string) (leave func(), err error) {
	n.mu.Lock()
	t, ok := n.of[name]
	if !ok {
		t = New(n.n)
		n.of[name] = t
	}
	n.mu.Unlock()
	return t.Wait(ctx)
}
