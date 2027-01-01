package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/connector"
	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/economy"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
)

type rowsSeen struct {
	rows  []economy.Row
	steps *[]string
}

func (r *rowsSeen) Record(row economy.Row) {
	r.rows = append(r.rows, row)
	*r.steps = append(*r.steps, "total")
}

type stepPolicy struct {
	policy.Policy
	steps *[]string
}

func (p stepPolicy) Settle(ctx context.Context, r policy.Reservation, ok bool) error {
	*p.steps = append(*p.steps, "settle")
	return p.Policy.Settle(ctx, r, ok)
}

type answers struct {
	res core.Result
	err error
}

func (a answers) Call(context.Context, core.Principal, core.Tool, map[string]any, string) (core.Result, error) {
	return a.res, a.err
}

// economyService serves one tool named sell, with what change makes of it.
func economyService(change func(*core.Tool), game answers, opts func(steps *[]string) []Option) (*Service, *[]string) {
	zero := int64(0)
	tool := core.Tool{Name: "sell", Description: "Sell.", Tier: core.TierMedium, HTTP: core.HTTPBinding{Method: "POST", URL: "/sell"},
		Params:  map[string]core.Param{"quantity": {Type: "integer", Min: &zero, Optional: true}},
		Economy: &core.Economy{Flow: core.FlowIn, Unit: "coins", ResultField: "earned"}}
	change(&tool)
	steps := &[]string{}
	// The reservation is made a second before midnight, in a zone where it is already the next day.
	clock := func() time.Time { return time.Date(2027, 1, 1, 1, 59, 59, 0, time.FixedZone("", 2*3600)) }
	pol := stepPolicy{policy.NewMemory(policy.DefaultLimits, clock), steps}
	return New(&manifest.Manifest{Version: 1, Tools: []core.Tool{tool}}, pol, game, &audit.Memory{}, opts(steps)...), steps
}

func TestDailyTotals(t *testing.T) {
	asAmount := func(tool *core.Tool) {
		tool.Economy.ResultField = ""
		tool.Caps.AmountParam = "quantity"
	}
	none := func(*core.Tool) {}
	type T = economy.Totals
	ok := func(data string) answers { return answers{res: core.Result{OK: true, Data: json.RawMessage(data)}} }
	unmeasured := &T{Calls: 1, Unmeasured: 1}
	for _, tc := range []struct {
		name   string
		change func(*core.Tool)
		args   string
		game   answers
		want   *T // nil: nothing is recorded
	}{
		{"from the answer", none, `{"quantity":5}`, ok(`{"earned":24000,"x":1}`), &T{Calls: 1, Total: 24000}},
		{"zero", none, `{}`, ok(`{"earned":0}`), &T{Calls: 1}},
		{"the largest", none, `{}`, ok(`{"earned":9007199254740991}`), &T{Calls: 1, Total: 9007199254740991}},
		{"above the largest", none, `{}`, ok(`{"earned":9007199254740992}`), unmeasured},
		{"far above", none, `{}`, ok(`{"earned":99999999999999999999999}`), unmeasured},
		{"negative", none, `{}`, ok(`{"earned":-1}`), unmeasured},
		{"a fraction", none, `{}`, ok(`{"earned":1.5}`), unmeasured},
		{"text", none, `{}`, ok(`{"earned":"5"}`), unmeasured},
		{"null", none, `{}`, ok(`{"earned":null}`), unmeasured},
		{"a list", none, `{}`, ok(`{"earned":[5]}`), unmeasured},
		{"missing", none, `{"quantity":5}`, ok(`{"done":true}`), unmeasured},
		{"another case", none, `{}`, ok(`{"Earned":5}`), unmeasured},
		{"deeper", none, `{}`, ok(`{"data":{"earned":5}}`), unmeasured},
		{"not an object", none, `{}`, ok(`[{"earned":5}]`), unmeasured},
		{"only text", none, `{}`, ok(`"earned"`), unmeasured},
		{"no answer", none, `{}`, ok(``), unmeasured},
		{"out", func(t *core.Tool) { t.Economy.Flow = core.FlowOut }, `{}`, ok(`{"earned":5}`), &T{Calls: 1, Total: 5}},

		{"from the arguments", asAmount, `{"quantity":7}`, ok(`{"earned":1}`), &T{Calls: 1, Total: 7}},
		{"argument left out", asAmount, `{}`, ok(`{}`), unmeasured},
		{"with a cap", func(t *core.Tool) { asAmount(t); t.Caps.PerDayAmount = 10 }, `{"quantity":7}`, ok(`{}`), &T{Calls: 1, Total: 7}},

		{"relay, answer of the client", func(t *core.Tool) { t.Backend = core.BackendRelay }, `{}`, ok(`{"earned":5}`), unmeasured},
		{"relay, arguments", func(t *core.Tool) { asAmount(t); t.Backend = core.BackendRelay }, `{"quantity":7}`, ok(`{}`), &T{Calls: 1, Total: 7}},

		{"nobody knows", none, `{}`, answers{err: errors.New("cut off")}, &T{UnknownCalls: 1}},
		{"nobody knows, amount", asAmount, `{"quantity":7}`, answers{err: errors.New("cut off")}, &T{UnknownCalls: 1}},
		{"not sent", none, `{}`, answers{err: fmt.Errorf("x: %w", connector.ErrNotSent)}, nil},
		{"refused by the game", none, `{}`, answers{res: core.Denied("backend_rejected", "no")}, nil},
		{"a client that says unknown", func(t *core.Tool) { t.Backend = core.BackendRelay }, `{}`, answers{res: core.Denied("outcome_unknown", "x")}, nil},
		{"invalid arguments", none, `{"quantity":-1}`, ok(`{"earned":5}`), nil},
		{"over the cap", func(t *core.Tool) { asAmount(t); t.Caps.PerDayAmount = 3 }, `{"quantity":7}`, ok(`{}`), nil},
		{"no economy", func(t *core.Tool) { t.Economy = nil }, `{}`, ok(`{"earned":5}`), nil},
		{"a read", func(t *core.Tool) { t.Tier = core.TierRead }, `{}`, ok(`{"earned":5}`), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &rowsSeen{}
			svc, steps := economyService(tc.change, tc.game, func(steps *[]string) []Option {
				rec.steps = steps
				return []Option{WithEconomy(rec)}
			})
			got := svc.Call(t.Context(), player, "sell", json.RawMessage(tc.args))

			plain, _ := economyService(tc.change, tc.game, func(*[]string) []Option { return nil })
			if want := plain.Call(t.Context(), player, "sell", json.RawMessage(tc.args)); got.OK != want.OK || got.Code != want.Code ||
				got.Message != want.Message || string(got.Data) != string(want.Data) {
				t.Errorf("the totals changed the result: %+v, want %+v", got, want)
			}
			if tc.want == nil {
				if len(rec.rows) != 0 {
					t.Errorf("recorded %+v", rec.rows)
				}
				return
			}
			flow := svc.Tools()[0].Economy.Flow
			want := economy.Row{Key: economy.Key{Tenant: "t", Tool: "sell", Unit: "coins", Flow: flow, Day: "2026-12-31"}, Totals: *tc.want}
			if !slices.Equal(rec.rows, []economy.Row{want}) {
				t.Errorf("recorded %+v\nwant %+v", rec.rows, want)
			}
			if s := strings.Join(*steps, " "); s != "settle total" {
				t.Errorf("steps = %s", s)
			}
		})
	}
}

