package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/connector"
	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
)

const gameDoc = `{"version":1,"tools":[
 {"name":"sell","description":"d","tier":"medium","http":{"method":"POST","url":"/x"},"params":{"q":{"type":"integer","min":1}},
  "caps":{"per_day_amount":10,"amount_param":"q","game_per_day_amount":100}},
 {"name":"plain","description":"d","tier":"medium","http":{"method":"POST","url":"/x"},"params":{"q":{"type":"integer","min":1}},
  "caps":{"per_day_amount":10,"amount_param":"q"}}]}`

func parseDoc(t *testing.T, doc string) *manifest.Manifest {
	t.Helper()
	m, err := manifest.Parse(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// leavingPolicy lets the agent leave while Reserve runs, and refuses work on a context that has ended.
type leavingPolicy struct {
	policy.Policy
	leave context.CancelFunc
}

func (l leavingPolicy) Reserve(ctx context.Context, p core.Principal, t core.Tool, amount int64) (policy.Reservation, policy.Decision, error) {
	if l.leave != nil {
		l.leave()
	}
	if err := ctx.Err(); err != nil {
		return policy.Reservation{}, policy.Decision{}, err
	}
	return l.Policy.Reserve(ctx, p, t, amount)
}

// The agent leaves while the game works. With a limit for the game the real answer counts.
func TestACallWithAGameLimitIsFinishedWhenTheAgentLeaves(t *testing.T) {
	for _, tc := range []struct {
		name, tool    string
		status        int           // of the game, after 100 ms
		early         bool          // the agent leaves during Reserve, not after 50 ms
		timeout       time.Duration // for the game
		outcome, code string
		used          policy.GameUsage
		sent          bool
	}{
		{"the game refuses", "sell", 409, false, time.Minute, "denied", "backend_rejected", policy.GameUsage{}, true},
		{"the game accepts", "sell", 200, false, time.Minute, "ok", "", policy.GameUsage{Calls: 1, Amount: 10}, true},
		{"the game fails", "sell", 500, false, time.Minute, "error", "outcome_unknown", policy.GameUsage{Calls: 1, Amount: 10, UnknownCalls: 1, UnknownAmount: 10}, true},
		{"the game takes too long", "sell", 200, false, 70 * time.Millisecond, "error", "outcome_unknown", policy.GameUsage{Calls: 1, Amount: 10, UnknownCalls: 1, UnknownAmount: 10}, true},
		{"before anything was sent", "sell", 200, true, time.Minute, "error", "backend_unavailable", policy.GameUsage{}, false},
		{"without such a limit it is cut off", "plain", 409, false, time.Minute, "error", "outcome_unknown", policy.GameUsage{Calls: 1, Amount: 10, UnknownCalls: 1, UnknownAmount: 10}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, leave := context.WithCancel(t.Context())
			defer leave()
			var mu sync.Mutex
			sent := false
			game := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				mu.Lock()
				sent = true
				mu.Unlock()
				time.AfterFunc(50*time.Millisecond, leave)
				time.Sleep(100 * time.Millisecond)
				w.WriteHeader(tc.status)
			}))
			defer game.Close()
			mem := policy.NewMemory(policy.DefaultLimits, nil)
			pol := leavingPolicy{Policy: mem}
			if tc.early {
				pol.leave = leave
			}
			aud := &ctxStrictAudit{}
			svc := New(parseDoc(t, gameDoc), pol, connector.NewHTTP(game.URL, "k", secret, connector.AllowPrivate()), aud)
			svc.game = tc.timeout
			res := svc.Call(ctx, player, tc.tool, json.RawMessage(`{"q":10}`))
			if res.Code != tc.code || res.OK != (tc.outcome == "ok") {
				t.Errorf("result = %+v, want code %q", res, tc.code)
			}
			if len(aud.events) != 1 || aud.events[0].Outcome != tc.outcome || aud.events[0].Code != tc.code {
				t.Errorf("audit = %+v, want %s %s", aud.events, tc.outcome, tc.code)
			}
			got, err := mem.GameUsage(t.Context(), player.TenantID, []string{tc.tool})
			if err != nil || got[tc.tool] != tc.used {
				t.Errorf("the game used %+v, %v, want %+v", got[tc.tool], err, tc.used)
			}
			mu.Lock()
			defer mu.Unlock()
			if sent != tc.sent {
				t.Errorf("sent to the game: %v, want %v", sent, tc.sent)
			}
		})
	}
}

