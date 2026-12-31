package pgstore_test

import (
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/portal"
	"github.com/Moustafa-Elgammal/gamewarden/internal/portal/portaltest"
)

func TestPostgresContract(t *testing.T) {
	portaltest.Run(t, func(t *testing.T) portal.Store {
		s, _ := portaltest.Postgres(t, 2)
		return s[0]
	})
}

// A write that was let through before the key was replaced must be stored before SetWriteKey returns.
// Otherwise a re-encryption could miss it.
func TestSetWriteKeyWaitsForWritesUnderWay(t *testing.T) {
	s, behind := portaltest.Postgres(t, 2)
	ctx := t.Context()
	lock, err := behind.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Rollback(ctx) }() // or a failure waits for it
	if _, err := lock.Exec(ctx, `LOCK TABLE portal_games IN EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	waiting := func(what string) {
		t.Helper()
		for range 500 {
			var n int
			if err := behind.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND query LIKE $1
				AND pid IN (SELECT pid FROM pg_locks WHERE NOT granted)`, what).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n > 0 {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("nothing waits in %s", what)
	}
	wrote, set := make(chan error, 1), make(chan error, 1)
	go func() {
		wrote <- s[0].CreateGame(ctx, portal.Game{ID: "city", SealedKey: []byte("old"), CreatedAt: time.Now()})
	}()
	waiting(`INSERT INTO portal_games%`) // it passed the check
	go func() { set <- s[1].SetWriteKey(ctx, "0102030405060708") }()
	waiting(`UPDATE portal_settings%`)
	select {
	case err := <-set:
		t.Fatalf("SetWriteKey did not wait: %v", err)
	default:
	}
	if err := lock.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-wrote; err != nil {
		t.Fatal(err)
	}
	if err := <-set; err != nil {
		t.Fatal(err)
	}
	if all, err := s[1].ListSealed(ctx); err != nil || len(all) != 1 {
		t.Fatalf("%v %v", all, err)
	}
}
