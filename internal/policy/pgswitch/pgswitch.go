// Package pgswitch is the lasting record of kill switches, in Postgres. The policy store (Redis or
// memory) still answers every call. This is where it gets the switches from after it lost them.
package pgswitch

import (
	"context"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
)

// Schema is idempotent, so Migrate can run on every start.
const Schema = `
CREATE TABLE IF NOT EXISTS kill_switches (
  tenant text NOT NULL,
  tool   text NOT NULL,
  player text NOT NULL,
  PRIMARY KEY (tenant, tool, player)
);
`

// lockClass keeps these advisory locks apart from others in the database. The number has no meaning.
const lockClass = 47126

// Record implements policy.SwitchRecord for one tenant.
type Record struct {
	db     *pgxpool.Pool
	tenant string
}

// New builds the record of a tenant.
func New(db *pgxpool.Pool, tenant string) *Record { return &Record{db, tenant} }

// Migrate creates the schema if it is missing.
func (r *Record) Migrate(ctx context.Context) error {
	if _, err := r.db.Exec(ctx, Schema); err != nil {
		return fmt.Errorf("pgswitch: migrate: %w", err)
	}
	return nil
}

// Tenant implements policy.SwitchRecord.
func (r *Record) Tenant() string { return r.tenant }

// Update implements policy.SwitchRecord. A lock on the tenant makes replicas take turns, so what fn does to
// the policy store and what is recorded cannot cross with another change.
func (r *Record) Update(ctx context.Context, fn func([]policy.Switch) ([]policy.Switch, error)) error {
	err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, hashtext($2))`, lockClass, r.tenant); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT tool, player FROM kill_switches WHERE tenant = $1`, r.tenant)
		if err != nil {
			return err
		}
		had, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (policy.Switch, error) {
			sw := policy.Switch{Tenant: r.tenant}
			return sw, row.Scan(&sw.Tool, &sw.Player)
		})
		if err != nil {
			return err
		}
		want, err := fn(slices.Clone(had))
		if err != nil {
			return err
		}
		for _, sw := range had {
			if !slices.Contains(want, sw) {
				if _, err := tx.Exec(ctx, `DELETE FROM kill_switches WHERE tenant = $1 AND tool = $2 AND player = $3`, r.tenant, sw.Tool, sw.Player); err != nil {
					return err
				}
			}
		}
		for _, sw := range want {
			if !slices.Contains(had, sw) {
				if _, err := tx.Exec(ctx, `INSERT INTO kill_switches (tenant, tool, player) VALUES ($1, $2, $3)`, r.tenant, sw.Tool, sw.Player); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("pgswitch: %w", err)
	}
	return nil
}
