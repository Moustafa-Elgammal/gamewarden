package main

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
)

type sample struct {
	at   time.Time // when the insert was due
	took time.Duration
}

// load records audit events at a steady rate, the way calls do, and keeps every latency.
type load struct {
	cancel context.CancelFunc
	done   chan struct{}

	mu      sync.Mutex
	samples []sample
	lost    int
}

type recorder interface {
	Record(context.Context, audit.Event)
}

func newLoad() *load { return &load{done: make(chan struct{})} }

func (l *load) start(ctx context.Context, store recorder, c config) {
	ctx, l.cancel = context.WithCancel(ctx)
	go func() {
		defer close(l.done)
		var wg sync.WaitGroup
		defer wg.Wait()
		t := time.NewTicker(time.Second / time.Duration(c.loadRate))
		defer t.Stop()
		for i := 0; ; i++ {
			select {
			case <-ctx.Done():
				return
			case due := <-t.C:
				wg.Go(func() {
					store.Record(ctx, audit.Event{
						Tenant: tenant, Player: fmt.Sprintf("player-%d", i%c.players), Tool: "get_city_state",
						Tier: "read", Outcome: "ok", ArgsSHA: fmt.Sprintf("%064x", i), Time: due,
					})
					l.mu.Lock()
					defer l.mu.Unlock()
					l.samples = append(l.samples, sample{due, time.Since(due)})
				})
			}
		}
	}()
}

// fail is the store's OnError: the event was not written.
func (l *load) fail(error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lost++
}

func (l *load) stop() {
	l.cancel()
	<-l.done
}

func (l *load) count() (inserted, lost int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.samples) - l.lost, l.lost
}

// window summarizes the inserts that were due in [from, to].
func (l *load) window(from, to time.Time) latency {
	l.mu.Lock()
	defer l.mu.Unlock()
	var d []time.Duration
	for _, s := range l.samples {
		if !s.at.Before(from) && !s.at.After(to) {
			d = append(d, s.took)
		}
	}
	return summarize(d)
}

type latency struct {
	n             int
	p50, p99, max time.Duration
}

func summarize(d []time.Duration) latency {
	if len(d) == 0 {
		return latency{}
	}
	slices.Sort(d)
	at := func(q float64) time.Duration { return d[min(len(d)-1, int(q*float64(len(d))))] }
	return latency{n: len(d), p50: at(0.50), p99: at(0.99), max: d[len(d)-1]}
}
