// Package pgstore keeps the daily economy totals in Postgres, summed up over every gateway replica.
package pgstore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Moustafa-Elgammal/gamewarden/internal/economy"
)

// Schema is idempotent, so Migrate can run on every start.
//
// economy_writers has one small row for each run of a gateway: the number of the last batch it wrote.
const Schema = `
CREATE TABLE IF NOT EXISTS economy_daily (
  tenant        text NOT NULL,
  day           date NOT NULL,
  tool          text NOT NULL,
  unit          text NOT NULL,
  flow          text NOT NULL,
  calls         bigint NOT NULL,
  total         bigint NOT NULL,
  unknown_calls bigint NOT NULL,
  unmeasured    bigint NOT NULL,
  PRIMARY KEY (tenant, day, tool, unit, flow)
);
CREATE TABLE IF NOT EXISTS economy_writers (
  writer text PRIMARY KEY,
  seq    bigint NOT NULL,
  at     timestamptz NOT NULL
);
`

// forgetWriters is how long a writer's number is kept after its last batch. A batch is sent again within
// seconds, so this only has to be longer than any outage in which a gateway goes on running.
const forgetWriters = 30 * 24 * time.Hour

// Store implements economy.Store and economy.Writer.
type Store struct{ db *pgxpool.Pool }

// New builds a Store.
func New(db *pgxpool.Pool) *Store { return &Store{db: db} }

// Migrate creates the schema if it is missing.
func (s *Store) Migrate(ctx context.Context) error {
	if _, err := s.db.Exec(ctx, Schema); err != nil {
		return fmt.Errorf("economy pgstore: migrate: %w", err)
	}
	return nil
}

// addRows adds the rows of the arrays. Sums go through numeric, because bigint fails when it is full. It is
// one statement, so all of it happens or nothing.
const addRows = `INSERT INTO economy_daily AS d (tenant, day, tool, unit, flow, calls, total, unknown_calls, unmeasured)
	SELECT n.tenant, n.day::date, n.tool, n.unit, n.flow, n.calls, n.total, n.unknown_calls, n.unmeasured
	FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::text[], $6::bigint[], $7::bigint[], $8::bigint[], $9::bigint[])
		AS n (tenant, day, tool, unit, flow, calls, total, unknown_calls, unmeasured)
	%s
	ORDER BY 1, 2, 3, 4, 5
	ON CONFLICT (tenant, day, tool, unit, flow) DO UPDATE SET
		calls         = least(d.calls::numeric + excluded.calls, 9223372036854775807)::bigint,
		total         = least(d.total::numeric + excluded.total, 9223372036854775807)::bigint,
		unknown_calls = least(d.unknown_calls::numeric + excluded.unknown_calls, 9223372036854775807)::bigint,
		unmeasured    = least(d.unmeasured::numeric + excluded.unmeasured, 9223372036854775807)::bigint`

var (
	addQuery = fmt.Sprintf(addRows, "")
	// A second try of a batch waits here for the first one, when that still runs, and then finds its number.
	addOnceQuery = `WITH is_new AS (
		INSERT INTO economy_writers AS w (writer, seq, at) VALUES ($10, $11, now())
		ON CONFLICT (writer) DO UPDATE SET seq = excluded.seq, at = excluded.at WHERE w.seq < excluded.seq
		RETURNING 1)
	` + fmt.Sprintf(addRows, "WHERE EXISTS (SELECT 1 FROM is_new)")
)

// Add implements economy.Store.
func (s *Store) Add(ctx context.Context, rows []economy.Row) error { return s.add(ctx, addQuery, rows) }

// AddOnce implements economy.Writer.
func (s *Store) AddOnce(ctx context.Context, writer string, seq int64, rows []economy.Row) error {
	return s.add(ctx, addOnceQuery, rows, writer, seq)
}

func (s *Store) add(ctx context.Context, query string, rows []economy.Row, more ...any) error {
	rows, err := economy.Merge(rows) // one statement cannot change a row twice
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	var text [5][]string
	var nums [4][]int64
	for _, r := range rows {
		for i, v := range []string{r.Tenant, r.Day, r.Tool, r.Unit, r.Flow} {
			text[i] = append(text[i], v)
		}
		for i, v := range []int64{r.Calls, r.Total, r.UnknownCalls, r.Unmeasured} {
			nums[i] = append(nums[i], v)
		}
	}
	args := append([]any{text[0], text[1], text[2], text[3], text[4], nums[0], nums[1], nums[2], nums[3]}, more...)
	if _, err := s.db.Exec(ctx, query, args...); err != nil {
		if refused(err) {
			return fmt.Errorf("economy pgstore: add: %w: %w", economy.ErrRejected, err)
		}
		return fmt.Errorf("economy pgstore: add: %w", err)
	}
	return nil
}

// refused reports whether Postgres did not take the data itself (classes 22, data exception, and 23,
// integrity constraint violation).
func refused(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && (strings.HasPrefix(pe.Code, "22") || strings.HasPrefix(pe.Code, "23"))
}

// Days implements economy.Store. The names sort by their bytes, as in Go, whatever the database sorts by.
func (s *Store) Days(ctx context.Context, tenant, from, to string) ([]economy.Row, error) {
	if err := errors.Join(economy.CheckDay(from), economy.CheckDay(to)); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, `SELECT tenant, tool, unit, flow, to_char(day, 'YYYY-MM-DD'), calls, total, unknown_calls, unmeasured
		FROM economy_daily WHERE tenant = $1 AND day >= $2::text::date AND day <= $3::text::date
		ORDER BY day, tool COLLATE "C", unit COLLATE "C", flow COLLATE "C"`, tenant, from, to)
	if err != nil {
		return nil, fmt.Errorf("economy pgstore: days: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (r economy.Row, err error) {
		err = row.Scan(&r.Tenant, &r.Tool, &r.Unit, &r.Flow, &r.Day, &r.Calls, &r.Total, &r.UnknownCalls, &r.Unmeasured)
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("economy pgstore: days: %w", err)
	}
	return out, nil
}

// Prune implements economy.Store. It also forgets writers that ended long ago, which are not counted.
func (s *Store) Prune(ctx context.Context, before string) (int64, error) {
	if err := economy.CheckDay(before); err != nil {
		return 0, err
	}
	tag, err := s.db.Exec(ctx, `DELETE FROM economy_daily WHERE day < $1::text::date`, before)
	if err != nil {
		return 0, fmt.Errorf("economy pgstore: prune: %w", err)
	}
	if _, err := s.db.Exec(ctx, `DELETE FROM economy_writers WHERE at < now() - $1::interval`, forgetWriters); err != nil {
		return tag.RowsAffected(), fmt.Errorf("economy pgstore: prune writers: %w", err)
	}
	return tag.RowsAffected(), nil
}
