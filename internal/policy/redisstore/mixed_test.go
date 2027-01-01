package redisstore

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
)

// The scripts of v0.7.0, as that version runs them.
var v070Reserve = redis.NewScript(withSwitchCheck(6, 7, 8, 12, "KEYS[3]") + `
local now = tonumber(ARGV[1])
if ARGV[2] == '1' then
  local untilMs = tonumber(redis.call('GET', KEYS[2]) or '0')
  if now < untilMs then return {3, untilMs - now} end
end
local calls = tonumber(redis.call('HGET', KEYS[1], 'calls') or '0')
local amount = tonumber(redis.call('HGET', KEYS[1], 'amount') or '0')
local perCalls = tonumber(ARGV[3])
local perAmount = tonumber(ARGV[4])
local want = tonumber(ARGV[5])
if perCalls > 0 and calls + 1 > perCalls then return {4, perCalls} end
if perAmount > 0 and amount + want > perAmount then return {5, perAmount - amount} end
redis.call('HINCRBY', KEYS[1], 'calls', 1)
redis.call('HINCRBY', KEYS[1], 'amount', want)
redis.call('EXPIRE', KEYS[1], tonumber(ARGV[9]))
if ARGV[2] == '1' then redis.call('SET', KEYS[2], ARGV[10], 'PX', ARGV[11]) end
return {0}
`)

var v070Release = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 1 then
  redis.call('HINCRBY', KEYS[1], 'calls', -tonumber(ARGV[1]))
  redis.call('HINCRBY', KEYS[1], 'amount', -tonumber(ARGV[2]))
