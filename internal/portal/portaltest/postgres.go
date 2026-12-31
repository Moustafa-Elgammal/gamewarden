package portaltest

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Moustafa-Elgammal/gamewarden/internal/portal"
	"github.com/Moustafa-Elgammal/gamewarden/internal/portal/pgstore"
)

// Postgres returns n stores on one new database, like the replicas of one portal, and a pool to look
// behind them. The database is a schema that is dropped when the test ends.
func Postgres(t *testing.T, n int) ([]portal.Store, *pgxpool.Pool) {
	t.Helper()
	url := os.Getenv("GAMEWARDEN_TEST_POSTGRES_URL")
	if url == "" {
		t.Fatal("GAMEWARDEN_TEST_POSTGRES_URL not set; run through docker compose run --rm dev")
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	schema := "t_" + portal.NewToken()[:12]
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool := func() *pgxpool.Pool {
		p, err := pgxpool.NewWithConfig(t.Context(), cfg.Copy())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		return p
	}
	behind := pool()
	if _, err := behind.Exec(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = behind.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE") })
	var out []portal.Store
	for range n {
		s := pgstore.New(pool())
		if err := s.Migrate(t.Context()); err != nil { // the second one must be harmless
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out, behind
}
