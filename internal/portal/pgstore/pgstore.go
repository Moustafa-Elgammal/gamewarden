// Package pgstore keeps the portal's state in Postgres, shared by every portal replica.
package pgstore

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Moustafa-Elgammal/gamewarden/internal/portal"
	"github.com/Moustafa-Elgammal/gamewarden/internal/turns"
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
CREATE TABLE IF NOT EXISTS portal_credentials (
  staff_id     text PRIMARY KEY REFERENCES portal_staff (id) ON DELETE CASCADE,
  password     text NOT NULL,
  secret       bytea NOT NULL,
  step         bigint NOT NULL,
  recovery     text[] NOT NULL,
  tries        integer NOT NULL DEFAULT 0,
  locked_until timestamptz
);
CREATE TABLE IF NOT EXISTS portal_resets (
  staff_id   text PRIMARY KEY REFERENCES portal_credentials (staff_id) ON DELETE CASCADE,
  hash       text NOT NULL UNIQUE,
  created_by text NOT NULL,
  expires    timestamptz NOT NULL
);
CREATE TABLE IF NOT EXISTS portal_roles (
  id          text PRIMARY KEY,
  name        text NOT NULL,
  permissions text[] NOT NULL,
  created_at  timestamptz NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS portal_roles_name ON portal_roles (lower(name));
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
);
CREATE TABLE IF NOT EXISTS portal_settings (name text PRIMARY KEY, value text NOT NULL);
INSERT INTO portal_settings (name, value) VALUES ('write_key', '') ON CONFLICT DO NOTHING;`

const (
	staffCols  = `id, issuer, subject, login, access, disabled, created_at`
	gameCols   = `id, name, url, key_id, sealed_key, approval, created_at`
	changeCols = `id, game, title, state, rev, %s, sha, tools, base, editors, author, updated_by, version, created_at, updated_at`
	// isAdmin selects active admins of the whole portal.
	isAdmin = `NOT disabled AND access->>'*' = 'admin'`
)

// Store implements portal.Store.
type Store struct {
	pool *pgxpool.Pool
	// See Exclusive.
	perGame *turns.Named
	atOnce  turns.Turns
}

var _ portal.Store = (*Store)(nil)

// New returns a Store on pool.
func New(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool, perGame: turns.NewNamed(1), atOnce: turns.New(int(pool.Config().MaxConns / 2))}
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

// mayWrite refuses a value of a key that was replaced. The share lock lasts until the transaction ends, so
// SetWriteKey waits for a write that was let through here. Call it before the transaction locks any row of
// games or credentials.
func mayWrite(ctx context.Context, tx pgx.Tx, sealed []byte) error {
	var key string
	if err := tx.QueryRow(ctx, `SELECT value FROM portal_settings WHERE name = 'write_key' FOR SHARE`).Scan(&key); err != nil {
		return fmt.Errorf("read the write key: %w", err)
	}
	if key != "" && key != portal.SealedKeyID(sealed) {
		return portal.ErrOldKey
	}
	return nil
}

func insertStaff(ctx context.Context, tx pgx.Tx, who portal.Identity, a portal.Access, cred *portal.Credential, now time.Time) (portal.Staff, error) {
	if cred != nil {
		if err := mayWrite(ctx, tx, cred.Secret); err != nil {
			return portal.Staff{}, err
		}
	}
	p, err := scanStaff(tx.QueryRow(ctx, `INSERT INTO portal_staff (id, issuer, subject, login, access, created_at)
		VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (issuer, subject) DO NOTHING RETURNING `+staffCols,
		portal.NewToken()[:16], who.Issuer, who.Subject, who.Login, a, now))
	if errors.Is(err, portal.ErrNotFound) {
		return p, portal.ErrExists
	}
	if err == nil && cred != nil {
		_, err = tx.Exec(ctx, `INSERT INTO portal_credentials (staff_id, password, secret, step, recovery) VALUES ($1, $2, $3, $4, $5)`,
			p.ID, cred.Password, cred.Secret, cred.Step, cred.Recovery)
	}
	return p, err
}

// Bootstrap implements portal.Store.
func (s *Store) Bootstrap(ctx context.Context, who portal.Identity, cred *portal.Credential, now time.Time) (p portal.Staff, err error) {
	err = s.locked(ctx, func(tx pgx.Tx) error {
		var any bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM portal_staff)`).Scan(&any); err != nil {
			return err
		}
		if any {
			return portal.ErrExists
		}
		p, err = insertStaff(ctx, tx, who, portal.Access{portal.AllGames: portal.RoleAdmin}, cred, now)
		return err
	})
	return p, err
}

