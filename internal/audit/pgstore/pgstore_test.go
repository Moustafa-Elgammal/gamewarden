package pgstore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/audit/auditest"
)

// These tests need a real Postgres: docker compose run --rm dev starts one and sets
// GAMEWARDEN_TEST_POSTGRES_URL. Without it they skip. Each test gets its own schema.
func testStore(t *testing.T) *Store {
	t.Helper()
	url := os.Getenv("GAMEWARDEN_TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("GAMEWARDEN_TEST_POSTGRES_URL not set; run through docker compose run --rm dev")
	}
	ctx := context.Background()
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	schema := "t_" + hex.EncodeToString(b)

	admin, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		admin.Close()
	})

	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s := New(pool)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPostgresContract(t *testing.T) {
	auditest.Run(t, func(t *testing.T) audit.Store { return testStore(t) })
}

func TestMigrateIsIdempotent(t *testing.T) {
	s := testStore(t)
	for i := 0; i < 2; i++ {
		if err := s.Migrate(context.Background()); err != nil {
			t.Fatalf("migrate #%d: %v", i+2, err)
		}
	}
}

// With the database unreachable every call errors, Record reports through OnError and
// returns quickly without panicking.
func TestFailsClosedWhenPostgresIsDown(t *testing.T) {
	cfg, err := pgxpool.ParseConfig("postgres://u:p@127.0.0.1:1/db?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	s := New(pool)
	var errs atomic.Int32
	s.OnError = func(error) { errs.Add(1) }
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	start := time.Now()
	s.Record(ctx, audit.Event{Tenant: "t", Player: "p"})
	if d := time.Since(start); d > recordTimeout+time.Second {
		t.Errorf("Record blocked for %v", d)
	}
	if errs.Load() != 1 {
		t.Errorf("OnError called %d times, want 1", errs.Load())
	}
	if _, err := s.Query(ctx, audit.Query{Tenant: "t"}); err == nil {
		t.Error("Query must error")
	}
	if _, err := s.Prune(ctx, time.Now()); err == nil {
		t.Error("Prune must error")
	}
	if err := s.Calls(ctx, "t", []string{"x"}, time.Time{}, time.Now(), func(audit.Call) bool { return true }); err == nil {
		t.Error("Calls must error")
	}
	if _, err := s.AgentPlayers(ctx, "t", "", time.Time{}, time.Now(), 1); err == nil {
		t.Error("AgentPlayers must error")
	}
	if _, err := s.Oldest(ctx, "t"); err == nil {
		t.Error("Oldest must error")
	}
	s2 := New(pool) // no OnError: must not panic
	s2.Record(ctx, audit.Event{})
}

func TestBatcherContract(t *testing.T) {
	auditest.Run(t, func(t *testing.T) audit.Store {
		b, err := audit.NewBatcher(testStore(t), audit.BatcherConfig{Queue: 1024, BatchSize: 5, FlushInterval: time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = b.Close(context.Background()) })
		return b
	})
}

func TestWriteBatchRoundTrip(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	at := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	var in []audit.Event
	for i := 0; i < 250; i++ {
		in = append(in, audit.Event{Time: at.Add(time.Duration(i) * time.Second), Tenant: "t1", Player: "p", Tool: "build",
			Tier: "medium", Outcome: "denied", Code: "daily_amount_cap", ArgsSHA: "abc"})
	}
	if err := s.WriteBatch(ctx, in); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteBatch(ctx, nil); err != nil {
		t.Errorf("an empty batch must be a no-op: %v", err)
	}
	got, err := s.Query(ctx, audit.Query{Tenant: "t1", Limit: 200})
	if err != nil || len(got) != 200 {
		t.Fatalf("got %d events, %v", len(got), err)
	}
	last := got[0]
	if last.Code != "daily_amount_cap" || last.ArgsSHA != "abc" || !last.Time.Equal(at.Add(249*time.Second)) {
		t.Errorf("round trip lost data: %+v", last)
	}
}

// fill writes n events, one a second, all before the returned cutoff except the newest keep.
func fill(t *testing.T, s *Store, n, keep int) time.Time {
	t.Helper()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := s.db.Exec(t.Context(), `INSERT INTO audit_events (tenant, player, tool, tier, outcome, code, args_sha, time)
		SELECT 't', 'p', 'x', 'read', 'ok', '', '', $1::timestamptz + (g / 3) * interval '1 second' FROM generate_series(0, $2::int - 1) g`, start, n); err != nil {
		t.Fatal(err)
	}
	return start.Add(time.Duration((n-keep)/3) * time.Second)
}

func rows(t *testing.T, s *Store) (n int) {
	t.Helper()
	if err := s.db.QueryRow(t.Context(), `SELECT count(*) FROM audit_events`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Several portions, with events that share a time across the border of two portions.
func TestPruneInPortions(t *testing.T) {
	s := testStore(t)
	cutoff := fill(t, s, 3*pruneBatch, 3000)
	n, err := s.Prune(t.Context(), cutoff)
	if err != nil || n != 3*pruneBatch-3000 || rows(t, s) != 3000 {
		t.Fatalf("pruned %d (%v), %d left", n, err, rows(t, s))
	}
}

func TestReplicasPruneTogether(t *testing.T) {
	s := testStore(t)
	cutoff := fill(t, s, 6*pruneBatch, 0)
	var total atomic.Int64
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			n, err := s.Prune(t.Context(), cutoff)
			if err != nil {
				t.Error(err)
			}
			total.Add(n)
		})
	}
	wg.Wait()
	// A replica may leave a few rows that another one held at that moment. The next prune gets them.
	n, err := s.Prune(t.Context(), cutoff)
	if err != nil || total.Load()+n != 6*pruneBatch || rows(t, s) != 0 {
		t.Fatalf("%d together and %d after (%v), %d left", total.Load(), n, err, rows(t, s))
	}
}

