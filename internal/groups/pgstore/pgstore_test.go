package pgstore

import (
	"context"
	"crypto/rand"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Moustafa-Elgammal/gamewarden/internal/groups"
	"github.com/Moustafa-Elgammal/gamewarden/internal/groups/groupstest"
)

// These tests need a real Postgres: docker compose run --rm dev starts one. Without it they skip. Each test
// gets a schema of its own.
func testStore(t *testing.T, now func() time.Time) *Store {
	t.Helper()
	url := os.Getenv("GAMEWARDEN_TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("GAMEWARDEN_TEST_POSTGRES_URL not set; run through docker compose run --rm dev")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	schema := "t_" + strings.ToLower(rand.Text()[:12])
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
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
	s := New(pool, now)
	for range 2 { // every start migrates
		if err := s.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func TestContract(t *testing.T) {
	groupstest.Run(t, func(t *testing.T, now func() time.Time) groups.Store { return testStore(t, now) })
}

// One player that the database refuses changes nobody.
func TestAllOrNone(t *testing.T) {
	s := testStore(t, nil)
	ctx := context.Background()
	if err := s.Set(ctx, "t", "new", time.Time{}, []string{"p1", "bad\x00id", "p2"}); err == nil {
		t.Fatal("no error")
	}
	for _, p := range []string{"p1", "p2"} {
		if m, err := s.Get(ctx, "t", p); err != nil || m.Group != "" {
			t.Errorf("%s = %+v, %v", p, m, err)
		}
	}
}

func TestStoreDownIsAnError(t *testing.T) {
	s := testStore(t, nil)
	s.db.Close()
	ctx := context.Background()
	if m, err := s.Get(ctx, "t", "p"); err == nil {
		t.Errorf("get = %+v", m)
	}
	if err := s.Set(ctx, "t", "new", time.Time{}, []string{"p"}); err == nil {
		t.Error("set gave no error")
	}
}