// CreateInvite implements portal.Store.
func (s *Store) CreateInvite(ctx context.Context, inv portal.Invite) error {
	return s.locked(ctx, func(tx pgx.Tx) error {
		if err := knows(ctx, tx, inv.Access); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO portal_invites (hash, access, created_by, expires) VALUES ($1, $2, $3, $4)`,
			inv.Hash, inv.Access, inv.CreatedBy, inv.Expires)
		return err
	})
}

type querier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

func ownRoles(ctx context.Context, q querier) (portal.Roles, error) {
	rows, err := q.Query(ctx, `SELECT id, permissions FROM portal_roles`)
	if err != nil {
		return nil, err
	}
	out := portal.Roles{}
	var id string
	var perms []portal.Permission
	_, err = pgx.ForEachRow(rows, []any{&id, &perms}, func() error { out[id] = slices.Clone(perms); return nil })
	return out, err
}

// knows refuses access with a role that does not exist. Deleting a role takes the staff lock too, so
// none disappears while it is being given.
func knows(ctx context.Context, tx pgx.Tx, a portal.Access) error {
	roles, err := ownRoles(ctx, tx)
	if err == nil && !roles.Knows(a) {
		return portal.ErrNotFound
	}
	return err
}

// mayStillGive looks at the maker of a link as they are now, and returns ErrNotFound when they may
// not give a any more.
func mayStillGive(ctx context.Context, q querier, maker string, a portal.Access) error {
	if maker == portal.Operator {
		return nil
	}
	p, err := scanStaff(q.QueryRow(ctx, `SELECT `+staffCols+` FROM portal_staff WHERE id = $1`, maker))
	if err != nil {
		return err
	}
	if p.Roles, err = ownRoles(ctx, q); err == nil && !p.MayStillGive(a) {
		return portal.ErrNotFound
	}
	return err
}

// Redeem implements portal.Store. When the person is staff already the transaction rolls back, so
// the invite stays.
func (s *Store) Redeem(ctx context.Context, hash string, who portal.Identity, cred *portal.Credential, now time.Time) (p portal.Staff, err error) {
	err = s.locked(ctx, func(tx pgx.Tx) error {
		var a portal.Access
		var maker string
		if err := tx.QueryRow(ctx, `DELETE FROM portal_invites WHERE hash = $1 AND expires > $2 RETURNING access, created_by`, hash, now).Scan(&a, &maker); err != nil {
			return notFound(err)
		}
		if err := mayStillGive(ctx, tx, maker, a); err != nil {
			return err
		}
		if cred != nil { // nobody checked the email address, so it must not look like somebody else's
			var used bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM portal_staff WHERE lower(login) = lower($1) AND NOT disabled)`, who.Login).Scan(&used); err != nil {
				return err
			}
			if used {
				return portal.ErrExists
			}
		}
		p, err = insertStaff(ctx, tx, who, a, cred, now)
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
func (s *Store) UpdateStaff(ctx context.Context, by, id string, access portal.Access, disabled bool) error {
	return s.locked(ctx, func(tx pgx.Tx) error {
		if err := knows(ctx, tx, access); err != nil {
			return err
		}
		old, err := scanStaff(tx.QueryRow(ctx, `SELECT `+staffCols+` FROM portal_staff WHERE id = $1`, id))
		if err != nil {
			return err
		}
		for _, a := range []portal.Access{old.Access, access} {
			if err := mayStillGive(ctx, tx, by, a); errors.Is(err, portal.ErrNotFound) {
				return portal.ErrAbove
			} else if err != nil {
				return err
			}
		}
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
		if disabled || old.Disabled {
			if _, err := tx.Exec(ctx, `DELETE FROM portal_sessions WHERE staff_id = $1`, id); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `DELETE FROM portal_resets WHERE staff_id = $1`, id)
			return err
		}
		return nil
	})
}

