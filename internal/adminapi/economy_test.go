package adminapi_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/economy"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
	"github.com/Moustafa-Elgammal/gamewarden/internal/turns"
)

const economyPath = "/v1/studio/admin/economy"

type brokenTotals struct{ economy.Store }

func (brokenTotals) Days(context.Context, string, string, string) ([]economy.Row, error) {
	return nil, errBroken
}

type used map[string]policy.GameUsage

func (u used) GameUsage(_ context.Context, tenant string, tools []string) (map[string]policy.GameUsage, error) {
	if u == nil || tenant != "t" || strings.Join(tools, " ") != "buy sell" {
		return nil, errBroken
	}
	return u, nil
}

func economyRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	r.cfg.Economy.Tools = func() []core.Tool {
		return []core.Tool{
			{Name: "buy", Tier: core.TierSafe},
			{Name: "look", Tier: core.TierRead},
			{Name: "sell", Tier: core.TierMedium, Caps: core.Caps{PerDayCalls: 3, GamePerDayCalls: 500, GamePerDayAmount: 9007199254740991}},
		}
	}
	add := func(tenant, day string, total int64) {
		err := r.cfg.Economy.Totals.Add(t.Context(), []economy.Row{{
			Key:    economy.Key{Tenant: tenant, Tool: "sell", Unit: "coins", Flow: "in", Day: day},
			Totals: economy.Totals{Calls: 4, Total: total, UnknownCalls: 1, Unmeasured: 2}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	add("t", "2026-01-03", 1) // tomorrow: the clock of another replica
	add("t", "2026-01-02", 2)
	add("t", "2026-01-01", 3)
	add("t", "2025-12-04", 4) // day 30
	add("t", "2025-12-03", 5)
	add("t", "2025-10-05", 6) // day 90
	add("t", "2025-10-04", 7)
	add("other", "2026-01-02", 100)
	return r
}

func TestEconomyDays(t *testing.T) {
	r := economyRig(t)
	for _, tc := range []struct {
		query, from string
		totals      []int64
	}{
		{"", "2025-12-04", []int64{4, 3, 2}},
		{"?days=1", "2026-01-02", []int64{2}},
		{"?days=2", "2026-01-01", []int64{3, 2}},
		{"?days=90", "2025-10-05", []int64{6, 5, 4, 3, 2}},
		{"?days=1000", "2025-10-05", []int64{6, 5, 4, 3, 2}},
	} {
		var got struct {
			From, To string
			Rows     []struct{ Total int64 }
		}
		w := r.call("GET", economyPath+tc.query, secret, &got)
		var totals []int64
		for _, x := range got.Rows {
			totals = append(totals, x.Total)
		}
		a, _ := json.Marshal(totals)
		b, _ := json.Marshal(tc.totals)
		if w.Code != 200 || got.From != tc.from || got.To != "2026-01-02" || string(a) != string(b) {
			t.Errorf("%q: %d %s", tc.query, w.Code, w.Body)
		}
	}
}

func TestEconomyAnswer(t *testing.T) {
	row := `"rows":[{"day":"2026-01-02","tool":"sell","unit":"coins","flow":"in","calls":4,"total":2,"unknown_calls":1,"unmeasured":2}]`
	for _, tc := range []struct {
		name  string
		usage policy.GameUsageReader
		today string
	}{
		{"counted", used{"sell": {Calls: 7, Amount: 70, UnknownCalls: 2, UnknownAmount: 20}},
			`[{"tool":"buy","calls":0,"amount":0,"unknown_calls":0,"unknown_amount":0,"calls_cap":0,"amount_cap":0},{"tool":"sell","calls":7,"amount":70,"unknown_calls":2,"unknown_amount":20,"calls_cap":500,"amount_cap":9007199254740991}]`},
		{"a policy store that cannot say", nil,
			`[{"tool":"buy","calls":0,"amount":0,"unknown_calls":0,"unknown_amount":0,"calls_cap":0,"amount_cap":0},{"tool":"sell","calls":0,"amount":0,"unknown_calls":0,"unknown_amount":0,"calls_cap":500,"amount_cap":9007199254740991}]`},
	} {
		r := economyRig(t)
		r.cfg.Economy.Usage = tc.usage
		want := `{"from":"2026-01-02",` + row + `,"to":"2026-01-02","today":` + tc.today + "}\n"
		if w := r.call("GET", economyPath+"?days=1", secret, nil); w.Code != 200 || w.Body.String() != want {
			t.Errorf("%s: %d\n got %s\nwant %s", tc.name, w.Code, w.Body, want)
		}
	}
}

// The counters of the limits themselves, as cmd/gateway wires them.
func TestEconomyTodayFromThePolicyStore(t *testing.T) {
	r := economyRig(t)
	pol := policy.NewMemory(policy.DefaultLimits, r.cfg.Now)
	r.cfg.Economy.Usage = pol
	sell := core.Tool{Name: "sell", Tier: core.TierMedium, Caps: core.Caps{AmountParam: "quantity"}}
	for i, player := range []string{"alice", "bob", "carol"} {
		res, d, err := pol.Reserve(t.Context(), core.Principal{TenantID: "t", PlayerID: player}, sell, 10)
		if err != nil || !d.Allowed {
			t.Fatal(d, err)
		}
		res.Unknown = i == 1
		if err := pol.Settle(t.Context(), res, i < 2); err != nil { // carol's did not happen
			t.Fatal(err)
		}
	}
	w := r.call("GET", economyPath, secret, nil)
	if !strings.Contains(w.Body.String(), `{"tool":"sell","calls":2,"amount":20,"unknown_calls":1,"unknown_amount":10,`) {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestEconomyEmptyOffAndBroken(t *testing.T) {
	r := newRig(t)
	if w := r.call("GET", economyPath, secret, nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"rows":[]`) || !strings.Contains(w.Body.String(), `"today":[]`) {
		t.Errorf("empty: %d %s", w.Code, w.Body)
	}
	r = economyRig(t)
	r.cfg.Economy.Usage = used(nil) // zeros would be a lie
	if w := r.call("GET", economyPath, secret, nil); w.Code != 503 {
		t.Errorf("policy store down: %d %s", w.Code, w.Body)
	}
	r.cfg.Economy = nil
	if w := r.call("GET", economyPath, secret, nil); w.Code != 404 {
		t.Errorf("off: %d", w.Code)
	}
}

// Other queries of staff have all the turns, so the totals wait for theirs and give up in the end.
func TestEconomyTakesTurns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := economyRig(t)
		r.cfg.Economy.Turns = turns.New(1)
		leave, err := r.cfg.Economy.Turns.Wait(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if w := r.call("GET", economyPath, secret, nil); w.Code != 503 {
			t.Errorf("no turn: %d", w.Code)
		}
		leave()
		if w := r.call("GET", economyPath, secret, nil); w.Code != 200 {
			t.Errorf("a turn: %d %s", w.Code, w.Body)
		}
	})
}
