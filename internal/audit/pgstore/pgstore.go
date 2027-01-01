// Package pgstore keeps audit events in Postgres so the activity feed survives restarts and
// covers every gateway replica.
package pgstore

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
)

// Schema is idempotent, so Migrate can run on every start.
const Schema = `
CREATE TABLE IF NOT EXISTS audit_events (
  id        bigserial PRIMARY KEY,
  tenant    text NOT NULL,
  player    text NOT NULL,
  tool      text NOT NULL,
  tier      text NOT NULL,
  outcome   text NOT NULL,
  code      text NOT NULL,
  args_sha  text NOT NULL,
  time      timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS audit_events_player ON audit_events (tenant, player, id DESC);
CREATE INDEX IF NOT EXISTS audit_events_tenant ON audit_events (tenant, id DESC);
CREATE INDEX IF NOT EXISTS audit_events_time ON audit_events (time);
`

// recordTimeout bounds one INSERT so a slow database cannot hold up the call path.
const recordTimeout = 2 * time.Second

// pruneBatch is how many rows Prune deletes at a time, and pruneRest its shortest pause between two
// portions. An hour at 100 calls per second is 36 portions, about 3 seconds.
const (
	pruneBatch = 10_000
	pruneRest  = 50 * time.Millisecond
)

// Store implements audit.Store on Postgres.
type Store struct {
	db *pgxpool.Pool
	// OnError, if set, receives failed inserts. Auditor.Record has no error return, so this is
	// how the caller learns an event was lost. The error text holds no event data.
	OnError func(error)
}

// New builds a Store.
func New(db *pgxpool.Pool) *Store { return &Store{db: db} }

// Migrate creates the schema if it is missing.
func (s *Store) Migrate(ctx context.Context) error {
	if _, err := s.db.Exec(ctx, Schema); err != nil {
		return fmt.Errorf("audit pgstore: migrate: %w", err)
	}
	return nil
}

// Record implements audit.Auditor with one INSERT. It uses its own short deadline and never
// panics; a failure goes to OnError.
func (s *Store) Record(ctx context.Context, e audit.Event) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	_, err := s.db.Exec(ctx, `INSERT INTO audit_events (tenant, player, tool, tier, outcome, code, args_sha, time)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		columns(e)...)
	if err != nil && s.OnError != nil {
		s.OnError(fmt.Errorf("audit pgstore: record: %w", err))
	}
}

// columns are the values of one row. Text that Postgres would refuse (invalid UTF-8, NUL) loses those
// bytes, so that the event is kept.
func columns(e audit.Event) []any {
	text := func(s string) string { return strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "") }
	return []any{text(e.Tenant), text(e.Player), text(e.Tool), text(e.Tier), text(e.Outcome), text(e.Code), text(e.ArgsSHA), e.Time.UTC()}
}

// refused reports whether Postgres did not take the data itself (classes 22, data exception, and 23,
// integrity constraint violation).
func refused(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && (strings.HasPrefix(pe.Code, "22") || strings.HasPrefix(pe.Code, "23"))
}

// WriteBatch implements audit.BatchWriter. It writes every event with one COPY, which is one
// transaction and one WAL flush for the whole batch. Either all of the events are written or none
// are; the caller decides what a failure means.
func (s *Store) WriteBatch(ctx context.Context, events []audit.Event) error {
	if len(events) == 0 {
		return nil
	}
	rows := make([][]any, len(events))
	for i, e := range events {
		rows[i] = columns(e)
	}
	_, err := s.db.CopyFrom(ctx, pgx.Identifier{"audit_events"},
		[]string{"tenant", "player", "tool", "tier", "outcome", "code", "args_sha", "time"}, pgx.CopyFromRows(rows))
	if refused(err) {
		return fmt.Errorf("audit pgstore: write batch: %w: %w", audit.ErrRejected, err)
	}
	if err != nil {
		return fmt.Errorf("audit pgstore: write batch: %w", err)
	}
	return nil
}

// Query implements audit.Store.
func (s *Store) Query(ctx context.Context, q audit.Query) ([]audit.Stored, error) {
	where := []string{"tenant = $1"}
	args := []any{q.Tenant}
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, strings.Replace(cond, "?", "$"+strconv.Itoa(len(args)), 1))
	}
	if q.Player != "" {
		add("player = ?", q.Player)
	}
	if q.Tool != "" {
		add("tool = ?", q.Tool)
	}
	if q.Outcome != "" {
		add("outcome = ?", q.Outcome)
	}
	if !q.Since.IsZero() {
		add("time >= ?", q.Since.UTC())
	}
	if q.Before != 0 {
		add("id < ?", q.Before)
	}
	args = append(args, q.Clamp())
	rows, err := s.db.Query(ctx, `SELECT id, tenant, player, tool, tier, outcome, code, args_sha, time
		FROM audit_events WHERE `+strings.Join(where, " AND ")+
		` ORDER BY id DESC LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, fmt.Errorf("audit pgstore: query: %w", err)
	}
	defer rows.Close()
	out := []audit.Stored{}
	for rows.Next() {
		var e audit.Stored
		if err := rows.Scan(&e.ID, &e.Tenant, &e.Player, &e.Tool, &e.Tier, &e.Outcome, &e.Code, &e.ArgsSHA, &e.Time); err != nil {
			return nil, fmt.Errorf("audit pgstore: query: %w", err)
		}
		e.Time = e.Time.UTC()
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("audit pgstore: query: %w", err)
	}
	return out, nil
}

