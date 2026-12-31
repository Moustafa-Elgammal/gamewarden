package pgstore_test

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Moustafa-Elgammal/gamewarden/internal/portal"
	"github.com/Moustafa-Elgammal/gamewarden/internal/portal/pgstore"
	"github.com/Moustafa-Elgammal/gamewarden/internal/portal/portaltest"
)

func TestPostgresContract(t *testing.T) {
	url := os.Getenv("GAMEWARDEN_TEST_POSTGRES_URL")
	if url == "" {
		t.Fatal("GAMEWARDEN_TEST_POSTGRES_URL not set; run through docker compose run --rm dev")
	}
	admin, err := pgxpool.New(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	portaltest.Run(t, func(t *testing.T) portal.Store {
		schema := "t_" + portal.NewToken()[:12]
		if _, err := admin.Exec(t.Context(), "CREATE SCHEMA "+schema); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE") })
		cfg, err := pgxpool.ParseConfig(url)
		if err != nil {
			t.Fatal(err)
		}
		cfg.ConnConfig.RuntimeParams["search_path"] = schema
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		s := pgstore.New(pool)
		for range 2 { // a second start must be harmless
			if err := s.Migrate(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		return s
	})
}
