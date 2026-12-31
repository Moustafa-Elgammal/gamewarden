// Package redisstore is the shared policy store: rate limits, daily caps,
// cooldowns and kill switches kept in Redis so several gateway replicas enforce
// one budget.
//
// Every decision runs as a single Lua script, so Admit, Reserve and Settle are
// atomic on the server and concurrent replicas cannot oversubscribe a cap. The
// clock is the caller's (not Redis TIME) so tests can control it. Replicas must
// therefore have reasonably synchronized clocks. Any Redis error is returned to
// the caller, which fails closed: the gateway refuses the call.
//
// Scripts touch keys in more than one hash slot (switches are global), so this
// store targets a single Redis node or a primary with replicas, not Redis Cluster.
package redisstore

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
)

// restoreTimeout bounds how long a call waits for switches that Redis lost.
const restoreTimeout = 5 * time.Second

const (
	window    = time.Minute
	dailyTTL  = 48 * time.Hour
	sep       = "\x1f" // unit separator, joins the fields of a stored switch
	switchKey = "switches"
	// syncedMark and a tenant is a member of the switch set that is not a switch. It says that the set holds
	// what the lasting record of that tenant holds. It goes when Redis loses the set, so a lost set is not
	// taken for an empty one.
	syncedMark = "synced"
)

// Result codes returned by the scripts.
const (
	resOK        = 0
	resRate      = 1
	resSwitched  = 2
	resCooldown  = 3
	resCallCap   = 4
	resAmountCap = 5
	resUnsynced  = 6
)

// Both scripts check kill switches first. A call matches a switch when each
// field of the switch is either empty (wildcard) or equal, so the script tries
// the eight tenant/tool/player combinations. With a lasting record they then need its mark in the set.
const switchCheck = `
for i = 0, 7 do
  local a = (i % 2 == 1) and ARGV[@A@] or ""
  local b = (math.floor(i / 2) % 2 == 1) and ARGV[@B@] or ""
  local c = (math.floor(i / 4) % 2 == 1) and ARGV[@C@] or ""
  if redis.call('SISMEMBER', @K@, a .. '\31' .. b .. '\31' .. c) == 1 then return {2} end
end
if ARGV[@M@] ~= '' and redis.call('SISMEMBER', @K@, ARGV[@M@]) == 0 then return {6} end
`

// withSwitchCheck fills in where the tenant, tool, player and mark sit in ARGV and
// which key holds the switch set.
func withSwitchCheck(tenantArg, toolArg, playerArg, markArg int, key string) string {
	return strings.NewReplacer(
		"@A@", fmt.Sprint(tenantArg), "@B@", fmt.Sprint(toolArg), "@C@", fmt.Sprint(playerArg), "@M@", fmt.Sprint(markArg), "@K@", key,
	).Replace(switchCheck)
}

var admitScript = redis.NewScript(withSwitchCheck(5, 6, 7, 8, "KEYS[2]") + `
local now = tonumber(ARGV[1])
local win = tonumber(ARGV[2])
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', '(' .. (now - win))
if redis.call('ZCARD', KEYS[1]) >= tonumber(ARGV[3]) then return {1} end
redis.call('ZADD', KEYS[1], now, ARGV[4])
redis.call('PEXPIRE', KEYS[1], win + 1000)
return {0}
`)

// KEYS: 1 daily hash, 2 cooldown, 3 switches
// ARGV: 1 now_ms, 2 cooldown on (0/1), 3 per-day calls, 4 per-day amount, 5 amount,
//
//	6 tenant, 7 tool, 8 player, 9 daily ttl seconds, 10 hold value, 11 hold ttl ms, 12 mark or empty
//
// The cooldown record is the time it ends, in ms. While a call runs it holds the claim of that call: the
// time the claim ends with a fraction that is different for each claim. As a number both read the
// same, so replicas of earlier versions honor a claim.
var reserveScript = redis.NewScript(withSwitchCheck(6, 7, 8, 12, "KEYS[3]") + `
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

// Release only touches a daily record that still exists, and only removes its own claim on the
// cooldown, like Memory does.
var releaseScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 1 then
  redis.call('HINCRBY', KEYS[1], 'calls', -tonumber(ARGV[1]))
  redis.call('HINCRBY', KEYS[1], 'amount', -tonumber(ARGV[2]))
end
if ARGV[3] ~= '' and redis.call('GET', KEYS[2]) == ARGV[3] then redis.call('DEL', KEYS[2]) end
return 1
`)

// Store implements policy.Policy and policy.Switchboard on Redis.
type Store struct {
	rdb    redis.Cmdable
	prefix string
	limits policy.Limits
	now    func() time.Time

	record policy.SwitchRecord // nil: Redis is the only place that has the switches
	syncMu sync.Mutex
}

