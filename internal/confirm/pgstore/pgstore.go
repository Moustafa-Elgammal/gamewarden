// Package pgstore keeps confirmations in Postgres so approvals survive restarts
// and are shared by every gateway replica.
//
// Atomicity comes from the database, not from locks in Go:
//   - claiming is one UPDATE ... WHERE state = 'approved', so concurrent callers
//     cannot both win;
//   - a partial unique index allows only one live confirmation per
//     (tenant, player, tool, arguments), so concurrent first calls share one row.
//
// Time comes from the caller's clock so tests control expiry. Replicas need
// reasonably synchronized clocks.
package pgstore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Moustafa-Elgammal/gamewarden/internal/confirm"
	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
)

// Schema creates the table and the index that keeps one live confirmation per call.
// It is idempotent, so Migrate can run on every start. Columns added after the first
// release come as ADD COLUMN IF NOT EXISTS, so an existing table is upgraded in place.
const Schema = `
CREATE TABLE IF NOT EXISTS confirmations (
  id         text PRIMARY KEY,
  tenant     text NOT NULL,
  player     text NOT NULL,
  tool       text NOT NULL,
  args_sha   text NOT NULL,
  state      text NOT NULL CHECK (state IN ('pending','approved','claimed','consumed','denied','expired')),
  created_at timestamptz NOT NULL,
  expires_at timestamptz NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS confirmations_one_live
  ON confirmations (tenant, player, tool, args_sha)
  WHERE state IN ('pending','approved','claimed','denied');
CREATE INDEX IF NOT EXISTS confirmations_player_pending
  ON confirmations (tenant, player, created_at)
  WHERE state = 'pending';
-- W3C traceparents for span links, NULL unless tracing recorded the span.
ALTER TABLE confirmations ADD COLUMN IF NOT EXISTS ask_trace text;
ALTER TABLE confirmations ADD COLUMN IF NOT EXISTS decision_trace text;
`

// Store implements confirm.Store on Postgres.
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
		return fmt.Errorf("pgstore: migrate: %w", err)
	}
	return nil
}

// live states are the ones the unique index covers.
const liveStates = `('pending','approved','claimed','denied')`

// traces selects the two traceparents, "" for NULL.
const traces = `COALESCE(ask_trace, ''), COALESCE(decision_trace, '')`

// columns selects a whole confirmation, in the order scan reads it.
const columns = `id, tenant, player, tool, args_sha, state, created_at, expires_at, ` + traces

func scan(row pgx.Row) (confirm.Confirmation, error) {
	var c confirm.Confirmation
	var state string
	err := row.Scan(&c.ID, &c.Tenant, &c.Player, &c.Tool, &c.ArgsSHA, &state, &c.CreatedAt, &c.ExpiresAt, &c.AskTrace, &c.DecisionTrace)
	c.State = confirm.State(state)
	return c, err
}

// Gate implements confirm.Store.
func (s *Store) Gate(ctx context.Context, p core.Principal, tool, argsSHA, askTrace string) (confirm.Gate, error) {
	now := s.now()
	// Retire expired rows for this call first, so the unique index frees up.
	if _, err := s.db.Exec(ctx, `UPDATE confirmations SET state = 'expired'
		WHERE tenant = $1 AND player = $2 AND tool = $3 AND args_sha = $4
		  AND state IN `+liveStates+` AND expires_at <= $5`,
		p.TenantID, p.PlayerID, tool, argsSHA, now); err != nil {
		return confirm.Gate{}, fmt.Errorf("pgstore: expire: %w", err)
	}

	// A concurrent Approve can slip between our steps, so retry a few times.
	for attempt := 0; attempt < 4; attempt++ {
		var id, ask, decision string
		var exp time.Time

		// 1. Claim an approval. One UPDATE: exactly one concurrent caller gets the row.
		err := s.db.QueryRow(ctx, `UPDATE confirmations SET state = 'claimed'
			WHERE tenant = $1 AND player = $2 AND tool = $3 AND args_sha = $4 AND state = 'approved'
			RETURNING id, expires_at, `+traces, p.TenantID, p.PlayerID, tool, argsSHA).Scan(&id, &exp, &ask, &decision)
		if err == nil {
			return confirm.Gate{Status: confirm.StatusClaimed, ID: id, ExpiresAt: exp, AskTrace: ask, DecisionTrace: decision}, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return confirm.Gate{}, fmt.Errorf("pgstore: claim: %w", err)
		}

		// 2. Create a pending one. The unique index makes concurrent creators share a row.
		newID := confirm.NewID()
		err = s.db.QueryRow(ctx, `INSERT INTO confirmations (id, tenant, player, tool, args_sha, state, created_at, expires_at, ask_trace)
			VALUES ($1, $2, $3, $4, $5, 'pending', $6, $7, NULLIF($8, ''))
			ON CONFLICT (tenant, player, tool, args_sha) WHERE state IN `+liveStates+` DO NOTHING
			RETURNING id, expires_at, `+traces,
			newID, p.TenantID, p.PlayerID, tool, argsSHA, now, now.Add(confirm.TTL), askTrace).Scan(&id, &exp, &ask, &decision)
		if err == nil {
			return confirm.Gate{Status: confirm.StatusCreated, ID: id, ExpiresAt: exp, AskTrace: ask, DecisionTrace: decision}, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return confirm.Gate{}, fmt.Errorf("pgstore: create: %w", err)
		}

		// 3. Someone else's live row exists: report it.
		var state string
		err = s.db.QueryRow(ctx, `SELECT id, state, expires_at, `+traces+` FROM confirmations
			WHERE tenant = $1 AND player = $2 AND tool = $3 AND args_sha = $4 AND state IN `+liveStates,
			p.TenantID, p.PlayerID, tool, argsSHA).Scan(&id, &state, &exp, &ask, &decision)
		if errors.Is(err, pgx.ErrNoRows) {
			continue // it was settled or expired in between
		}
		if err != nil {
			return confirm.Gate{}, fmt.Errorf("pgstore: lookup: %w", err)
		}
		g := confirm.Gate{ID: id, ExpiresAt: exp, AskTrace: ask, DecisionTrace: decision}
		switch confirm.State(state) {
		case confirm.StateApproved:
			continue // approved just now: go back and claim it
		case confirm.StateClaimed:
			g.Status = confirm.StatusInUse
		case confirm.StateDenied:
			g.Status = confirm.StatusDenied
		default:
			g.Status = confirm.StatusPending
		}
		return g, nil
	}
	return confirm.Gate{}, errors.New("pgstore: gate: too much contention, try again")
}