// TryLogin implements portal.Store. The row is locked while the try is counted, so parallel tries
// are counted one after the other.
func (s *Store) TryLogin(ctx context.Context, email string, now time.Time) (l portal.Login, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var tries int
		var locked *time.Time
		p := &l.Staff
		c := &l.Credential
		if err := tx.QueryRow(ctx, `SELECT `+staffCols+`, password, secret, step, recovery, tries, locked_until
			FROM portal_staff JOIN portal_credentials ON staff_id = id WHERE issuer = $1 AND subject = $2 FOR UPDATE OF portal_credentials`,
			portal.LocalIssuer, email).Scan(&p.ID, &p.Issuer, &p.Subject, &p.Login, &p.Access, &p.Disabled, &p.CreatedAt,
			&c.Password, &c.Secret, &c.Step, &c.Recovery, &tries, &locked); err != nil {
			return notFound(err)
		}
		if locked != nil && now.Before(*locked) {
			return portal.ErrLocked
		}
		locked = nil
		if tries++; tries >= portal.MaxTries {
			until := now.Add(portal.LockTime)
			tries, locked = 0, &until
		}
		_, err := tx.Exec(ctx, `UPDATE portal_credentials SET tries = $2, locked_until = $3 WHERE staff_id = $1`, p.ID, tries, locked)
		return err
	})
	if err != nil {
		return portal.Login{}, err
	}
	return l, nil
}

// use uses a proof up and forgets the wrong tries.
func use(ctx context.Context, tx pgx.Tx, p portal.Proof) error {
	query, arg := `UPDATE portal_credentials SET step = $3, tries = 0, locked_until = NULL WHERE staff_id = $1 AND password = $2 AND step < $3`, any(p.Step)
	if p.Recovery != "" {
		query, arg = `UPDATE portal_credentials SET recovery = array_remove(recovery, $3::text), tries = 0, locked_until = NULL
			WHERE staff_id = $1 AND password = $2 AND $3::text = ANY (recovery)`, p.Recovery
	}
	err := changed(tx.Exec(ctx, query, p.StaffID, p.Password, arg))
	if errors.Is(err, portal.ErrNotFound) {
		return portal.ErrStale
	}
	return err
}

const insertSession = `INSERT INTO portal_sessions (hash, staff_id, expires, last_seen) VALUES ($1, $2, $3, $4)`

// FinishLogin implements portal.Store.
func (s *Store) FinishLogin(ctx context.Context, p portal.Proof, v portal.Session) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := use(ctx, tx, p); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, insertSession, v.Hash, v.StaffID, v.Expires, v.LastSeen)
		return err
	})
}

// ChangePassword implements portal.Store.
func (s *Store) ChangePassword(ctx context.Context, p portal.Proof, password, keep string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := use(ctx, tx, p); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE portal_credentials SET password = $2 WHERE staff_id = $1`, p.StaffID, password); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM portal_sessions WHERE staff_id = $1 AND hash <> $2`, p.StaffID, keep); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM portal_resets WHERE staff_id = $1`, p.StaffID)
		return err
	})
}

// CreateReset implements portal.Store.
func (s *Store) CreateReset(ctx context.Context, staffID, maker, hash string, expires time.Time) error {
	return changed(s.pool.Exec(ctx, `INSERT INTO portal_resets (staff_id, hash, created_by, expires) SELECT staff_id, $2, $3, $4 FROM portal_credentials WHERE staff_id = $1
		ON CONFLICT (staff_id) DO UPDATE SET hash = excluded.hash, created_by = excluded.created_by, expires = excluded.expires`, staffID, hash, maker, expires))
}

// CheckCode implements portal.Store.
func (s *Store) CheckCode(ctx context.Context, hash string, now time.Time) (login string, err error) {
	var a portal.Access
	var maker string
	err = s.pool.QueryRow(ctx, `SELECT '', access, created_by FROM portal_invites WHERE hash = $1 AND expires > $2
		UNION ALL SELECT login, access, created_by FROM portal_resets JOIN portal_staff ON id = staff_id WHERE hash = $1 AND expires > $2 AND NOT disabled LIMIT 1`, hash, now).Scan(&login, &a, &maker)
	if err != nil {
		return "", notFound(err)
	}
	if err := mayStillGive(ctx, s.pool, maker, a); err != nil {
		return "", err
	}
	return login, nil
}

// UseReset implements portal.Store. The staff lock keeps it apart from disabling the person.
func (s *Store) UseReset(ctx context.Context, hash string, cred portal.Credential, now time.Time) (p portal.Staff, err error) {
	err = s.locked(ctx, func(tx pgx.Tx) error {
		var id, maker string
		if err := tx.QueryRow(ctx, `DELETE FROM portal_resets WHERE hash = $1 AND expires > $2 RETURNING staff_id, created_by`, hash, now).Scan(&id, &maker); err != nil {
			return notFound(err)
		}
		if p, err = scanStaff(tx.QueryRow(ctx, `SELECT `+staffCols+` FROM portal_staff WHERE id = $1 AND NOT disabled`, id)); err != nil {
			return err
		}
		if err := mayStillGive(ctx, tx, maker, p.Access); err != nil {
			return err
		}
		if err := mayWrite(ctx, tx, cred.Secret); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE portal_credentials SET password = $2, secret = $3, step = $4, recovery = $5, tries = 0, locked_until = NULL
			WHERE staff_id = $1`, p.ID, cred.Password, cred.Secret, cred.Step, cred.Recovery); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM portal_sessions WHERE staff_id = $1`, p.ID)
		return err
	})
	return p, err
}

// Roles implements portal.Store.
func (s *Store) Roles(ctx context.Context) ([]portal.Role, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name, permissions, created_at FROM portal_roles ORDER BY lower(name)`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[portal.Role])
}

