// Command auditvolume measures the audit prune on a table several times larger than Postgres's
// memory. It bulk loads the rows a gateway would have written, then runs the gateway's own store
// code (pgstore Migrate, Record, Prune and Query) against them while inserts keep arriving:
//
//  1. hourly prunes, each followed by a vacuum with autovacuum's default throttling;
//  2. a backlog prune of 40% of the table, as after a long time without one or a shorter retention,
//     and the vacuum after it;
//  3. the same backlog with one DELETE, as the gateway did it before. It is the comparison: how
//     much longer inserts wait shows what the portions are worth on this machine.
//
// Before that it times the queries of the activity feed and of the limit preview.
//
// It fails when an insert is lost during 1 or 2.
//
// It needs an empty database and refuses one that already has an audit_events table. Run it with
// scripts/audit-volume.sh, which starts a throwaway Postgres.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/audit/pgstore"
	"github.com/Moustafa-Elgammal/gamewarden/internal/limitpreview"
)

const tenant = "volume"

// comparison is the step that deletes the way the gateway did before it pruned in portions.
const comparison = "Backlog, one `DELETE`"

type config struct {
	url         string
	hours       int // retention window
	rate        int // rows per second the window was written at
	loadRate    int // inserts per second while measuring
	players     int
	prunes      int
	backlog     float64       // share of the table the backlog prune deletes, 0 skips it
	quiet       time.Duration // load with no maintenance running, the baseline
	maintenance string        // maintenance_work_mem for building the indexes
}

func (c config) validate() error {
	switch {
	case c.url == "":
		return errors.New("set --url or AUDIT_VOLUME_POSTGRES_URL")
	case c.hours < 2 || c.rate < 1 || c.loadRate < 1 || c.players < 1 || c.prunes < 1 || c.quiet <= 0:
		return errors.New("--hours must be at least 2; --rate, --load-rate, --players, --prunes and --quiet must be positive")
	case c.backlog < 0 || c.backlog > 0.45:
		return errors.New("--backlog must be between 0 and 0.45, because two backlogs are deleted")
	}
	return nil
}

func main() {
	var c config
	var out string
	flag.StringVar(&c.url, "url", os.Getenv("AUDIT_VOLUME_POSTGRES_URL"), "Postgres URL of an empty, throwaway database")
	flag.IntVar(&c.hours, "hours", 72, "retention window to fill, in hours")
	flag.IntVar(&c.rate, "rate", 100, "calls per second the window was written at")
	flag.IntVar(&c.loadRate, "load-rate", 100, "inserts per second while measuring")
	flag.IntVar(&c.players, "players", 2000, "distinct players")
	flag.IntVar(&c.prunes, "prunes", 2, "hourly prunes to measure")
	flag.Float64Var(&c.backlog, "backlog", 0.4, "share of the table each of the two backlog prunes deletes (0 skips them)")
	flag.DurationVar(&c.quiet, "quiet", 30*time.Second, "how long to load with no maintenance running")
	flag.StringVar(&c.maintenance, "maintenance-work-mem", "256MB", "maintenance_work_mem while building the indexes")
	flag.StringVar(&out, "out", "", "also write the report to this file")
	flag.Parse()

	r, err := run(context.Background(), c)
	if err != nil {
		fmt.Fprintln(os.Stderr, "auditvolume:", err)
		os.Exit(1)
	}
	text := r.markdown()
	fmt.Print(text)
	if out != "" {
		if err := os.WriteFile(out, []byte(text), 0o644); err != nil { //nolint:gosec // the CI runner reads what the container wrote
			fmt.Fprintln(os.Stderr, "auditvolume:", err)
			os.Exit(1)
		}
	}
	if n := r.lostByGateway(); n > 0 {
		fmt.Fprintf(os.Stderr, "auditvolume: %d inserts were lost during the gateway's prunes\n", n)
		os.Exit(1)
	}
}

func logf(format string, a ...any) {
	fmt.Fprintf(os.Stderr, time.Now().UTC().Format("15:04:05")+" "+format+"\n", a...)
}

func pool(ctx context.Context, url string, params map[string]string) (*pgxpool.Pool, error) {
	pc, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	for k, v := range params {
		pc.ConnConfig.RuntimeParams[k] = v
	}
	return pgxpool.NewWithConfig(ctx, pc)
}

