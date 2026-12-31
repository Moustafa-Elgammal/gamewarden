package main

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSummarize(t *testing.T) {
	hundred := make([]time.Duration, 100)
	for i := range hundred {
		hundred[i] = time.Duration(100-i) * time.Millisecond
	}
	for _, tc := range []struct {
		name string
		in   []time.Duration
		want latency
	}{
		{"empty", nil, latency{}},
		{"one", []time.Duration{time.Second}, latency{1, 0, time.Second, time.Second, time.Second}},
		{"unsorted", hundred, latency{100, 0, 51 * time.Millisecond, 100 * time.Millisecond, 100 * time.Millisecond}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := summarize(tc.in); got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestValidate(t *testing.T) {
	ok := config{url: "x", hours: 2, rate: 1, loadRate: 1, players: 1, prunes: 1, quiet: time.Second}
	for _, tc := range []struct {
		name string
		edit func(*config)
		ok   bool
	}{
		{"valid", func(*config) {}, true},
		{"no url", func(c *config) { c.url = "" }, false},
		{"short window", func(c *config) { c.hours = 1 }, false},
		{"no prunes", func(c *config) { c.prunes = 0 }, false},
		{"backlog too big", func(c *config) { c.backlog = 0.5 }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := ok
			tc.edit(&c)
			if err := c.validate(); (err == nil) != tc.ok {
				t.Fatalf("err = %v, want ok = %v", err, tc.ok)
			}
		})
	}
}

// TestRun drives the whole measurement on a tiny table in its own schema.
func TestRun(t *testing.T) {
	raw := os.Getenv("GAMEWARDEN_TEST_POSTGRES_URL")
	if raw == "" {
		t.Skip("GAMEWARDEN_TEST_POSTGRES_URL not set")
	}
	ctx := context.Background()
	db, err := pool(ctx, raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	const schema = "auditvolume_test"
	if _, err := db.Exec(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE; CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE") })
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()

	c := config{url: u.String(), hours: 5, rate: 1, loadRate: 50, players: 10, prunes: 2, backlog: 0.2,
		quiet: 200 * time.Millisecond, maintenance: "64MB"}
	r, err := run(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.steps) != 4 {
		t.Fatalf("steps = %d, want 2 hourly and 2 backlogs", len(r.steps))
	}
	for _, s := range r.steps {
		if s.rows != 3600 {
			t.Errorf("%s deleted %d rows, want one hour (3600)", s.name, s.rows)
		}
	}
	if r.lost != 0 || r.inserted == 0 {
		t.Errorf("inserted %d, lost %d", r.inserted, r.lost)
	}
	// The indexes the gateway uses must all be back after the bulk load.
	var n int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM pg_indexes WHERE schemaname = $1`, schema).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 4 {
		t.Errorf("indexes = %d, want 4", n)
	}
	if md := r.markdown(); !strings.Contains(md, "| Backlog | 3600 |") || !strings.Contains(md, comparison+" | 3600 |") {
		t.Errorf("report misses a backlog row:\n%s", md)
	}
	// 7 days hold the whole table: 7 hours of 3600 calls, and the load that ran meanwhile.
	if len(r.previews) != 2 || r.previews[1].calls < 7*3600 || r.previews[0].calls > r.previews[1].calls || r.previews[1].inTime != r.previews[1].calls {
		t.Errorf("previews %+v", r.previews)
	}
	if md := r.markdown(); !strings.Contains(md, "| Limit preview, days |") || !strings.Contains(md, "| 7 | ") {
		t.Errorf("report misses the limit preview:\n%s", md)
	}
	if _, err := run(ctx, c); err == nil {
		t.Error("a database that already has audit_events must be refused")
	}
}

// Only the inserts lost during the gateway's own prunes fail the run.
func TestLostByGateway(t *testing.T) {
	r := report{steps: []step{{name: "Backlog", delLoad: latency{lost: 1}, vacLoad: latency{lost: 2}}, {name: comparison, delLoad: latency{lost: 50}}}}
	if n := r.lostByGateway(); n != 3 {
		t.Fatalf("lost %d, want 3", n)
	}
}