// taken turns a clash with the unique name into ErrExists.
func taken(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return portal.ErrExists
	}
	return err
}

// CreateRole implements portal.Store.
func (s *Store) CreateRole(ctx context.Context, r portal.Role) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO portal_roles (id, name, permissions, created_at) VALUES ($1, $2, $3, $4)`, r.ID, r.Name, r.Permissions, r.CreatedAt)
	return taken(err)
}

// UpdateRole implements portal.Store.
func (s *Store) UpdateRole(ctx context.Context, r portal.Role) error {
	return taken(changed(s.pool.Exec(ctx, `UPDATE portal_roles SET name = $2, permissions = $3 WHERE id = $1`, r.ID, r.Name, r.Permissions)))
}

// DeleteRole implements portal.Store.
func (s *Store) DeleteRole(ctx context.Context, id string) error {
	return s.locked(ctx, func(tx pgx.Tx) error {
		var used bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM (SELECT access FROM portal_staff UNION ALL SELECT access FROM portal_invites) a,
			jsonb_each_text(a.access) e WHERE e.value = $1)`, id).Scan(&used); err != nil {
			return err
		}
		if used {
			return portal.ErrInUse
		}
		return changed(tx.Exec(ctx, `DELETE FROM portal_roles WHERE id = $1`, id))
	})
}

// CreateSession implements portal.Store.
func (s *Store) CreateSession(ctx context.Context, v portal.Session) error {
	_, err := s.pool.Exec(ctx, insertSession,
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
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := mayWrite(ctx, tx, g.SealedKey); err != nil {
			return err
		}
		return changed(tx.Exec(ctx, `INSERT INTO portal_games (`+gameCols+`) VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT DO NOTHING`,
			g.ID, g.Name, g.URL, g.KeyID, g.SealedKey, g.Approval, g.CreatedAt))
	})
	if errors.Is(err, portal.ErrNotFound) {
		return portal.ErrExists
	}
	return err
}

// UpdateGame implements portal.Store.
func (s *Store) UpdateGame(ctx context.Context, g portal.Game) error {
	if len(g.SealedKey) == 0 {
		err := changed(s.pool.Exec(ctx, `UPDATE portal_games SET name = $2, key_id = $4, approval = $5 WHERE id = $1 AND url = $3`,
			g.ID, g.Name, g.URL, g.KeyID, g.Approval))
		if errors.Is(err, portal.ErrNotFound) {
			if _, err := s.Game(ctx, g.ID); err != nil {
				return err
			}
			return portal.ErrStale
		}
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := mayWrite(ctx, tx, g.SealedKey); err != nil {
			return err
		}
		return changed(tx.Exec(ctx, `UPDATE portal_games SET name = $2, url = $3, key_id = $4, sealed_key = $5, approval = $6 WHERE id = $1`,
			g.ID, g.Name, g.URL, g.KeyID, g.SealedKey, g.Approval))
	})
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
// half of the pool may wait here, and only one call for each game: a gateway that hangs must not keep
// the others from a rollback.
func (s *Store) Exclusive(ctx context.Context, game string, fn func(context.Context) error) error {
	leave, err := s.perGame.Wait(ctx, game)
	if err != nil {
		return err
	}
	defer leave()
	if leave, err = s.atOnce.Wait(ctx); err != nil {
		return err
	}
	defer leave()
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
	for _, table := range []string{"portal_sessions", "portal_invites", "portal_resets"} {
		if _, err := s.pool.Exec(ctx, `DELETE FROM `+table+` WHERE expires <= $1`, now); err != nil {
			return err
		}
	}
	return nil
}