func run(ctx context.Context, c config) (report, error) {
	r := report{cfg: c}
	if err := c.validate(); err != nil {
		return r, err
	}
	// The window ends now. The rows the hourly prunes delete lie just before it.
	hours := c.hours + c.prunes
	start := time.Now().UTC().Truncate(time.Second).Add(-time.Duration(hours) * time.Hour)

	began := time.Now()
	if err := seed(ctx, c, start, hours); err != nil {
		return r, fmt.Errorf("seed: %w", err)
	}
	r.seed = time.Since(began)

	db, err := pool(ctx, c.url, nil)
	if err != nil {
		return r, err
	}
	defer db.Close()
	if err := db.QueryRow(ctx, `SELECT current_setting('server_version'), current_setting('shared_buffers')`).Scan(&r.version, &r.buffers); err != nil {
		return r, err
	}
	store := pgstore.New(db)
	if r.before, err = sizes(ctx, db); err != nil {
		return r, err
	}

	load := newLoad()
	load.start(ctx, func(onError func(error)) interface {
		Record(context.Context, audit.Event)
	} {
		w := pgstore.New(db)
		w.OnError = onError
		return w
	}, c)
	defer load.stop()

	logf("baseline: %s of inserts with nothing else running", c.quiet)
	from := time.Now()
	time.Sleep(c.quiet)
	r.quiet = load.window(from, time.Now())
	if r.feeds, err = feeds(ctx, store, c, start); err != nil {
		return r, err
	}
	if r.previews, err = previews(ctx, store, c, start); err != nil {
		return r, err
	}

	step := func(name string, hour int, del func(context.Context, time.Time) (int64, error)) error {
		s, err := prune(ctx, db, load, start.Add(time.Duration(hour)*time.Hour), name, del)
		r.steps = append(r.steps, s)
		return err
	}
	for i := 1; i <= c.prunes; i++ {
		if err := step(fmt.Sprintf("Hourly %d", i), i, store.Prune); err != nil {
			return r, err
		}
	}
	if c.backlog > 0 {
		n := max(1, int(float64(c.hours)*c.backlog))
		if err := step("Backlog", c.prunes+n, store.Prune); err != nil {
			return r, err
		}
		oneDelete := func(ctx context.Context, before time.Time) (int64, error) {
			tag, err := db.Exec(ctx, `DELETE FROM audit_events WHERE time < $1`, before)
			return tag.RowsAffected(), err
		}
		if err := step(comparison, c.prunes+2*n, oneDelete); err != nil {
			return r, err
		}
	}
	load.stop()
	r.inserted, r.lost = load.count()
	r.after, err = sizes(ctx, db)
	return r, err
}

// seed fills the table without indexes, which is many times faster, then builds them.
func seed(ctx context.Context, c config, start time.Time, hours int) error {
	db, err := pool(ctx, c.url, map[string]string{
		"synchronous_commit":               "off",
		"maintenance_work_mem":             c.maintenance,
		"max_parallel_maintenance_workers": "4",
	})
	if err != nil {
		return err
	}
	defer db.Close()
	var exists bool
	if err := db.QueryRow(ctx, `SELECT to_regclass('audit_events') IS NOT NULL`).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return errors.New("audit_events already exists: use an empty, throwaway database")
	}
	store := pgstore.New(db)
	if err := store.Migrate(ctx); err != nil {
		return err
	}
	// Autovacuum stays off for this table, so each vacuum below is timed on its own.
	if _, err := db.Exec(ctx, `ALTER TABLE audit_events SET (autovacuum_enabled = false);
		ALTER TABLE audit_events DROP CONSTRAINT audit_events_pkey`); err != nil {
		return err
	}
	rows, err := db.Query(ctx, `SELECT indexname FROM pg_indexes WHERE tablename = 'audit_events' AND schemaname = current_schema()`)
	if err != nil {
		return err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, n := range names {
		if _, err := db.Exec(ctx, "DROP INDEX "+pgx.Identifier{n}.Sanitize()); err != nil {
			return err
		}
	}

	perHour := c.rate * 3600
	logf("loading %d rows (%d hours of %d per second)", perHour*hours, hours, c.rate)
	for h := range hours {
		if _, err := db.Exec(ctx, `
			INSERT INTO audit_events (tenant, player, tool, tier, outcome, code, args_sha, time)
			SELECT $1, 'player-' || floor(random() * $2::int)::int, 'get_city_state', 'read', 'ok', '',
			       encode(sha256(int8send($3::bigint + g)), 'hex'),
			       $4::timestamptz + g * (interval '1 hour' / $5::int)
			FROM generate_series(0, $5::int - 1) g`,
			tenant, c.players, int64(h)*int64(perHour), start.Add(time.Duration(h)*time.Hour), perHour); err != nil {
			return err
		}
		if (h+1)%24 == 0 {
			logf("loaded %d of %d hours", h+1, hours)
		}
	}
	logf("building the primary key and the indexes")
	if _, err := db.Exec(ctx, `ALTER TABLE audit_events ADD PRIMARY KEY (id)`); err != nil {
		return err
	}
	if err := store.Migrate(ctx); err != nil {
		return err
	}
	logf("first vacuum")
	if _, err := db.Exec(ctx, `VACUUM (ANALYZE) audit_events`); err != nil {
		return err
	}
	_, err = db.Exec(ctx, `CHECKPOINT`)
	return err
}