// New builds a Store. prefix namespaces every key (use one per deployment). A nil clock uses time.Now.
func New(rdb redis.Cmdable, prefix string, l policy.Limits, now func() time.Time) *Store {
	if now == nil {
		now = time.Now
	}
	return &Store{rdb: rdb, prefix: prefix, limits: l, now: now}
}

// RecordSwitches makes r the lasting record of the switches. A Redis that lost them then refuses calls until
// they are back, and the first call that meets it brings them back. Call it before the store is used.
func (s *Store) RecordSwitches(r policy.SwitchRecord) { s.record = r }

// mark is the member of the switch set that says it holds the recorded switches, or "" without a record.
func (s *Store) mark() string {
	if s.record == nil {
		return ""
	}
	return syncedMark + sep + s.record.Tenant()
}

// run runs a script that checks the switches. When Redis lost them it restores them and tries once more.
func (s *Store) run(ctx context.Context, script *redis.Script, keys []string, args ...any) ([]int64, error) {
	args = append(args, s.mark())
	res, err := script.Run(ctx, s.rdb, keys, args...).Int64Slice()
	if err != nil || res[0] != resUnsynced {
		return res, err
	}
	if err := s.restore(ctx); err != nil {
		return nil, fmt.Errorf("switches are missing in Redis and could not be restored: %w", err)
	}
	return script.Run(ctx, s.rdb, keys, args...).Int64Slice()
}

// restore is SyncSwitches for when the mark is missing. One caller does the work, the others wait for it.
func (s *Store) restore(ctx context.Context) error {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if ok, err := s.rdb.SIsMember(ctx, s.switchesKey(), s.mark()).Result(); err != nil || ok {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, restoreTimeout)
	defer cancel()
	return s.SyncSwitches(ctx)
}

// SyncSwitches implements policy.SwitchSyncer. A switch that is on in either place is on in both
// afterwards: Redis may have lost it, and a replica of an earlier version writes only to Redis.
func (s *Store) SyncSwitches(ctx context.Context) error {
	if s.record == nil {
		return nil
	}
	return s.record.Update(ctx, func(on []policy.Switch) ([]policy.Switch, error) {
		have, err := s.members(ctx)
		if err != nil {
			return nil, err
		}
		add := []any{s.mark()}
		for _, sw := range on {
			add = append(add, encode(sw))
		}
		if err := s.rdb.SAdd(ctx, s.switchesKey(), add...).Err(); err != nil {
			return nil, fmt.Errorf("redisstore: restore switches: %w", err)
		}
		for _, sw := range have {
			if sw.Tenant == s.record.Tenant() {
				on = policy.WithSwitch(on, sw, true)
			}
		}
		return on, nil
	})
}

// Ping checks the connection. Call it at startup so a bad address fails early.
func (s *Store) Ping(ctx context.Context) error { return s.rdb.Ping(ctx).Err() }

func principalKey(p core.Principal) string { return p.TenantID + "/" + p.PlayerID }

// k builds a key. The principal sits in a hash tag so its keys share a slot.
func (s *Store) k(parts ...string) string { return s.prefix + strings.Join(parts, ":") }

func nonce() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// digits returns 16 random decimal digits.
func digits() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%016d", binary.BigEndian.Uint64(b)%1e16)
}

func (s *Store) switchesKey() string { return s.k(switchKey) }

// Admit enforces the tier switch, kill switches and the per-minute rate limit.
func (s *Store) Admit(ctx context.Context, p core.Principal, t core.Tool) (policy.Decision, error) {
	if t.Tier == core.TierSensitive {
		return policy.TierDisabled(t.Name), nil
	}
	kind, max := "read", s.limits.ReadsPerMinute
	if t.Tier.IsAction() {
		kind, max = "action", s.limits.ActionsPerMinute
	}
	res, err := s.run(ctx, admitScript,
		[]string{s.k("rl", "{"+principalKey(p)+"}", kind), s.switchesKey()},
		s.now().UnixMilli(), window.Milliseconds(), max, nonce(), p.TenantID, t.Name, p.PlayerID,
	)
	if err != nil {
		return policy.Decision{}, fmt.Errorf("redisstore: admit: %w", err)
	}
	switch res[0] {
	case resOK:
		return policy.Allow(), nil
	case resSwitched:
		return policy.SwitchedOff(t.Name), nil
	case resRate:
		return policy.RateLimited(kind, max), nil
	}
	return policy.Decision{}, fmt.Errorf("redisstore: admit: unexpected script result %v", res)
}