// outcomeCounts are the columns of audit.Counts.
const outcomeCounts = `count(*) FILTER (WHERE outcome = 'ok'), count(*) FILTER (WHERE outcome = 'denied'),
		count(*) FILTER (WHERE outcome NOT IN ('ok', 'denied'))`

// ActivePlayers implements audit.Store.
func (s *Store) ActivePlayers(ctx context.Context, tenant string, since time.Time, limit int) ([]audit.PlayerActivity, error) {
	rows, err := s.db.Query(ctx, `SELECT player, max(time), `+outcomeCounts+`, array_agg(DISTINCT tool)
		FROM audit_events WHERE tenant = $1 AND time >= $2 AND tier <> ALL($3)
		GROUP BY player ORDER BY max(time) DESC, player LIMIT $4`, tenant, since.UTC(), audit.NotCalls, limit)
	if err != nil {
		return nil, fmt.Errorf("audit pgstore: active players: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (audit.PlayerActivity, error) {
		var p audit.PlayerActivity
		err := row.Scan(&p.Player, &p.LastSeen, &p.OK, &p.Denied, &p.Error, &p.Tools)
		p.LastSeen = p.LastSeen.UTC()
		slices.Sort(p.Tools) // the database may sort by another collation
		return p, err
	})
	if err != nil {
		return nil, fmt.Errorf("audit pgstore: active players: %w", err)
	}
	return out, nil
}

// Usage implements audit.Store. It groups by player first and counts the groups: over a day at 100
// calls per second that took 2 seconds, where count(DISTINCT player) sorted every row and took 18.
func (s *Store) Usage(ctx context.Context, tenant string, since time.Time) ([]audit.ToolUsage, error) {
	rows, err := s.db.Query(ctx, `SELECT tool, sum(ok)::bigint, sum(denied)::bigint, sum(error)::bigint, count(*)
		FROM (SELECT tool, count(*), `+outcomeCounts+`
			FROM audit_events WHERE tenant = $1 AND time >= $2 AND tier <> ALL($3)
			GROUP BY tool, player) AS per_player (tool, calls, ok, denied, error)
		GROUP BY tool ORDER BY sum(calls) DESC, tool`, tenant, since.UTC(), audit.NotCalls)
	if err != nil {
		return nil, fmt.Errorf("audit pgstore: usage: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (audit.ToolUsage, error) {
		var u audit.ToolUsage
		err := row.Scan(&u.Tool, &u.OK, &u.Denied, &u.Error, &u.Players)
		return u, err
	})
	if err != nil {
		return nil, fmt.Errorf("audit pgstore: usage: %w", err)
	}
	return out, nil
}

// Prune implements audit.Store. It deletes the oldest rows first, in portions of pruneBatch, each
// in its own transaction, and rests after each for as long as it took (at least pruneRest). One
// DELETE for days of rows kept the disk so busy that inserts ran into recordTimeout and their
// events were lost (docs/design/audit-partitioning.md). Replicas that prune at the same moment skip
// each other's rows. When it fails or ctx ends, the count holds what was deleted until then, and
// the next prune goes on from there.
func (s *Store) Prune(ctx context.Context, before time.Time) (int64, error) {
	// Each portion starts at the newest time of the one before. Starting from the oldest again would
	// read past every index entry deleted so far, because only vacuum removes those.
	var from *time.Time
	for total := int64(0); ; {
		began := time.Now()
		var n int64
		var last *time.Time
		err := s.db.QueryRow(ctx, `WITH gone AS (
			DELETE FROM audit_events WHERE ctid = ANY (ARRAY(
				SELECT ctid FROM audit_events WHERE time < $1 AND time >= coalesce($2::timestamptz, '-infinity')
				ORDER BY time LIMIT $3 FOR UPDATE SKIP LOCKED))
			RETURNING time)
			SELECT count(*), max(time) FROM gone`, before.UTC(), from, pruneBatch).Scan(&n, &last)
		if err != nil {
			return total, fmt.Errorf("audit pgstore: prune: %w", err)
		}
		total += n
		if n < pruneBatch {
			return total, nil
		}
		from = last
		select {
		case <-ctx.Done():
			return total, fmt.Errorf("audit pgstore: prune: %w", ctx.Err())
		case <-time.After(max(time.Since(began), pruneRest)):
		}
	}
}