// prune runs del, then a vacuum throttled like autovacuum, under load. It starts from a checkpoint,
// so the step before it leaves no writes behind.
func prune(ctx context.Context, db *pgxpool.Pool, load *load, before time.Time, name string, del func(context.Context, time.Time) (int64, error)) (step, error) {
	s := step{name: name}
	if _, err := db.Exec(ctx, `CHECKPOINT`); err != nil {
		return s, err
	}
	from := time.Now()
	n, err := del(ctx, before)
	if err != nil {
		return s, err
	}
	s.rows, s.del = n, time.Since(from)
	s.delLoad = load.window(from, time.Now())
	logf("%s: deleted %d rows in %s", name, n, s.del.Round(time.Millisecond))

	conn, err := db.Acquire(ctx)
	if err != nil {
		return s, err
	}
	defer conn.Release()
	// autovacuum_vacuum_cost_delay is 2ms by default; a manual VACUUM is not throttled at all.
	if _, err := conn.Exec(ctx, `SET vacuum_cost_delay = '2ms'`); err != nil {
		return s, err
	}
	defer func() { _, _ = conn.Exec(ctx, `RESET vacuum_cost_delay`) }()
	from = time.Now()
	if _, err := conn.Exec(ctx, `VACUUM audit_events`); err != nil {
		return s, err
	}
	s.vac = time.Since(from)
	s.vacLoad = load.window(from, time.Now())
	logf("%s: vacuum took %s", name, s.vac.Round(time.Millisecond))
	return s, nil
}

func sizes(ctx context.Context, db *pgxpool.Pool) (tableSize, error) {
	var t tableSize
	err := db.QueryRow(ctx, `SELECT pg_table_size('audit_events'), pg_indexes_size('audit_events')`).Scan(&t.heap, &t.indexes)
	return t, err
}

// feeds times the activity feed queries on the full table, each three times, keeping the slowest.
func feeds(ctx context.Context, store *pgstore.Store, c config, start time.Time) ([]feed, error) {
	mid := int64(c.rate) * 3600 * int64(c.hours) / 2
	out := []feed{
		{name: "Admin feed, newest 50", q: audit.Query{Tenant: tenant, Limit: 50}},
		{name: "Admin feed, 50 from the middle of the window", q: audit.Query{Tenant: tenant, Before: mid, Limit: 50}},
		{name: "One player, newest 50", q: audit.Query{Tenant: tenant, Player: "player-1", Limit: 50}},
		{name: "One outcome that never happens, last hour", q: audit.Query{Tenant: tenant, Outcome: "denied", Since: start.Add(time.Duration(c.hours+c.prunes-1) * time.Hour), Limit: 50}},
	}
	for i := range out {
		for range 3 {
			from := time.Now()
			// A slow feed is a result, not a failure, so it gets a deadline and is reported.
			qctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			_, err := store.Query(qctx, out[i].q)
			timedOut := qctx.Err() != nil
			cancel()
			if err != nil && !timedOut {
				return nil, err
			}
			out[i].took = max(out[i].took, time.Since(from))
			if timedOut {
				break
			}
		}
		logf("%s: %s", out[i].name, out[i].took.Round(time.Millisecond))
	}
	return out, nil
}

// previewLimit is how long the gateway lets one preview run (internal/adminapi).
const previewLimit = 15 * time.Second

// previews times the limit preview over 1 and 7 days, up to a deadline that is far above the gateway's.
// Every row in the table is a call of the tool asked for, which is the slowest case. The days are cut to
// what the table holds.
func previews(ctx context.Context, store *pgstore.Store, c config, start time.Time) ([]preview, error) {
	to := time.Now().UTC()
	out := []preview{{days: 1}, {days: 7}}
	for i := range out {
		p := &out[i]
		from := to.Truncate(24*time.Hour).AddDate(0, 0, 1-p.days)
		if from.Before(start) {
			from = start
		}
		p.window = to.Sub(from)
		replay := limitpreview.New([]limitpreview.Limit{{Tool: "get_city_state", PerDayCalls: 1000, CooldownSeconds: 10}}, 200_000)
		began := time.Now()
		pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		err := store.Calls(pctx, tenant, []string{"get_city_state"}, from, to, func(call audit.Call) bool {
			if p.inTime == 0 && time.Since(began) > previewLimit {
				p.inTime = p.calls
			}
			p.calls++
			return replay.Add(call)
		})
		p.took, p.timedOut = time.Since(began), pctx.Err() != nil
		cancel()
		if err != nil && !p.timedOut {
			return nil, err
		}
		if p.took <= previewLimit {
			p.inTime = p.calls
		}
		logf("limit preview, days %d: %d calls in %s", p.days, p.calls, p.took.Round(time.Millisecond))
	}
	return out, nil
}
