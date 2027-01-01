package pgstore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Moustafa-Elgammal/gamewarden/internal/economy"
	"github.com/Moustafa-Elgammal/gamewarden/internal/economy/economytest"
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
	economytest.Run(t, func(t *testing.T) economytest.Store { return testStore(t) })
}

func TestMigrateKeepsWhatIsThere(t *testing.T) {
	s := testStore(t)
	row := economytest.Row("2027-01-01", "a", "x", "in", 1, 2, 3, 4)
	if err := s.Add(t.Context(), []economy.Row{row}); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Days(t.Context(), "t", "2027-01-01", "2027-01-01"); err != nil || len(got) != 1 || got[0] != row {
		t.Errorf("%v, %v", got, err)
	}
}

// The first try hangs on a lock until its time is over. The batch is sent again while the lock is still
// there. In the end it counts once.
func TestABatchThatTimedOutCountsOnce(t *testing.T) {
	s := testStore(t)
	rows := []economy.Row{economytest.Row("2027-01-01", "a", "x", "in", 1, 5, 0, 0)}
	if err := s.Add(t.Context(), rows); err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(t.Context(), "SELECT 1 FROM economy_daily FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if err := s.AddOnce(short, "w", 1, rows); err == nil || errors.Is(err, economy.ErrRejected) {
		t.Fatalf("the first try = %v, want a timeout", err)
	}
	second := make(chan error, 1)
	go func() { second <- s.AddOnce(t.Context(), "w", 1, rows) }()
	time.Sleep(100 * time.Millisecond)
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if err := s.AddOnce(t.Context(), "w", 1, rows); err != nil {
		t.Fatal(err)
	}
	got, err := s.Days(t.Context(), "t", "2027-01-01", "2027-01-01")
	if err != nil || len(got) != 1 || got[0].Totals != (economy.Totals{Calls: 2, Total: 10}) {
		t.Errorf("%v, %v", got, err)
	}
}

func TestPruneForgetsOldWriters(t *testing.T) {
	s := testStore(t)
	rows := []economy.Row{economytest.Row("2027-01-01", "a", "x", "in", 1, 5, 0, 0)}
	for _, w := range []string{"old", "new"} {
		if err := s.AddOnce(t.Context(), w, 1, rows); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(t.Context(), "UPDATE economy_writers SET at = now() - interval '31 days' WHERE writer = 'old'"); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Prune(t.Context(), "2027-01-01"); err != nil || n != 0 {
		t.Errorf("Prune = %d, %v", n, err)
	}
	var left string
	if err := s.db.QueryRow(t.Context(), "SELECT string_agg(writer, ' ') FROM economy_writers").Scan(&left); err != nil || left != "new" {
		t.Errorf("left %q, %v", left, err)
	}
}