// Settle implements confirm.Store.
func (s *Store) Settle(ctx context.Context, id string, ok bool) error {
	next := "approved"
	if ok {
		next = "consumed"
	}
	if _, err := s.db.Exec(ctx, `UPDATE confirmations SET state = $2 WHERE id = $1 AND state = 'claimed'`, id, next); err != nil {
		return fmt.Errorf("pgstore: settle: %w", err)
	}
	return nil
}

// decide moves a live confirmation owned by p from one of the from states to to, and
// records the deciding span. A confirmation already in to is success (and keeps the
// decision it has), any other live state is ErrState.
func (s *Store) decide(ctx context.Context, p core.Principal, id, decisionTrace, to string, from ...string) (confirm.Confirmation, error) {
	now := s.now()
	c, err := scan(s.db.QueryRow(ctx, `UPDATE confirmations SET state = $5, decision_trace = NULLIF($7, '')
		WHERE id = $1 AND tenant = $2 AND player = $3 AND expires_at > $4 AND state = ANY($6)
		RETURNING `+columns,
		id, p.TenantID, p.PlayerID, now, to, from, decisionTrace))
	if err == nil {
		c.Changed = true
		return c, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return confirm.Confirmation{}, fmt.Errorf("pgstore: %s: %w", to, err)
	}
	c, err = scan(s.db.QueryRow(ctx, `SELECT `+columns+` FROM confirmations
		WHERE id = $1 AND tenant = $2 AND player = $3 AND expires_at > $4`,
		id, p.TenantID, p.PlayerID, now))
	if errors.Is(err, pgx.ErrNoRows) {
		return confirm.Confirmation{}, confirm.ErrNotFound
	}
	if err != nil {
		return confirm.Confirmation{}, fmt.Errorf("pgstore: %s: %w", to, err)
	}
	if string(c.State) == to {
		return c, nil
	}
	return confirm.Confirmation{}, confirm.ErrState
}

// Approve implements confirm.Store.
func (s *Store) Approve(ctx context.Context, p core.Principal, id, decisionTrace string) (confirm.Confirmation, error) {
	return s.decide(ctx, p, id, decisionTrace, "approved", "pending")
}

// Deny implements confirm.Store.
func (s *Store) Deny(ctx context.Context, p core.Principal, id, decisionTrace string) (confirm.Confirmation, error) {
	return s.decide(ctx, p, id, decisionTrace, "denied", "pending", "approved")
}

// Pending implements confirm.Store.
func (s *Store) Pending(ctx context.Context, p core.Principal) ([]confirm.Confirmation, error) {
	rows, err := s.db.Query(ctx, `SELECT `+columns+`
		FROM confirmations WHERE tenant = $1 AND player = $2 AND state = 'pending' AND expires_at > $3
		ORDER BY created_at, id`, p.TenantID, p.PlayerID, s.now())
	if err != nil {
		return nil, fmt.Errorf("pgstore: pending: %w", err)
	}
	defer rows.Close()
	var out []confirm.Confirmation
	for rows.Next() {
		c, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("pgstore: pending: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("pgstore: pending: %w", err)
	}
	return out, nil
}