// Calls implements audit.Store. It walks the index on time and sends the rows as it goes, so it needs
// next to no memory and no temporary files, however many calls there are. Sorted by player, 3.1 million
// calls took 150 MB on disk (docs/design/portal-next-contracts.md).
func (s *Store) Calls(ctx context.Context, tenant string, tools []string, from, to time.Time, each func(audit.Call) bool) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return fmt.Errorf("audit pgstore: calls: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, callsSettings); err != nil {
		return fmt.Errorf("audit pgstore: calls: %w", err)
	}
	rows, err := tx.Query(ctx, callsQuery, tenant, from.UTC(), to.UTC(), tools, audit.NotCalls)
	if err != nil {
		return fmt.Errorf("audit pgstore: calls: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var c audit.Call
		if err := rows.Scan(&c.Player, &c.Tool, &c.Outcome, &c.Code, &c.Time); err != nil {
			return fmt.Errorf("audit pgstore: calls: %w", err)
		}
		c.Time = c.Time.UTC()
		if !each(c) {
			// Closing the rows would read all that are left. This gives up the connection instead, and
			// the pool opens another one when it needs it.
			cancel()
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("audit pgstore: calls: %w", err)
	}
	return nil
}

const callsSettings = `SET LOCAL enable_sort = off; SET LOCAL max_parallel_workers_per_gather = 0`

const callsQuery = `SELECT player, tool, outcome, code, time FROM audit_events
	WHERE tenant = $1 AND time >= $2 AND time < $3 AND tool = ANY($4) AND tier <> ALL($5)
	ORDER BY time, id`

// agentPlayersQuery compares and sorts players by their bytes. The index on (tenant, player) has another
// collation, so Postgres cannot walk it. That is wanted: it reads every call of a player from another page of
// the table, which took 41 seconds for 1,000 players with 500 calls each. Over the index on time, a day of
// 333,000 events took 0.3 seconds, and 10 million events took 2 seconds.
const agentPlayersQuery = `SELECT player, min(time), max(time), count(*) FROM audit_events
	WHERE tenant = $1 AND player COLLATE "C" > $2 AND time >= $3 AND time < $4 AND outcome = 'ok' AND tier <> ALL($5)
	GROUP BY player ORDER BY player COLLATE "C" LIMIT $6`

// AgentPlayers implements audit.Store.
func (s *Store) AgentPlayers(ctx context.Context, tenant, after string, from, to time.Time, limit int) ([]audit.AgentPlayer, error) {
	rows, err := s.db.Query(ctx, agentPlayersQuery, tenant, after, from.UTC(), to.UTC(), audit.NotCalls, limit)
	if err != nil {
		return nil, fmt.Errorf("audit pgstore: agent players: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (audit.AgentPlayer, error) {
		var p audit.AgentPlayer
		err := row.Scan(&p.Player, &p.First, &p.Last, &p.Calls)
		p.First, p.Last = p.First.UTC(), p.Last.UTC()
		return p, err
	})
	if err != nil {
		return nil, fmt.Errorf("audit pgstore: agent players: %w", err)
	}
	return out, nil
}

// oldestQuery looks at the events that were written first, a few more than one because replicas write their
// batches out of order. tenant <= $1 and the order make it walk the index on tenant. With tenant = $1 alone,
// Postgres walked all 10 million events of another tenant to find that this one has none.
const oldestQuery = `SELECT min(time) FROM (
	SELECT tenant, time FROM audit_events WHERE tenant <= $1 ORDER BY tenant DESC, id LIMIT 1000) AS written_first
	WHERE tenant = $1`

// Oldest implements audit.Store.
func (s *Store) Oldest(ctx context.Context, tenant string) (time.Time, error) {
	var oldest *time.Time
	if err := s.db.QueryRow(ctx, oldestQuery, tenant).Scan(&oldest); err != nil {
		return time.Time{}, fmt.Errorf("audit pgstore: oldest: %w", err)
	}
	if oldest == nil {
		return time.Time{}, nil
	}
	return oldest.UTC(), nil
}