func TestPruneStopsWithTheGateway(t *testing.T) {
	s := testStore(t)
	cutoff := fill(t, s, 5*pruneBatch, 0)
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		for rows(t, s) == 5*pruneBatch {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	n, err := s.Prune(ctx, cutoff)
	if !errors.Is(err, context.Canceled) || n == 0 || rows(t, s) == 0 {
		t.Fatalf("pruned %d (%v), %d left", n, err, rows(t, s))
	}
}

// Text that Postgres does not take is cleaned, and an event it refuses for another reason is lost alone.
func TestOneBadEventIsNotABadBatch(t *testing.T) {
	at := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	good := audit.Event{Time: at, Tenant: "t1", Player: "bob", Tool: "build", Tier: "medium", Outcome: "ok"}
	tests := []struct {
		name string
		bad  func(e *audit.Event)
		want int // events kept of 11
	}{
		{"NUL in the code", func(e *audit.Event) { e.Code = "a\x00b" }, 11},
		{"invalid UTF-8 in the tool", func(e *audit.Event) { e.Tool = "a\xffb" }, 11},
		{"NUL in the player", func(e *audit.Event) { e.Player = "\x00" }, 11},
		{"a time Postgres cannot hold", func(e *audit.Event) { e.Time = at.AddDate(294_000, 0, 0) }, 10},
	}
	for _, tc := range tests {
		for _, mode := range []string{"batched", "one by one"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				var s audit.Store = testStore(t)
				if mode == "batched" {
					b, err := audit.NewBatcher(s, audit.BatcherConfig{Queue: 100, BatchSize: 100, FlushInterval: time.Hour})
					if err != nil {
						t.Fatal(err)
					}
					defer func() { _ = b.Close(context.Background()) }()
					s = b
				}
				for i := 0; i < 11; i++ {
					e := good
					if i == 5 {
						tc.bad(&e)
					}
					s.Record(context.Background(), e)
				}
				got, err := s.Query(context.Background(), audit.Query{Tenant: "t1", Limit: 100})
				if err != nil || len(got) != tc.want {
					t.Fatalf("%d events kept (%v), want %d", len(got), err, tc.want)
				}
			})
		}
	}
}

