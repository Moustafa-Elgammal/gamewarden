package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/confirm"
	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
)

const slowDoc = `{"version":1,"tools":[
 {"name":"plain","description":"d","tier":"medium","caps":{"cooldown_seconds":3600,"per_day_calls":1},"http":{"method":"POST","url":"/x"}},
 {"name":"asks","description":"d","tier":"medium","confirm":true,"caps":{"cooldown_seconds":3600},"http":{"method":"POST","url":"/x"}}]}`

// slowConn answers after longer than all bookkeeping may take.
type slowConn struct {
	wait time.Duration
	res  core.Result
	err  error
}

func (c slowConn) Call(context.Context, core.Principal, core.Tool, map[string]any, string) (core.Result, error) {
	time.Sleep(c.wait)
	return c.res, c.err
}

// ctxStrictConfirm refuses work on a context that has ended, like a networked store.
type ctxStrictConfirm struct{ confirm.Store }

func (c ctxStrictConfirm) Settle(ctx context.Context, id string, ok bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return c.Store.Settle(ctx, id, ok)
}

// The time for bookkeeping starts with the bookkeeping, not with the call. A game that is slower than that
// still gets its cooldown, its release and its approval settled, and its audit event.
func TestBookkeepingAfterASlowGame(t *testing.T) {
	tests := []struct {
		name     string
		tool     string
		res      core.Result
		err      error
		kept     bool
		approval confirm.Status // what the same call finds afterwards, for the tool that asks
	}{
		{"answer", "plain", core.Result{OK: true}, nil, true, 0},
		{"refusal", "plain", core.Denied("backend_rejected", "no"), nil, false, 0},
		{"timeout", "plain", core.Result{}, context.DeadlineExceeded, true, 0},
		{"approved, answer", "asks", core.Result{OK: true}, nil, true, confirm.StatusCreated},
		{"approved, refusal", "asks", core.Denied("backend_rejected", "no"), nil, false, confirm.StatusClaimed},
		{"approved, timeout", "asks", core.Result{}, context.DeadlineExceeded, true, confirm.StatusCreated},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, err := manifest.Parse(strings.NewReader(slowDoc))
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			mem := policy.NewMemory(policy.DefaultLimits, func() time.Time { return now })
			pol, aud := &ctxStrictPolicy{Policy: mem}, &ctxStrictAudit{}
			conf := confirm.NewMemory(nil)
			svc := New(m, pol, slowConn{60 * time.Millisecond, tc.res, tc.err}, aud, WithConfirmations(ctxStrictConfirm{conf}))
			svc.bookkeeping = 20 * time.Millisecond
			ctx, events := context.Background(), 1
			if tc.tool == "asks" {
				id := idOf(t, svc.Call(ctx, player, tc.tool, nil))
				if _, err := conf.Approve(ctx, player, id, ""); err != nil {
					t.Fatal(err)
				}
				events = 2
			}
			svc.Call(ctx, player, tc.tool, nil)

			if len(pol.settleOK) != 1 || pol.settleOK[0] != tc.kept {
				t.Errorf("settled %v, want one with kept %v", pol.settleOK, tc.kept)
			}
			if len(aud.events) != events {
				t.Errorf("%d audit events, want %d", len(aud.events), events)
			}
			now = now.Add(policy.CooldownHold + time.Minute) // past the claim of a running call
			tool, _ := findTool(svc, tc.tool)
			_, d, err := mem.Reserve(ctx, player, tool, 0)
			if err != nil || d.Allowed == tc.kept || tc.kept && d.Code != "cooldown" {
				t.Errorf("the next call = %+v, %v; want refused %v", d, err, tc.kept)
			}
			if tc.tool == "asks" {
				g, err := conf.Gate(ctx, player, tc.tool, argsDigest(map[string]any{}), "")
				if err != nil || g.Status != tc.approval {
					t.Errorf("approval = %v, %v; want %v", g.Status, err, tc.approval)
				}
			}
		})
	}
}

func findTool(s *Service, name string) (core.Tool, bool) {
	t, ok := (*s.tools.Load())[name]
	return t, ok
}

type brokenSettle struct{ policy.Policy }

func (brokenSettle) Settle(context.Context, policy.Reservation, bool) error {
	return errors.New("connection refused")
}

// A call that could not be settled leaves a line in the log, without the player or the arguments.
func TestAFailedSettleIsLogged(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey { // its digits could look like the quantity below
			return slog.Attr{}
		}
		return a
	}})))
	t.Cleanup(func() { slog.SetDefault(old) })
	f := setup(t, policy.DefaultLimits)
	f.svc.policy = brokenSettle{f.svc.policy}
	who := core.Principal{TenantID: "t", PlayerID: "player-seven"}
	if r := f.svc.Call(context.Background(), who, "sell_resource", json.RawMessage(`{"resource":"water","quantity":77}`)); !r.OK {
		t.Fatalf("result = %+v", r)
	}
	line := buf.String()
	if !strings.Contains(line, "a call was not settled") || !strings.Contains(line, "tool=sell_resource") || !strings.Contains(line, "connection refused") {
		t.Errorf("log = %q", line)
	}
	if strings.Contains(line, "player-seven") || strings.Contains(line, "water") || strings.Contains(line, "77") {
		t.Errorf("the log names the player or the arguments: %q", line)
	}
}