// SetWriteKey implements portal.Store. The update waits for every transaction that holds the row in
// mayWrite, and those that come later see the new value.
func (s *Store) SetWriteKey(ctx context.Context, keyID string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE portal_settings SET value = $1 WHERE name = 'write_key'`, keyID)
	if err == nil && tag.RowsAffected() != 1 {
		return errors.New("portal_settings has no write_key row, start the portal once to create it")
	}
	return err
}

// WriteKey implements portal.Store.
func (s *Store) WriteKey(ctx context.Context) (key string, err error) {
	err = s.pool.QueryRow(ctx, `SELECT value FROM portal_settings WHERE name = 'write_key'`).Scan(&key)
	return key, err
}

// ListSealed implements portal.Store.
func (s *Store) ListSealed(ctx context.Context) ([]portal.Sealed, error) {
	rows, err := s.pool.Query(ctx, `SELECT 0, id, id, sealed_key FROM portal_games
		UNION ALL SELECT 1, id, subject, secret FROM portal_credentials JOIN portal_staff ON id = staff_id ORDER BY 1, 2`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (portal.Sealed, error) {
		var kind int
		one := portal.Sealed{Kind: portal.SealedGame}
		err := r.Scan(&kind, &one.ID, &one.Name, &one.Value)
		if kind == 1 {
			one.Kind, one.Name = portal.SealedCredential, portal.SecretName(one.Name)
		}
		return one, err
	})
}

// ReplaceSealed implements portal.Store.
func (s *Store) ReplaceSealed(ctx context.Context, old portal.Sealed, value []byte) (ok bool, err error) {
	query := `UPDATE portal_games SET sealed_key = $3 WHERE id = $1 AND sealed_key = $2`
	switch old.Kind {
	case portal.SealedGame:
	case portal.SealedCredential:
		query = `UPDATE portal_credentials SET secret = $3 WHERE staff_id = $1 AND secret = $2`
	default:
		return false, errors.New("unknown kind of sealed value")
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := mayWrite(ctx, tx, value); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, query, old.ID, old.Value, value)
		ok = tag.RowsAffected() == 1
		return err
	})
	return ok && err == nil, err
}

// ListInvites implements portal.Store.
func (s *Store) ListInvites(ctx context.Context, now time.Time) ([]portal.Invite, error) {
	rows, err := s.pool.Query(ctx, `SELECT hash, access, created_by, expires FROM portal_invites WHERE expires > $1 ORDER BY expires, hash`, now)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[portal.Invite])
}

// cancel runs a DELETE that returns the access a link gave, and takes it back when by may not give that. The
// staff lock keeps it apart from the use of the link.
func (s *Store) cancel(ctx context.Context, by, query, arg string) error {
	return s.locked(ctx, func(tx pgx.Tx) error {
		var a portal.Access
		if err := tx.QueryRow(ctx, query, arg).Scan(&a); err != nil {
			return notFound(err)
		}
		err := mayStillGive(ctx, tx, by, a)
		if errors.Is(err, portal.ErrNotFound) {
			return portal.ErrAbove
		}
		return err
	})
}

// DeleteInvite implements portal.Store.
func (s *Store) DeleteInvite(ctx context.Context, by, hash string) error {
	return s.cancel(ctx, by, `DELETE FROM portal_invites WHERE hash = $1 RETURNING access`, hash)
}

// ListResets implements portal.Store.
func (s *Store) ListResets(ctx context.Context, now time.Time) ([]portal.Reset, error) {
	rows, err := s.pool.Query(ctx, `SELECT staff_id, created_by, expires FROM portal_resets WHERE expires > $1 ORDER BY expires, staff_id`, now)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[portal.Reset])
}

// DeleteReset implements portal.Store.
func (s *Store) DeleteReset(ctx context.Context, by, staffID string) error {
	return s.cancel(ctx, by, `DELETE FROM portal_resets USING portal_staff WHERE staff_id = $1 AND id = staff_id RETURNING access`, staffID)
}
