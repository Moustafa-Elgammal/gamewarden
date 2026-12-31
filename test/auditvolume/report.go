package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
)

type tableSize struct{ heap, indexes int64 }

type step struct {
	name             string
	rows             int64
	del, vac         time.Duration
	delLoad, vacLoad latency
}

type feed struct {
	name string
	q    audit.Query
	took time.Duration
}

type preview struct {
	days          int
	window, took  time.Duration
	calls, inTime int64 // inTime within the gateway's limit
	timedOut      bool
}

type report struct {
	cfg              config
	version, buffers string
	seed             time.Duration
	before, after    tableSize
	quiet            latency
	feeds            []feed
	previews         []preview
	steps            []step
	inserted, lost   int
}

func gib(n int64) string { return fmt.Sprintf("%.2f GiB", float64(n)/(1<<30)) }

func dur(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%.1f ms", float64(d)/float64(time.Millisecond))
	}
	return fmt.Sprintf("%.1f s", d.Seconds())
}

func (l latency) String() string {
	if l.n == 0 {
		return "no inserts"
	}
	return fmt.Sprintf("%s, %s, %s, %d of %d lost", dur(l.p50), dur(l.p99), dur(l.max), l.lost, l.n)
}

// lostByGateway counts the inserts lost while the gateway's own prune and the vacuum after it ran.
func (r report) lostByGateway() (n int) {
	for _, s := range r.steps {
		if s.name != comparison {
			n += s.delLoad.lost + s.vacLoad.lost
		}
	}
	return n
}

func (r report) markdown() string {
	var b strings.Builder
	p := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	p("## Audit prune at volume\n")
	p("%d hours at %d calls per second from %d players: %d rows. Postgres %s, shared_buffers %s. Seeded in %s.",
		r.cfg.hours, r.cfg.rate, r.cfg.players, int64(r.cfg.hours+r.cfg.prunes)*int64(r.cfg.rate)*3600,
		r.version, r.buffers, r.seed.Round(time.Second))
	p("%d inserts per second ran throughout: %d written, %d lost.\n", r.cfg.loadRate, r.inserted, r.lost)
	p("| Size | Heap | Indexes |\n|---|---|---|")
	p("| Before | %s | %s |", gib(r.before.heap), gib(r.before.indexes))
	p("| After | %s | %s |\n", gib(r.after.heap), gib(r.after.indexes))
	p("Insert latency is p50, p99, max. An insert that takes 2 seconds is given up, as in the gateway. With nothing else running it was %s.\n", r.quiet)
	p("| Prune | Rows | `DELETE` | Inserts meanwhile | Vacuum | Inserts meanwhile |\n|---|---|---|---|---|---|")
	for _, s := range r.steps {
		p("| %s | %d | %s | %s | %s | %s |", s.name, s.rows, dur(s.del), s.delLoad, dur(s.vac), s.vacLoad)
	}
	p("\n| Activity feed query | Slowest of 3 |\n|---|---|")
	for _, f := range r.feeds {
		p("| %s | %s |", f.name, dur(f.took))
	}
	p("\n| Limit preview, days | Hours in the table | Calls read | Time | Calls read in the gateway's %s |\n|---|---|---|---|---|", previewLimit)
	for _, v := range r.previews {
		took := dur(v.took)
		if v.timedOut {
			took = "stopped after " + took
		}
		p("| %d | %.1f | %d | %s | %d |", v.days, v.window.Hours(), v.calls, took, v.inTime)
	}
	return b.String()
}