type hangingPolicy struct{ policy.Policy }

func (hangingPolicy) Reserve(ctx context.Context, _ core.Principal, _ core.Tool, _ int64) (policy.Reservation, policy.Decision, error) {
	select {
	case <-ctx.Done():
		return policy.Reservation{}, policy.Decision{}, ctx.Err()
	case <-time.After(10 * time.Second):
		return policy.Reservation{}, policy.Decision{}, errors.New("nobody ended it")
	}
}

// Without the agent's time, Reserve still has an end.
func TestReserveWithAGameLimitHasItsOwnTime(t *testing.T) {
	svc := New(parseDoc(t, gameDoc), hangingPolicy{policy.NewMemory(policy.DefaultLimits, nil)}, okConn{}, &ctxStrictAudit{})
	svc.bookkeeping = 20 * time.Millisecond
	start := time.Now()
	if res := svc.Call(t.Context(), player, "sell", json.RawMessage(`{"q":1}`)); res.Code != "policy_unavailable" {
		t.Errorf("result = %+v", res)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("it took %s", took)
	}
}

// What is counted when there is no limit yet, and nothing new is refused.
func TestAmountWithoutALimit(t *testing.T) {
	for _, tc := range []struct {
		name, param, args string
		want              int64
	}{
		{"an integer", "q", `{"q":7}`, 7},
		{"below 0", "q", `{"q":-7}`, 0},
		{"left out", "q", `{}`, 0},
		{"not an integer", "word", `{"word":"x"}`, 0},
		{"no such param", "nothing", `{"q":7}`, 0},
		{"no param named", "", `{"q":7}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool := core.Tool{Name: "sell", Tier: core.TierMedium, Caps: core.Caps{AmountParam: tc.param},
				Params: map[string]core.Param{"q": {Type: "integer", Optional: true}, "word": {Type: "string", Optional: true}}}
			if _, amount, err := Validate(tool, json.RawMessage(tc.args)); err != nil || amount != tc.want {
				t.Errorf("got %d, %v, want %d", amount, err, tc.want)
			}
		})
	}
}

type gameRec struct {
	obsRec
	uses  []policy.GameUse
	tools [][]core.Tool
}

func (g *gameRec) ObserveGameUse(_ string, u policy.GameUse) { g.uses = append(g.uses, u) }
func (g *gameRec) ObserveTools(t []core.Tool)                { g.tools = append(g.tools, t) }

func TestObserverSeesTheUseOfTheGame(t *testing.T) {
	m := parseDoc(t, strings.ReplaceAll(gameDoc, `"game_per_day_amount":100`, `"game_per_day_amount":100,"per_day_calls":1,"game_per_day_calls":10`))
	rec := &gameRec{}
	svc := New(m, policy.NewMemory(policy.DefaultLimits, nil), okConn{}, &ctxStrictAudit{}, WithObserver(rec))
	for i := range 11 {
		who := core.Principal{TenantID: "t", PlayerID: string(rune('a' + i))}
		res := svc.Call(t.Context(), who, "sell", json.RawMessage(`{"q":1}`))
		if want := map[bool]string{true: "game_daily_call_cap"}[i == 10]; res.Code != want {
			t.Fatalf("call %d: %+v", i, res)
		}
	}
	svc.SetManifest(m)
	if last := rec.uses[len(rec.uses)-1]; len(rec.uses) != 11 || last.Calls != 10 || last.CallsCap != 10 || last.Amount != 10 || last.AmountCap != 100 {
		t.Errorf("uses = %+v", rec.uses)
	}
	if len(rec.tools) != 2 || len(rec.tools[1]) != 2 {
		t.Errorf("the manifest was told %d times, want at the start and after the change", len(rec.tools))
	}
}
