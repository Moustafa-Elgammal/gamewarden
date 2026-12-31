package pgswitch_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy/pgswitch"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy/policytest"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy/redisstore"
)

var (
	ctx  = context.Background()
	stop = policy.Switch{Tenant: "t", Tool: "sell"}
	sell = core.Tool{Name: "sell", Tier: core.TierMedium}
	p1   = core.Principal{TenantID: "t", PlayerID: "p1"}
)

func random() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "t_" + hex.EncodeToString(b)
}

// These tests need a real Postgres and a real Redis: docker compose run --rm dev starts both. Without them
// they skip. Each test gets a schema and a key prefix of its own.
func postgres(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("GAMEWARDEN_TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("GAMEWARDEN_TEST_POSTGRES_URL not set; run through docker compose run --rm dev")
	}
	admin, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	schema := random()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
		admin.Close()
	})
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := pgswitch.New(pool, "t").Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return pool
}

func redisClient(t *testing.T) *redis.Client {
	t.Helper()
	addr := os.Getenv("GAMEWARDEN_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("GAMEWARDEN_TEST_REDIS_ADDR not set; run through docker compose run --rm dev")
	}
	c := redis.NewClient(&redis.Options{Addr: addr})
	t.Cleanup(func() { _ = c.Close() })
	return c
}

type rig struct {
	db     *pgxpool.Pool
	rdb    *redis.Client
	prefix string
}

func newRig(t *testing.T) *rig {
	r := &rig{postgres(t), redisClient(t), "test:" + random() + ":"}
	t.Cleanup(r.loseRedis)
	return r
}

func (r *rig) loseRedis() {
	it := r.rdb.Scan(ctx, 0, r.prefix+"*", 200).Iterator()
	for k := range it.Vals(ctx) {
		_ = r.rdb.Del(ctx, k).Err()
	}
}

// replica is a gateway of this version that has just started.
func (r *rig) replica(t *testing.T, tenant string) *redisstore.Store {
	t.Helper()
	s := r.earlier()
	s.RecordSwitches(pgswitch.New(r.db, tenant))
	if err := s.SyncSwitches(ctx); err != nil {
		t.Fatal(err)
	}
	return s
}

// earlier is a gateway of a version that keeps switches in Redis only.
func (r *rig) earlier() *redisstore.Store {
	return redisstore.New(r.rdb, r.prefix, policy.DefaultLimits, nil)
}

func set(t *testing.T, s policy.Switchboard, on bool) {
	t.Helper()
	if err := s.SetSwitch(ctx, stop, on); err != nil {
		t.Fatal(err)
	}
}

func code(t *testing.T, s policy.Policy, p core.Principal) string {
	t.Helper()
	d, err := s.Admit(ctx, p, sell)
	if err != nil {
		t.Fatal(err)
	}
	return d.Code
}

// Both stores keep the whole policy contract with a record.
func TestContractWithARecord(t *testing.T) {
	db := postgres(t)
	with := func(s policytest.Store) policytest.Store {
		if _, err := db.Exec(ctx, "DELETE FROM kill_switches"); err != nil {
			t.Fatal(err)
		}
		s.(policy.SwitchSyncer).RecordSwitches(pgswitch.New(db, "t"))
		return s
	}
	t.Run("memory", func(t *testing.T) {
		policytest.Run(t, func(_ *testing.T, l policy.Limits, now func() time.Time) policytest.Store {
			return with(policy.NewMemory(l, now))
		})
	})
	t.Run("redis", func(t *testing.T) {
		policytest.Run(t, func(t *testing.T, l policy.Limits, now func() time.Time) policytest.Store {
			r := &rig{db, redisClient(t), "test:" + random() + ":"}
			t.Cleanup(r.loseRedis)
			return with(redisstore.New(r.rdb, r.prefix, l, now))
		})
	})
}