// leaves is a game whose answer comes after the agent hung up.
type leaves struct {
	hangUp context.CancelFunc
	err    error
}

func (l leaves) Call(ctx context.Context, _ core.Principal, _ core.Tool, _ map[string]any, _ string) (core.Result, error) {
	l.hangUp()
	if ctx.Err() != nil {
		return core.Result{}, ctx.Err()
	}
	return core.Result{OK: l.err == nil, Data: json.RawMessage(`{"earned":5}`)}, l.err
}

// With a limit for the game a call is finished when the agent leaves, and the total has the game's answer.
func TestDailyTotalsWhenTheAgentLeaves(t *testing.T) {
	forGame := core.Caps{PerDayCalls: 1, GamePerDayCalls: 10}
	for _, tc := range []struct {
		name string
		caps core.Caps
		err  error
		want economy.Totals
	}{
		{"finished", forGame, nil, economy.Totals{Calls: 1, Total: 5}},
		{"the game fails", forGame, errors.New("status 500"), economy.Totals{UnknownCalls: 1}},
		{"no limit for the game", core.Caps{}, nil, economy.Totals{UnknownCalls: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &rowsSeen{}
			svc, _ := economyService(func(tool *core.Tool) { tool.Caps = tc.caps }, answers{}, func(steps *[]string) []Option {
				rec.steps = steps
				return []Option{WithEconomy(rec)}
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			svc.conn = leaves{cancel, tc.err}
			svc.Call(ctx, player, "sell", json.RawMessage(`{}`))
			if len(rec.rows) != 1 || rec.rows[0].Totals != tc.want || rec.rows[0].Day != "2026-12-31" {
				t.Errorf("recorded %+v, want %+v", rec.rows, tc.want)
			}
		})
	}
}

// Whatever a game answers, the call stays as it is and the number is in its range.
func FuzzMeasure(f *testing.F) {
	for _, s := range []string{`{"earned":5}`, `{"earned":1e3}`, `{"earned":-0}`, `[`, `null`, `{"earned":5,"earned":"x"}`, `{"earned":5}x`} {
		f.Add(s)
	}
	tool := core.Tool{Economy: &core.Economy{ResultField: "earned"}}
	f.Fuzz(func(t *testing.T, answer string) {
		n, ok := measure(tool, nil, json.RawMessage(answer))
		if !ok {
			return
		}
		var m map[string]any
		d := json.NewDecoder(strings.NewReader(answer))
		d.UseNumber()
		if err := d.Decode(&m); err != nil {
			t.Fatalf("%q: %v", answer, err)
		}
		if v, err := m["earned"].(json.Number).Int64(); err != nil || v != n || n < 0 || n > maxMeasured {
			t.Errorf("%q: %d", answer, n)
		}
	})
}
