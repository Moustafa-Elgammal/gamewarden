package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/connector"
	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
)

// ctxStrictPolicy behaves like a networked store: it refuses work on a cancelled context.
type ctxStrictPolicy struct {
	policy.Policy
	settleOK []bool
}

func (c *ctxStrictPolicy) Settle(ctx context.Context, r policy.Reservation, ok bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.settleOK = append(c.settleOK, ok)
	return c.Policy.Settle(ctx, r, ok)
}

type ctxStrictAudit struct{ events []audit.Event }

func (a *ctxStrictAudit) Record(ctx context.Context, e audit.Event) {
	if ctx.Err() == nil {
		a.events = append(a.events, e)
	}
}

type errConn struct {
	cancel context.CancelFunc
	err    error
}

func (c errConn) Call(context.Context, core.Principal, core.Tool, map[string]any, string) (core.Result, error) {
	if c.cancel != nil {
		c.cancel()
	}
	return core.Result{}, c.err
}

type okConn struct{}

func (okConn) Call(context.Context, core.Principal, core.Tool, map[string]any, string) (core.Result, error) {
	return core.Result{OK: true}, nil
}

// What happens to the reservation follows from one question: is it certain that the game did not act?
func TestConnectorErrorOutcomes(t *testing.T) {
	notSent := func(err error) error { return fmt.Errorf("backend unreachable: %w: %w", connector.ErrNotSent, err) }
	tests := []struct {
		name     string
		cancel   bool
		err      error
		wantKept bool
	}{
		{"caller cancelled in flight", true, context.Canceled, true},
		{"caller deadline in flight", true, context.DeadlineExceeded, true},
		{"an error that says nothing", false, errors.New("unexpected EOF"), true},
		{"refused connection", false, notSent(errors.New("connection refused")), false},
		{"caller cancelled before sending", true, notSent(context.Canceled), false},
	}
	args := json.RawMessage(`{"resource":"food","quantity":100}`)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, err := manifest.Parse(strings.NewReader(doc))
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			conn := errConn{err: tc.err}
			if tc.cancel {
				conn.cancel = cancel
			}
			pol := &ctxStrictPolicy{Policy: policy.NewMemory(policy.DefaultLimits, nil)}
			aud := &ctxStrictAudit{}
			svc := New(m, pol, conn, aud)

			wantCode, wantText, wantAgain := "backend_unavailable", "nothing was changed", ""
			if tc.wantKept {
				wantCode, wantText, wantAgain = "outcome_unknown", "Check the game state", "daily_amount_cap"
			}
			res := svc.Call(ctx, player, "sell_resource", args)
			if res.OK || res.Code != wantCode || !strings.Contains(res.Message, wantText) {
				t.Fatalf("result = %+v", res)
			}
			if len(pol.settleOK) != 1 || pol.settleOK[0] != tc.wantKept {
				t.Errorf("reservation must be settled even when ctx is cancelled, want kept %v, settles = %v", tc.wantKept, pol.settleOK)
			}
			if len(aud.events) != 1 || aud.events[0].Outcome != "error" || aud.events[0].Code != wantCode {
				t.Errorf("audit event must be written even when ctx is cancelled, got %+v", aud.events)
			}
			// The first call took the whole cap of 100.
			again := New(m, pol.Policy, okConn{}, &audit.Memory{}).Call(context.Background(), player, "sell_resource", args)
			if again.Code != wantAgain {
				t.Errorf("next call = %+v, want code %q", again, wantAgain)
			}
		})
	}
}