end
if ARGV[3] ~= '' and redis.call('GET', KEYS[2]) == ARGV[3] then redis.call('DEL', KEYS[2]) end
return 1
`)

// v070 is a replica of v0.7.0 that shares Redis with s.
type v070 struct{ *Store }

func (o v070) Reserve(ctx context.Context, p core.Principal, t core.Tool, amount int64) (policy.Reservation, int64, error) {
	now := o.now()
	pk := "{" + principalKey(p) + "}"
	r := policy.Reservation{Key: o.k("day", pk, t.Name, now.UTC().Format("2006-01-02")), CDKey: o.k("cd", pk, t.Name), Calls: 1, Amount: amount}
	res, err := v070Reserve.Run(ctx, o.rdb, []string{r.Key, r.CDKey, o.switchesKey()}, now.UnixMilli(), 0, t.Caps.PerDayCalls, t.Caps.PerDayAmount, amount,
		p.TenantID, t.Name, p.PlayerID, int64(dailyTTL.Seconds()), "", 1, "").Int64Slice()
	if err != nil {
		return r, 0, err
	}
	return r, res[0], nil
}

func (o v070) Release(ctx context.Context, r policy.Reservation) error {
	return v070Release.Run(ctx, o.rdb, []string{r.Key, r.CDKey}, r.Calls, r.Amount, r.Hold).Err()
}

// During a rolling update both versions serve the same players. Their limits stay exact, whoever claims and
// whoever gives back.
func TestMixedFleetKeepsTheLimitsOfPlayers(t *testing.T) {
	c := testClient(t)
	ctx := context.Background()
	refused := map[int64]int{}
	for seed := range uint64(10) {
		rnd := rand.New(rand.NewPCG(seed, 3)) //nolint:gosec // test data, not a secret
		now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
		s := New(c, uniquePrefix(t, c), policy.DefaultLimits, func() time.Time { return now })
		old := v070{s}
		tool := core.Tool{Name: "sell", Tier: core.TierMedium, Caps: core.Caps{PerDayCalls: 12, PerDayAmount: 100, AmountParam: "q"}}
		type claim struct {
			r   policy.Reservation
			old bool
			p   int
		}
		var open []claim
		calls, sums, newCalls := map[int]int{}, map[int]int64{}, int64(0)
		for range 120 {
			if len(open) > 0 && rnd.IntN(3) == 0 {
				i := rnd.IntN(len(open))
				o := open[i]
				open = append(open[:i], open[i+1:]...)
				err := error(nil)
				if o.old {
					err = old.Release(ctx, o.r)
					if o.r.Amount == 0 && err != nil && strings.Contains(err.Error(), "not an integer") {
						err = nil // that version on Redis 7.0 and earlier: the calls are right, and there is no amount
					}
				} else {
					err = s.Settle(ctx, o.r, false)
					newCalls--
				}
				if err != nil {
					t.Fatal(err)
				}
				calls[o.p]--
				sums[o.p] -= o.r.Amount
			}
			pn, amount, byOld := rnd.IntN(3), rnd.Int64N(20), rnd.IntN(2) == 0
			p := core.Principal{TenantID: "t", PlayerID: fmt.Sprint("p", pn)}
			want := int64(resOK)
			if calls[pn] >= 12 {
				want = resCallCap
			} else if sums[pn]+amount > 100 {
				want = resAmountCap
			}
			var r policy.Reservation
			var got int64
			var err error
			if byOld {
				r, got, err = old.Reserve(ctx, p, tool, amount)
			} else {
				var d policy.Decision
				r, d, err = s.Reserve(ctx, p, tool, amount)
				got = map[string]int64{"": resOK, "daily_call_cap": resCallCap, "daily_amount_cap": resAmountCap}[d.Code]
			}
			if err != nil || got != want {
				t.Fatalf("seed %d, old %v: got %d %v, want %d", seed, byOld, got, err, want)
			}
			refused[got]++
			if got == resOK {
				calls[pn]++
				sums[pn] += amount
				open = append(open, claim{r, byOld, pn})
				if !byOld {
					newCalls++
				}
			}
		}
		if got, err := s.GameUsage(ctx, "t", []string{"sell"}); err != nil || got["sell"].Calls != newCalls {
			t.Errorf("the game has %+v %v, want the %d calls of the new version", got, err, newCalls)
		}
	}
	if refused[resCallCap] < 20 || refused[resAmountCap] < 20 {
		t.Errorf("the test proves little: %v", refused)
	}
}

// Every record of a day ends by itself, and a script that fails would have left half a claim.
func TestDailyRecordsExpire(t *testing.T) {
	c := testClient(t)
	ctx := context.Background()
	s := New(c, uniquePrefix(t, c), policy.DefaultLimits, nil)
	tool := core.Tool{Name: "sell", Tier: core.TierMedium, Caps: core.Caps{AmountParam: "q"}}
	var r policy.Reservation
	for _, amount := range []int64{0, math.MaxInt64, 5} {
		var err error
		if r, _, err = s.Reserve(ctx, core.Principal{TenantID: "t", PlayerID: "p"}, tool, amount); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{r.Key, r.GameKey} {
		if ttl := c.TTL(ctx, key).Val(); ttl < dailyTTL-time.Minute || ttl > dailyTTL {
			t.Errorf("%s ends in %s, want about %s", key, ttl, dailyTTL)
		}
		if n := c.HGet(ctx, key, "calls").Val(); n != "3" {
			t.Errorf("%s has %s calls, want 3", key, n)
		}
	}
	// A release after Redis lost everything must not leave a record that never ends, nor one below 0.
	if err := c.Del(ctx, r.Key, r.GameKey).Err(); err != nil {
		t.Fatal(err)
	}
	if err := s.Settle(ctx, r, false); err != nil {
		t.Fatal(err)
	}
	if n := c.Exists(ctx, r.Key, r.GameKey).Val(); n != 0 {
		t.Errorf("a release made %d records", n)
	}
}

// What the limits for the game cost, next to the scripts of v0.7.0 on the same Redis. The ones named release claim
// and give back.
func BenchmarkReserve(b *testing.B) {
	c := testClient(b)
	ctx := context.Background()
	tool := core.Tool{Name: "sell", Tier: core.TierMedium, Caps: core.Caps{PerDayCalls: 1 << 30, PerDayAmount: 1 << 40, AmountParam: "q"}}
	game := tool
	game.Caps.GamePerDayCalls, game.Caps.GamePerDayAmount = 1<<31, 1<<50
	s := New(c, uniquePrefix(b, c), policy.DefaultLimits, nil)
	player := func(i int) core.Principal { return core.Principal{TenantID: "t", PlayerID: fmt.Sprint("p", i%500)} }
	for _, bc := range []struct {
		name string
		do   func(i int) error
	}{
		{"v0.7.0", func(i int) error { _, _, err := v070{s}.Reserve(ctx, player(i), tool, 5); return err }},
		{"counted", func(i int) error { _, _, err := s.Reserve(ctx, player(i), tool, 5); return err }},
		{"limited", func(i int) error { _, _, err := s.Reserve(ctx, player(i), game, 5); return err }},
		{"release-v0.7.0", func(i int) error {
			r, _, err := v070{s}.Reserve(ctx, player(i), tool, 5)
			if err != nil {
				return err
			}
			return v070{s}.Release(ctx, r)
		}},
		{"release-counted", func(i int) error {
			r, _, err := s.Reserve(ctx, player(i), tool, 5)
			if err != nil {
				return err
			}
			return s.Settle(ctx, r, false)
		}},
	} {
		b.Run(bc.name, func(b *testing.B) {
			for i := range b.N {
				if err := bc.do(i); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
