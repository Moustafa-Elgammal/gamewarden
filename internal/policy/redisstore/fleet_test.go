package redisstore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/economy"
	"github.com/Moustafa-Elgammal/gamewarden/internal/gateway"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
)

// bookkeeper is a game that writes down what it did. Every third call it refuses, and every fifth gets no answer
// although it was done.
type bookkeeper struct{ n, done, sum, unknown atomic.Int64 }

func (b *bookkeeper) Call(_ context.Context, _ core.Principal, _ core.Tool, args map[string]any, _ string) (core.Result, error) {
	time.Sleep(time.Millisecond)
	q := args["q"].(int64)
	switch n := b.n.Add(1); {
	case n%3 == 0:
		return core.Denied("backend_rejected", "no"), nil
	case n%5 == 0:
		b.unknown.Add(q)
		return core.Result{}, errors.New("cut off")
	}
	b.done.Add(1)
	b.sum.Add(q)
	return core.Result{OK: true}, nil
}

type evenOnes struct{}

func (evenOnes) Group(_ context.Context, _, player string) (string, error) {
	if player[len(player)-1]%2 == 0 {
		return "subscriber", nil
	}
	return "", nil
}

// Two gateways share one Redis. Many players in groups, in a season, go for the limit of the whole game at the same
// time, and some agents leave. The limit holds to the unit, and the counter, the totals and the game's own book agree.
func TestTwoGatewaysKeepTheLimitForTheGame(t *testing.T) {
	c := testClient(t)
	now := time.Now().UTC()
	const perDay, inSeason = 400, 900
	m, err := manifest.Parse(strings.NewReader(fmt.Sprintf(`{"version":1,"groups":["subscriber"],"tools":[{"name":"sell","description":"d","tier":"medium",
		"caps":{"per_day_amount":30,"amount_param":"q","game_per_day_amount":%d},
		"caps_by_group":{"subscriber":{"per_day_amount":40}},
		"seasons":[{"name":"event","from":%q,"to":%q,"caps":{"per_day_amount":60,"game_per_day_amount":%d},"caps_by_group":{"subscriber":{"per_day_amount":90}}}],
		"economy":{"flow":"in","unit":"food"},"http":{"method":"POST","url":"/x"},"params":{"q":{"type":"integer","min":1,"max":90}}}]}`,
		perDay, now.Add(-time.Hour).Format(time.RFC3339), now.Add(24*time.Hour).Format(time.RFC3339), inSeason)))
	if err != nil {
		t.Fatal(err)
	}
	prefix := uniquePrefix(t, c)
	game, totals := &bookkeeper{}, economy.NewMemory()
	var gateways []*gateway.Service
	var stores []*Store
	var recorders []*economy.Recorder
	for range 2 {
		s := New(testClient(t), prefix, policy.Limits{ActionsPerMinute: 1000, ReadsPerMinute: 1000}, func() time.Time { return now })
		r := economy.NewRecorder(totals, economy.RecorderConfig{Interval: 5 * time.Millisecond})
		stores, recorders = append(stores, s), append(recorders, r)
		gateways = append(gateways, gateway.New(m, s, game, &audit.Memory{}, gateway.WithGroups(evenOnes{}), gateway.WithEconomy(r)))
	}
	used := func() policy.GameUsage {
		u, err := stores[0].GameUsage(t.Context(), "t", []string{"sell"})
		if err != nil {
			t.Fatal(err)
		}
		return u["sell"]
	}
	var wg sync.WaitGroup
	var refused atomic.Int64
	for p := range 60 {
		for i := range 12 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ctx, leave := context.WithCancel(t.Context())
				defer leave()
				if i%4 == 0 {
					time.AfterFunc(time.Duration(p%5)*time.Millisecond, leave)
				}
				r := gateways[(p+i)%2].Call(ctx, core.Principal{TenantID: "t", PlayerID: fmt.Sprintf("p%d", p)}, "sell", []byte(`{"q":7}`))
				if r.Code == "game_daily_amount_cap" {
					refused.Add(1)
				}
			}()
		}
	}
	wg.Wait()
	for _, r := range recorders {
		if err := r.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	u := used()
	if u.Amount > inSeason || refused.Load() == 0 || u.Amount <= perDay {
		t.Errorf("used %+v of %d, %d refused by the limit for the game", u, inSeason, refused.Load())
	}
	if u.Amount != game.sum.Load()+game.unknown.Load() || u.UnknownAmount != game.unknown.Load() {
		t.Errorf("the counter has %+v, the game did %d and %d without an answer", u, game.sum.Load(), game.unknown.Load())
	}
	day := now.Format(economy.DayFormat)
	rows, err := totals.Days(t.Context(), "t", day, day)
	if err != nil || len(rows) != 1 || rows[0].Total != game.sum.Load() || rows[0].Calls != game.done.Load() || rows[0].UnknownCalls*7 != game.unknown.Load() {
		t.Errorf("totals %+v %v, the game did %d in %d calls", rows, err, game.sum.Load(), game.done.Load())
	}
}