func TestSwitchesOutliveRedis(t *testing.T) {
	tests := []struct {
		name string
		do   func(t *testing.T, r *rig) policy.Policy // returns the store that takes the next call
		want string
	}{
		{"redis loses its data", func(t *testing.T, r *rig) policy.Policy {
			a := r.replica(t, "t")
			set(t, a, true)
			r.loseRedis()
			return a
		}, "switched_off"},
		{"another replica set it", func(t *testing.T, r *rig) policy.Policy {
			a, b := r.replica(t, "t"), r.replica(t, "t")
			set(t, a, true)
			r.loseRedis()
			return b
		}, "switched_off"},
		{"a new replica finds an empty redis", func(t *testing.T, r *rig) policy.Policy {
			set(t, r.replica(t, "t"), true)
			r.loseRedis()
			return r.replica(t, "t")
		}, "switched_off"},
		{"turned off again before the loss", func(t *testing.T, r *rig) policy.Policy {
			a := r.replica(t, "t")
			set(t, a, true)
			set(t, a, false)
			r.loseRedis()
			return a
		}, ""},
		{"set by an earlier version before the upgrade", func(t *testing.T, r *rig) policy.Policy {
			set(t, r.earlier(), true)
			a := r.replica(t, "t")
			r.loseRedis()
			return a
		}, "switched_off"},
		{"set by an earlier version during the upgrade", func(t *testing.T, r *rig) policy.Policy {
			a := r.replica(t, "t")
			set(t, r.earlier(), true)
			if err := a.SyncSwitches(ctx); err != nil { // the loop of main
				t.Fatal(err)
			}
			r.loseRedis()
			return a
		}, "switched_off"},
		{"an earlier version writes to a redis that lost its data", func(t *testing.T, r *rig) policy.Policy {
			a := r.replica(t, "t")
			set(t, a, true)
			r.loseRedis()
			_ = r.earlier().SetSwitch(ctx, policy.Switch{Tenant: "t", Tool: "other"}, true)
			return a
		}, "switched_off"},
		{"an earlier version honors one of this version", func(t *testing.T, r *rig) policy.Policy {
			set(t, r.replica(t, "t"), true)
			return r.earlier()
		}, "switched_off"},
		{"redis comes back with an old copy", func(t *testing.T, r *rig) policy.Policy {
			a := r.replica(t, "t")
			set(t, a, true)
			set(t, r.earlier(), false) // only in Redis, as when a failover loses the last write
			if err := a.SyncSwitches(ctx); err != nil {
				t.Fatal(err)
			}
			return a
		}, "switched_off"},
		{"another game on the same redis comes back first", func(t *testing.T, r *rig) policy.Policy {
			a, b := r.replica(t, "t"), r.replica(t, "other")
			set(t, a, true)
			r.loseRedis()
			if d, err := b.Admit(ctx, core.Principal{TenantID: "other", PlayerID: "p"}, sell); err != nil || !d.Allowed {
				t.Fatalf("the other game = %+v, %v", d, err)
			}
			return a
		}, "switched_off"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			if got := code(t, tc.do(t, r), p1); got != tc.want {
				t.Fatalf("code = %q, want %q", got, tc.want)
			}
		})
	}
}

// A lost set is noticed by Reserve too, and by the list of switches.
func TestReserveAndTheListNoticeALoss(t *testing.T) {
	r := newRig(t)
	a := r.replica(t, "t")
	set(t, a, true)
	r.loseRedis()
	if got, err := a.Switches(ctx); err != nil || !slices.Equal(got, []policy.Switch{stop}) {
		t.Fatalf("list = %+v, %v", got, err)
	}
	r.loseRedis()
	if _, d, err := a.Reserve(ctx, p1, sell, 0); err != nil || d.Code != "switched_off" {
		t.Fatalf("reserve = %+v, %v", d, err)
	}
}

// While the switches cannot be restored nothing passes. While Redis still has them, calls go on.
func TestRecordDown(t *testing.T) {
	r := newRig(t)
	a := r.replica(t, "t")
	r.db.Close()
	if got := code(t, a, p1); got != "" {
		t.Fatalf("Redis has the switches, code = %q", got)
	}
	if err := a.SetSwitch(ctx, stop, true); err == nil {
		t.Fatal("a switch that is not recorded must be an error")
	}
	r.loseRedis()
	if d, err := a.Admit(ctx, p1, sell); err == nil {
		t.Fatalf("admitted without knowing the switches: %+v", d)
	}
}

// With the in-process policy store a restart keeps the switches, and other processes follow.
func TestMemoryWithARecord(t *testing.T) {
	db := postgres(t)
	start := func() *policy.Memory {
		m := policy.NewMemory(policy.DefaultLimits, nil)
		m.RecordSwitches(pgswitch.New(db, "t"))
		if err := m.SyncSwitches(ctx); err != nil {
			t.Fatal(err)
		}
		return m
	}
	a := start()
	set(t, a, true)
	b := start()
	if got := code(t, b, p1); got != "switched_off" {
		t.Fatalf("after a restart code = %q", got)
	}
	set(t, a, false)
	if err := b.SyncSwitches(ctx); err != nil {
		t.Fatal(err)
	}
	if got := code(t, b, p1); got != "" {
		t.Fatalf("turned off elsewhere, code = %q", got)
	}
}

func TestUpdatesTakeTurnsAndFailWhole(t *testing.T) {
	db := postgres(t)
	rec := pgswitch.New(db, "t")
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			sw := policy.Switch{Tenant: "t", Player: strconv.Itoa(i)}
			if err := rec.Update(ctx, func(on []policy.Switch) ([]policy.Switch, error) { return policy.WithSwitch(on, sw, true), nil }); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	boom := errors.New("boom")
	if err := rec.Update(ctx, func([]policy.Switch) ([]policy.Switch, error) { return nil, boom }); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	_ = rec.Update(ctx, func(on []policy.Switch) ([]policy.Switch, error) {
		if len(on) != 20 {
			t.Errorf("%d switches, want 20", len(on))
		}
		return on, nil
	})
}
