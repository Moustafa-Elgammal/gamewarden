// Package pgstore keeps the portal's state in Postgres, shared by every portal replica.
package pgstore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Moustafa-Elgammal/gamewarden/internal/portal"
)

// lockKey serializes migrations and every change to who is staff, across replicas. Arbitrary but
// fixed: never change it.
const lockKey int64 = 0x67_77_70_6f_72_74_61_6c

// Schema is idempotent, so Migrate can run on every start.
const Schema = `
CREATE TABLE IF NOT EXISTS portal_staff (
  id         text PRIMARY KEY,
  issuer     text NOT NULL,
  subject    text NOT NULL,
  login      text NOT NULL,
  access     jsonb NOT NULL,
  disabled   boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL,
  UNIQUE (issuer, subject)
);
CREATE TABLE IF NOT EXISTS portal_invites (
  hash       text PRIMARY KEY,
  access     jsonb NOT NULL,
  created_by text NOT NULL,
  expires    timestamptz NOT NULL
);
CREATE TABLE IF NOT EXISTS portal_sessions (
  hash      text PRIMARY KEY,
  staff_id  text NOT NULL REFERENCES portal_staff (id) ON DELETE CASCADE,
  expires   timestamptz NOT NULL,
  last_seen timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS portal_sessions_staff ON portal_sessions (staff_id);
CREATE TABLE IF NOT EXISTS portal_games (
  id         text PRIMARY KEY,
  name       text NOT NULL,
  url        text NOT NULL,
  key_id     text NOT NULL,
  sealed_key bytea NOT NULL,
  created_at timestamptz NOT NULL
);
ALTER TABLE portal_games ADD COLUMN IF NOT EXISTS approval boolean NOT NULL DEFAULT false;
CREATE TABLE IF NOT EXISTS portal_changes (
  id         text PRIMARY KEY,
  game       text NOT NULL REFERENCES portal_games (id) ON DELETE CASCADE,
  title      text NOT NULL,
  state      text NOT NULL,
  rev        integer NOT NULL,
  doc        bytea NOT NULL,
  sha        text NOT NULL,
  tools      integer NOT NULL,
  base       bigint NOT NULL,
  editors    text[] NOT NULL,
  author     text NOT NULL,
  updated_by text NOT NULL,
  version    bigint NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS portal_changes_game ON portal_changes (game, updated_at DESC);
CREATE TABLE IF NOT EXISTS portal_log (
  id       bigserial PRIMARY KEY,
  time     timestamptz NOT NULL,
  staff_id text NOT NULL,
  login    text NOT NULL,
  action   text NOT NULL,
  game     text NOT NULL,
  detail   text NOT NULL
);`

const (
	staffCols  = `id, issuer, subject, login, access, disabled, created_at`
	gameCols   = `id, name, url, key_id, sealed_key, approval, created_at`
	changeCols = `id, game, title, state, rev, %s, sha, tools, base, editors, author, updated_by, version, created_at, updated_at`
	// isAdmin selects active admins of the whole portal.
	isAdmin = `NOT disabled AND access->>'*' = 'admin'`
)

// Store implements portal.Store.
type Store struct {
	pool      *pgxpool.Pool
	exclusive chan struct{} // see Exclusive
}

var _ portal.Store = (*Store)(nil)

// New returns a Store on pool.
func New(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool, exclusive: make(chan struct{}, max(1, pool.Config().MaxConns/2))}
}

// locked runs fn in a transaction that holds the staff lock.
func (s *Store) locked(ctx context.Context, fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, lockKey); err != nil {
			return err
		}
		return fn(tx)
	})
}

// Migrate creates the tables. Replicas that start together wait for each other.
func (s *Store) Migrate(ctx context.Context) error {
	return s.locked(ctx, func(tx pgx.Tx) error { _, err := tx.Exec(ctx, Schema); return err })
}

func scanStaff(row pgx.Row) (portal.Staff, error) {
	var p portal.Staff
	err := row.Scan(&p.ID, &p.Issuer, &p.Subject, &p.Login, &p.Access, &p.Disabled, &p.CreatedAt)
	return p, notFound(err)
}

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return portal.ErrNotFound
	}
	return err
}

func changed(tag pgconn.CommandTag, err error) error {
	if err == nil && tag.RowsAffected() == 0 {
		return portal.ErrNotFound
	}
	return err
}

func insertStaff(ctx context.Context, tx pgx.Tx, who portal.Identity, a portal.Access, now time.Time) (portal.Staff, error) {
	p, err := scanStaff(tx.QueryRow(ctx, `INSERT INTO portal_staff (id, issuer, subject, login, access, created_at)
		VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (issuer, subject) DO NOTHING RETURNING `+staffCols,
		portal.NewToken()[:16], who.Issuer, who.Subject, who.Login, a, now))
	if errors.Is(err, portal.ErrNotFound) {
		return p, portal.ErrExists
	}
	return p, err
}

