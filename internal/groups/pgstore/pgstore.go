// Package pgstore keeps the groups of players in Postgres, shared by every gateway replica.
package pgstore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Moustafa-Elgammal/gamewarden/internal/groups"
)

// Schema is idempotent, so Migrate can run on every start.
const Schema = `
CREATE TABLE IF NOT EXISTS player_groups (
  tenant     text NOT NULL,
  player     text NOT NULL,
  group_name text NOT NULL,
  until      timestamptz, -- NULL: no end
  PRIMARY KEY (tenant, player)
);
CREATE INDEX IF NOT EXISTS player_groups_until ON player_groups (until) WHERE until IS NOT NULL;
`

// Store implements groups.Store on Postgres. The time comes from the gateway's clock.
type Store struct {
	db  *pgxpool.Pool
	now func() time.Time
}

// New builds a Store. A nil clock uses time.Now.
func New(db *pgxpool.Pool, now func() time.Time) *Store {
	if now == nil {
		now = time.Now
	}
	return &Store{db: db, now: now}
}

// Migrate creates the schema if it is missing.
func (s *Store) Migrate(ctx context.Context) error {
	if _, err := s.db.Exec(ctx, Schema); err != nil {
		return fmt.Errorf("groups pgstore: migrate: %w", err)
	}
	return nil
}

// Set implements groups.Store. Each way is one statement, so all players are changed or none. Both take the
// rows in the order of the players, so that two requests with the same players cannot block each other.
func (s *Store) Set(ctx context.Context, tenant, group string, until time.Time, players []string) error {
	var err error
	if group == "" {
		_, err = s.db.Exec(ctx, `WITH mine AS MATERIALIZED (
			SELECT player FROM player_groups WHERE tenant = $1 AND player = ANY($2::text[]) ORDER BY player FOR UPDATE)
			DELETE FROM player_groups g USING mine WHERE g.tenant = $1 AND g.player = mine.player`, tenant, players)
	} else {
		var end *time.Time
		if !until.IsZero() {
			end = &until
		}
		_, err = s.db.Exec(ctx, `INSERT INTO player_groups (tenant, player, group_name, until)
			SELECT $1, p, $3, $4 FROM (SELECT DISTINCT unnest($2::text[]) AS p) d ORDER BY p
			ON CONFLICT (tenant, player) DO UPDATE SET group_name = excluded.group_name, until = excluded.until`,
			tenant, players, group, end)
	}
	if err != nil {
		return fmt.Errorf("groups pgstore: set: %w", err)
	}
	return nil
}

// Get implements groups.Store.
func (s *Store) Get(ctx context.Context, tenant, player string) (groups.Member, error) {
	none := groups.Member{Player: player}
	m := none
	var until *time.Time
	err := s.db.QueryRow(ctx, `SELECT group_name, until FROM player_groups WHERE tenant = $1 AND player = $2`, tenant, player).Scan(&m.Group, &until)
	if errors.Is(err, pgx.ErrNoRows) {
		return none, nil
	}
	if err != nil {
		return groups.Member{}, fmt.Errorf("groups pgstore: get: %w", err)
	}
	if until != nil {
		m.Until = until.UTC()
	}
	if m.At(s.now()) == "" {
		return none, nil
	}
	return m, nil
}

// Prune implements groups.Store. It leaves out rows that a Set is changing.
func (s *Store) Prune(ctx context.Context, now time.Time) (int64, error) {
	tag, err := s.db.Exec(ctx, `WITH ended AS MATERIALIZED (
		SELECT tenant, player FROM player_groups WHERE until <= $1 FOR UPDATE SKIP LOCKED)
		DELETE FROM player_groups g USING ended WHERE g.tenant = ended.tenant AND g.player = ended.player`, now)
	if err != nil {
		return 0, fmt.Errorf("groups pgstore: prune: %w", err)
	}
	return tag.RowsAffected(), nil
}