// Reserve claims the cooldown and daily caps for a call whose arguments are valid.
func (s *Store) Reserve(ctx context.Context, p core.Principal, t core.Tool, amount int64) (policy.Reservation, policy.Decision, error) {
	if amount < 0 {
		return policy.Reservation{}, policy.Decision{}, policy.ErrNegativeAmount
	}
	now := s.now()
	day := now.UTC().Format("2006-01-02")
	pk := "{" + principalKey(p) + "}"
	dailyKey := s.k("day", pk, t.Name, day)
	cdKey := s.k("cd", pk, t.Name)
	cdOn, hold := 0, ""
	if t.Caps.CooldownSeconds > 0 {
		cdOn, hold = 1, fmt.Sprintf("%d.%s", now.Add(policy.CooldownHold).UnixMilli(), digits())
	}
	res, err := s.run(ctx, reserveScript,
		[]string{dailyKey, cdKey, s.switchesKey()},
		now.UnixMilli(), cdOn, t.Caps.PerDayCalls, t.Caps.PerDayAmount, amount,
		p.TenantID, t.Name, p.PlayerID, int64(dailyTTL.Seconds()), hold, (policy.CooldownHold + time.Second).Milliseconds(),
	)
	if err != nil {
		return policy.Reservation{}, policy.Decision{}, fmt.Errorf("redisstore: reserve: %w", err)
	}
	switch res[0] {
	case resOK:
		return policy.Reservation{Key: dailyKey, Day: day, Amount: amount, Calls: 1, CDKey: cdKey, Hold: hold,
			Cooldown: time.Duration(t.Caps.CooldownSeconds) * time.Second}, policy.Allow(), nil
	case resSwitched:
		return policy.Reservation{}, policy.SwitchedOff(t.Name), nil
	case resCooldown:
		return policy.Reservation{}, policy.Cooldown(t.Name, int((time.Duration(res[1])*time.Millisecond).Seconds())+1), nil
	case resCallCap:
		return policy.Reservation{}, policy.DailyCallCap(t.Name, t.Caps.PerDayCalls), nil
	case resAmountCap:
		return policy.Reservation{}, policy.DailyAmountCap(t.Name, amount, res[1]), nil
	}
	return policy.Reservation{}, policy.Decision{}, fmt.Errorf("redisstore: reserve: unexpected script result %v", res)
}

// Settle keeps the claim when ok is true and starts the cooldown. Otherwise it releases the claim.
func (s *Store) Settle(ctx context.Context, r policy.Reservation, ok bool) error {
	if r.Key == "" {
		return nil
	}
	if !ok {
		if err := releaseScript.Run(ctx, s.rdb, []string{r.Key, r.CDKey}, r.Calls, r.Amount, r.Hold).Err(); err != nil {
			return fmt.Errorf("redisstore: release: %w", err)
		}
		return nil
	}
	if r.Cooldown > 0 {
		until := s.now().Add(r.Cooldown).UnixMilli()
		if err := s.rdb.Set(ctx, r.CDKey, until, r.Cooldown+time.Second).Err(); err != nil {
			return fmt.Errorf("redisstore: cooldown: %w", err)
		}
	}
	return nil
}

func encode(sw policy.Switch) string { return sw.Tenant + sep + sw.Tool + sep + sw.Player }

func decode(v string) (policy.Switch, bool) {
	f := strings.Split(v, sep)
	if len(f) != 3 {
		return policy.Switch{}, false
	}
	return policy.Switch{Tenant: f[0], Tool: f[1], Player: f[2]}, true
}

// SetSwitch turns a kill switch on or off. It is idempotent. With a record it is changed in both places, or
// the call fails. After a failure a switch that is on in one place comes back in the other.
func (s *Store) SetSwitch(ctx context.Context, sw policy.Switch, on bool) error {
	if s.record != nil && s.record.Tenant() == sw.Tenant {
		return s.record.Update(ctx, func(list []policy.Switch) ([]policy.Switch, error) {
			return policy.WithSwitch(list, sw, on), s.setSwitch(ctx, sw, on)
		})
	}
	return s.setSwitch(ctx, sw, on)
}

func (s *Store) setSwitch(ctx context.Context, sw policy.Switch, on bool) error {
	var err error
	if on {
		err = s.rdb.SAdd(ctx, s.switchesKey(), encode(sw)).Err()
	} else {
		err = s.rdb.SRem(ctx, s.switchesKey(), encode(sw)).Err()
	}
	if err != nil {
		return fmt.Errorf("redisstore: set switch: %w", err)
	}
	return nil
}

// Switches lists the switches that are on, in the order policy.SortSwitches defines.
func (s *Store) Switches(ctx context.Context) ([]policy.Switch, error) {
	if s.record != nil {
		if err := s.restore(ctx); err != nil {
			return nil, err
		}
	}
	return s.members(ctx)
}

func (s *Store) members(ctx context.Context) ([]policy.Switch, error) {
	members, err := s.rdb.SMembers(ctx, s.switchesKey()).Result()
	if err != nil {
		return nil, fmt.Errorf("redisstore: list switches: %w", err)
	}
	out := make([]policy.Switch, 0, len(members))
	for _, m := range members {
		if sw, ok := decode(m); ok {
			out = append(out, sw)
		}
	}
	policy.SortSwitches(out)
	return out, nil
}