// Bootstrap implements portal.Store.
func (s *Store) Bootstrap(ctx context.Context, who portal.Identity, now time.Time) (p portal.Staff, err error) {
	err = s.locked(ctx, func(tx pgx.Tx) error {
		var any bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM portal_staff)`).Scan(&any); err != nil {
			return err
		}
		if any {
			return portal.ErrExists
		}
		p, err = insertStaff(ctx, tx, who, portal.Access{portal.AllGames: portal.RoleAdmin}, now)
		return err
	})
	return p, err
}

// CreateInvite implements portal.Store.
func (s *Store) CreateInvite(ctx context.Context, inv portal.Invite) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO portal_invites (hash, access, created_by, expires) VALUES ($1, $2, $3, $4)`,
		inv.Hash, inv.Access, inv.CreatedBy, inv.Expires)
	return err
}

// Redeem implements portal.Store. When the person is staff already the transaction rolls back, so
// the invite stays.
func (s *Store) Redeem(ctx context.Context, hash string, who portal.Identity, now time.Time) (p portal.Staff, err error) {
	err = s.locked(ctx, func(tx pgx.Tx) error {
		var a portal.Access
		if err := tx.QueryRow(ctx, `DELETE FROM portal_invites WHERE hash = $1 AND expires > $2 RETURNING access`, hash, now).Scan(&a); err != nil {
			return notFound(err)
		}
		p, err = insertStaff(ctx, tx, who, a, now)
		return err
	})
	return p, err
}

// StaffByIdentity implements portal.Store.
func (s *Store) StaffByIdentity(ctx context.Context, who portal.Identity) (portal.Staff, error) {
	return scanStaff(s.pool.QueryRow(ctx, `UPDATE portal_staff SET login = $3 WHERE issuer = $1 AND subject = $2 RETURNING `+staffCols,
		who.Issuer, who.Subject, who.Login))
}

// ListStaff implements portal.Store.
func (s *Store) ListStaff(ctx context.Context) ([]portal.Staff, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+staffCols+` FROM portal_staff ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (portal.Staff, error) { return scanStaff(r) })
}

// UpdateStaff implements portal.Store.
func (s *Store) UpdateStaff(ctx context.Context, id string, access portal.Access, disabled bool) error {
	return s.locked(ctx, func(tx pgx.Tx) error {
		if err := changed(tx.Exec(ctx, `UPDATE portal_staff SET access = $2, disabled = $3 WHERE id = $1`, id, access, disabled)); err != nil {
			return err
		}
		var left bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM portal_staff WHERE `+isAdmin+`)`).Scan(&left); err != nil {
			return err
		}
		if !left {
			return portal.ErrLastAdmin
		}
		if disabled {
			_, err := tx.Exec(ctx, `DELETE FROM portal_sessions WHERE staff_id = $1`, id)
			return err
		}
		return nil
	})
}

// CreateSession implements portal.Store.
func (s *Store) CreateSession(ctx context.Context, v portal.Session) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO portal_sessions (hash, staff_id, expires, last_seen) VALUES ($1, $2, $3, $4)`,
		v.Hash, v.StaffID, v.Expires, v.LastSeen)
	return err
}

// UseSession implements portal.Store.
func (s *Store) UseSession(ctx context.Context, hash string, idle time.Duration, now time.Time) (portal.Staff, error) {
	return scanStaff(s.pool.QueryRow(ctx, `WITH live AS (
		UPDATE portal_sessions SET last_seen = $2 WHERE hash = $1 AND expires > $2 AND last_seen >= $3 RETURNING staff_id)
		SELECT `+staffCols+` FROM portal_staff WHERE id = (SELECT staff_id FROM live) AND NOT disabled`,
		hash, now, now.Add(-idle)))
}

// DeleteSession implements portal.Store.
func (s *Store) DeleteSession(ctx context.Context, hash string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM portal_sessions WHERE hash = $1`, hash)
	return err
}

// CreateGame implements portal.Store.
func (s *Store) CreateGame(ctx context.Context, g portal.Game) error {
	err := changed(s.pool.Exec(ctx, `INSERT INTO portal_games (`+gameCols+`) VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT DO NOTHING`,
		g.ID, g.Name, g.URL, g.KeyID, g.SealedKey, g.Approval, g.CreatedAt))
	if errors.Is(err, portal.ErrNotFound) {
		return portal.ErrExists
	}
	return err
}

// UpdateGame implements portal.Store.
func (s *Store) UpdateGame(ctx context.Context, g portal.Game) error {
	return changed(s.pool.Exec(ctx, `UPDATE portal_games SET name = $2, url = $3, key_id = $4, sealed_key = $5, approval = $6 WHERE id = $1`,
		g.ID, g.Name, g.URL, g.KeyID, g.SealedKey, g.Approval))
}

