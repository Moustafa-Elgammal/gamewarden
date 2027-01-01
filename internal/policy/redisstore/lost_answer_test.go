package redisstore

import (
	"context"
	"io"
	"net"
	"sync/atomic"
	"testing"

	"github.com/redis/go-redis/v9"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
)

// lossy is a proxy before Redis. After lose, the next command reaches Redis, and its answer does not come back.
type lossy struct {
	addr string
	left atomic.Int32 // answers to drop
	lost atomic.Int32 // answers that were dropped
}

func newLossy(t *testing.T, redisAddr string) *lossy {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	p := &lossy{addr: l.Addr().String()}
	go func() {
		for {
			client, err := l.Accept()
			if err != nil {
				return
			}
			server, err := net.Dial("tcp", redisAddr)
			if err != nil {
				_ = client.Close()
				continue
			}
			go func() { _, _ = io.Copy(server, client); _ = server.Close() }()
			go func() {
				defer func() { _ = client.Close(); _ = server.Close() }()
				buf := make([]byte, 64<<10)
				for {
					n, err := server.Read(buf)
					if err != nil {
						return
					}
					if p.left.Load() > 0 {
						p.left.Add(-1)
						p.lost.Add(1)
						return
					}
					if _, err := client.Write(buf[:n]); err != nil {
						return
					}
				}
			}()
		}
	}()
	return p
}

// The client sends a command again when its answer was lost. A claim that is given back, or kept with an unknown
// outcome, counts once. A claim that is made again may count twice, which leaves less room and never more.
func TestLostAnswers(t *testing.T) {
	direct := testClient(t)
	ctx := context.Background()
	proxy := newLossy(t, direct.Options().Addr)
	c := redis.NewClient(&redis.Options{Addr: proxy.addr}) // retries as in the gateway: the default
	t.Cleanup(func() { _ = c.Close() })

	plain := core.Caps{PerDayCalls: 6, PerDayAmount: 60, AmountParam: "q", GamePerDayCalls: 60, GamePerDayAmount: 600}
	slow := plain
	slow.CooldownSeconds = 60
	player := core.Principal{TenantID: "t", PlayerID: "p"}
	type state struct {
		s    *Store
		tool core.Tool
		r    policy.Reservation // one of three claims of 10
	}
	for _, tc := range []struct {
		name string
		caps core.Caps
		do   func(*testing.T, state)
		want policy.GameUsage
		own  string // calls and amount of the player
	}{
		{"given back", plain, func(t *testing.T, st state) {
			if err := st.s.Settle(ctx, st.r, false); err != nil {
				t.Error(err)
			}
		}, policy.GameUsage{Calls: 2, Amount: 20}, "2 20"},
		{"kept with an unknown outcome", plain, func(t *testing.T, st state) {
			st.r.Unknown = true
			if err := st.s.Settle(ctx, st.r, true); err != nil {
				t.Error(err)
			}
		}, policy.GameUsage{Calls: 3, Amount: 30, UnknownCalls: 1, UnknownAmount: 10}, "3 30"},
		{"claimed", plain, func(t *testing.T, st state) {
			r, d, err := st.s.Reserve(ctx, player, st.tool, 10)
			if err != nil || !d.Allowed {
				t.Fatal(d, err)
			}
			if err := st.s.Settle(ctx, r, false); err != nil { // gives back one of the two
				t.Error(err)
			}
		}, policy.GameUsage{Calls: 4, Amount: 40}, "4 40"},
		{"claimed with a cooldown", slow, func(t *testing.T, st state) {
			r, d, err := st.s.Reserve(ctx, player, st.tool, 10)
			if err != nil || d.Code != "cooldown" || r.Key != "" { // its own claim is in the way, and the call is refused
				t.Errorf("got %+v %+v %v", r, d, err)
			}
		}, policy.GameUsage{Calls: 4, Amount: 40}, "4 40"},
		{"the last one of the game claimed", core.Caps{GamePerDayCalls: 4}, func(t *testing.T, st state) {
			r, d, err := st.s.Reserve(ctx, player, st.tool, 10)
			if err != nil || d.Code != "game_daily_call_cap" || r.Key != "" {
				t.Errorf("got %+v %+v %v", r, d, err)
			}
		}, policy.GameUsage{Calls: 4, Amount: 40}, "4 40"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := state{s: New(c, uniquePrefix(t, direct), policy.DefaultLimits, nil), tool: core.Tool{Name: "sell", Tier: core.TierMedium, Caps: plain}}
			for range 3 {
				r, d, err := st.s.Reserve(ctx, player, st.tool, 10)
				if err != nil || !d.Allowed {
					t.Fatal(d, err)
				}
				st.r = r
			}
			st.tool.Caps = tc.caps
			// Redis has the scripts, so that the lost answer is that of the script and not of a failed lookup.
			for _, s := range []*redis.Script{releaseScript, unknownScript, reserveScript} {
				if err := s.Load(ctx, direct).Err(); err != nil {
					t.Fatal(err)
				}
			}
			before := proxy.lost.Load()
			proxy.left.Store(1)
			tc.do(t, st)
			if got := proxy.lost.Load() - before; got != 1 {
				t.Fatalf("%d answers were lost, want 1", got)
			}
			got, err := st.s.GameUsage(ctx, "t", []string{"sell"})
			if err != nil || got["sell"] != tc.want {
				t.Errorf("the game used %+v, %v, want %+v", got["sell"], err, tc.want)
			}
			own := direct.HMGet(ctx, st.r.Key, "calls", "amount").Val()
			if got := own[0].(string) + " " + own[1].(string); got != tc.own {
				t.Errorf("the player used %s, want %s", got, tc.own)
			}
			if ttl := direct.PTTL(ctx, st.s.k("settled", st.r.ID)).Val(); ttl > policy.SettledFor || ttl == -1 {
				t.Errorf("the mark of a claim stays for %s, and -1ns is for ever", ttl)
			}
		})
	}
}