// Calls walks the index on time. A sort of all calls, or a parallel plan, would need temporary files.
func TestCallsWalkTheIndex(t *testing.T) {
	s := testStore(t)
	fill(t, s, 3*pruneBatch, 0)
	if _, err := s.db.Exec(t.Context(), `ANALYZE audit_events`); err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if _, err := tx.Exec(t.Context(), callsSettings); err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	found, err := tx.Query(t.Context(), `EXPLAIN `+callsQuery, "t", from, from.AddDate(0, 0, 7), []string{"x"}, audit.NotCalls)
	if err != nil {
		t.Fatal(err)
	}
	lines, err := pgx.CollectRows(found, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	plan := strings.Join(lines, "\n")
	if !strings.Contains(plan, "Index Scan using audit_events_time") || strings.Contains(strings.ReplaceAll(plan, "Incremental Sort", ""), "Sort  (") || strings.Contains(plan, "Gather") {
		t.Errorf("plan:\n%s", plan)
	}
}

// A preview that stops early must not read the rest, and the pool must go on working.
func TestCallsStopEarly(t *testing.T) {
	s := testStore(t)
	fill(t, s, 3*pruneBatch, 0)
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for range 2 * int(s.db.Config().MaxConns) {
		n := 0
		if err := s.Calls(t.Context(), "t", []string{"x"}, from, from.AddDate(0, 0, 7), func(audit.Call) bool { n++; return n < 5 }); err != nil || n != 5 {
			t.Fatalf("%d calls, %v", n, err)
		}
	}
	n := 0
	if err := s.Calls(t.Context(), "t", []string{"x"}, from, from.AddDate(0, 0, 7), func(audit.Call) bool { n++; return true }); err != nil || n != 3*pruneBatch {
		t.Fatalf("%d calls, %v", n, err)
	}
}

// A day out of a month is read over the index on time, for the first page and for a late one. Over the index
// on players, each page would read the whole month of its players, from all over the table.
func TestAgentPlayersReadOnlyTheirDays(t *testing.T) {
	s := testStore(t)
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if _, err := s.db.Exec(t.Context(), `INSERT INTO audit_events (tenant, player, tool, tier, outcome, code, args_sha, time)
		SELECT 't', 'p' || (g * 7919 % 2000), 'x', 'read', 'ok', '', repeat('a', 64), $1::timestamptz + g * interval '12.96 seconds'
		FROM generate_series(0, 199999) g`, from); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(t.Context(), `ANALYZE audit_events`); err != nil {
		t.Fatal(err)
	}
	// Postgres plans a statement that it has seen a few times without looking at the values. Both must be good.
	conn, err := s.db.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	for _, sql := range []string{`PREPARE pages(text, text, timestamptz, timestamptz, text[], int) AS ` + agentPlayersQuery, `PREPARE oldest(text) AS ` + oldestQuery} {
		if _, err := conn.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	plan := func(mode, execute string) string {
		if _, err := conn.Exec(t.Context(), `SET plan_cache_mode = `+mode); err != nil {
			t.Fatal(err)
		}
		found, err := conn.Query(t.Context(), `EXPLAIN EXECUTE `+execute, pgx.QueryExecModeSimpleProtocol)
		if err != nil {
			t.Fatal(err)
		}
		lines, err := pgx.CollectRows(found, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(lines, "\n")
	}
	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		for _, values := range []string{`'', '2026-12-21', '2026-12-22', '{admin,player}', 1`, `'', '2026-12-21', '2026-12-22', '{admin,player}', 1001`,
			`'p998', '2026-12-21', '2026-12-22', '{admin,player}', 1001`} {
			if p := plan(mode, `pages('t', `+values+`)`); !strings.Contains(p, "audit_events_time") || strings.Contains(p, "audit_events_player") {
				t.Errorf("%s, %s:\n%s", mode, values, p)
			}
		}
		for _, tenant := range []string{"t", "a", "z"} {
			if p := plan(mode, `oldest('`+tenant+`')`); !strings.Contains(p, "audit_events_tenant") || strings.Contains(p, "Sort") {
				t.Errorf("%s, oldest of %s:\n%s", mode, tenant, p)
			}
		}
	}
}