// DeleteGame implements portal.Store.
func (s *Store) DeleteGame(ctx context.Context, id string) error {
	return s.locked(ctx, func(tx pgx.Tx) error {
		if err := changed(tx.Exec(ctx, `DELETE FROM portal_games WHERE id = $1`, id)); err != nil {
			return err
		}
		for _, table := range []string{"portal_staff", "portal_invites"} {
			if _, err := tx.Exec(ctx, `UPDATE `+table+` SET access = access - $1::text WHERE access ? $1::text`, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func scanGame(row pgx.Row) (portal.Game, error) {
	var g portal.Game
	err := row.Scan(&g.ID, &g.Name, &g.URL, &g.KeyID, &g.SealedKey, &g.Approval, &g.CreatedAt)
	return g, notFound(err)
}

// Game implements portal.Store.
func (s *Store) Game(ctx context.Context, id string) (portal.Game, error) {
	return scanGame(s.pool.QueryRow(ctx, `SELECT `+gameCols+` FROM portal_games WHERE id = $1`, id))
}

// ListGames implements portal.Store.
func (s *Store) ListGames(ctx context.Context) ([]portal.Game, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+gameCols+` FROM portal_games ORDER BY id COLLATE "C"`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (portal.Game, error) { return scanGame(r) })
}

func columns(doc string) string { return fmt.Sprintf(changeCols, doc) }

func scanChange(row pgx.Row) (portal.Change, error) {
	var c portal.Change
	err := row.Scan(&c.ID, &c.Game, &c.Title, &c.State, &c.Rev, &c.Doc, &c.SHA, &c.Tools, &c.Base, &c.Editors,
		&c.Author, &c.UpdatedBy, &c.Version, &c.CreatedAt, &c.UpdatedAt)
	return c, notFound(err)
}

// CreateChange implements portal.Store.
func (s *Store) CreateChange(ctx context.Context, c portal.Change) error {
	return changed(s.pool.Exec(ctx, `INSERT INTO portal_changes (`+columns("doc")+`)
		SELECT $1, id, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15 FROM portal_games WHERE id = $2 FOR KEY SHARE`,
		c.ID, c.Game, c.Title, c.State, c.Rev, c.Doc, c.SHA, c.Tools, c.Base, c.Editors, c.Author, c.UpdatedBy, c.Version, c.CreatedAt, c.UpdatedAt))
}

// Change implements portal.Store.
func (s *Store) Change(ctx context.Context, game, id string) (portal.Change, error) {
	return scanChange(s.pool.QueryRow(ctx, `SELECT `+columns("doc")+` FROM portal_changes WHERE game = $1 AND id = $2`, game, id))
}

// ListChanges implements portal.Store.
func (s *Store) ListChanges(ctx context.Context, game string, limit int) ([]portal.Change, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+columns("NULL::bytea")+` FROM portal_changes WHERE game = $1 ORDER BY updated_at DESC, id LIMIT $2`, game, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (portal.Change, error) { return scanChange(r) })
}

// UpdateChange implements portal.Store.
func (s *Store) UpdateChange(ctx context.Context, c portal.Change) error {
	err := changed(s.pool.Exec(ctx, `UPDATE portal_changes SET title = $4, state = $5, rev = rev + 1, doc = $6, sha = $7, tools = $8,
		base = $9, editors = $10, updated_by = $11, version = $12, updated_at = $13 WHERE game = $1 AND id = $2 AND rev = $3 AND state = 'draft'`,
		c.Game, c.ID, c.Rev, c.Title, c.State, c.Doc, c.SHA, c.Tools, c.Base, c.Editors, c.UpdatedBy, c.Version, c.UpdatedAt))
	if errors.Is(err, portal.ErrNotFound) {
		if _, err := s.Change(ctx, c.Game, c.ID); err != nil {
			return err
		}
		return portal.ErrStale
	}
	return err
}

// Exclusive implements portal.Store. The lock belongs to a transaction, so it ends with the
// connection when a replica dies. Each call keeps one connection while fn needs others, so at most
// half of the pool may wait here.
func (s *Store) Exclusive(ctx context.Context, game string, fn func(context.Context) error) error {
	select {
	case s.exclusive <- struct{}{}:
		defer func() { <-s.exclusive }()
	case <-ctx.Done():
		return ctx.Err()
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }() // it only held the lock
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('portal publish ' || $1, 0))`, game); err != nil {
		return err
	}
	return fn(ctx)
}

// AppendLog implements portal.Store.
func (s *Store) AppendLog(ctx context.Context, e portal.LogEntry) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO portal_log (time, staff_id, login, action, game, detail) VALUES ($1, $2, $3, $4, $5, $6)`,
		e.Time, e.StaffID, e.Login, e.Action, e.Game, e.Detail)
	return err
}

// Log implements portal.Store.
func (s *Store) Log(ctx context.Context, before int64, limit int) ([]portal.LogEntry, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, time, staff_id, login, action, game, detail FROM portal_log
		WHERE $1 = 0 OR id < $1 ORDER BY id DESC LIMIT $2`, before, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[portal.LogEntry])
}

// Prune implements portal.Store.
func (s *Store) Prune(ctx context.Context, now time.Time) error {
	for _, table := range []string{"portal_sessions", "portal_invites"} {
		if _, err := s.pool.Exec(ctx, `DELETE FROM `+table+` WHERE expires <= $1`, now); err != nil {
			return err
		}
	}
	return nil
}
