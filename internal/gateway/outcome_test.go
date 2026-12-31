package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/confirm"
	"github.com/Moustafa-Elgammal/gamewarden/internal/connector"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
)

const outcomeDoc = `{"version":1,"tools":[
 {"name":"sell","description":"Sell.","tier":"medium","confirm":true,
  "caps":{"cooldown_seconds":3600,"per_day_calls":1,"per_day_amount":100,"amount_param":"quantity"},
  "http":{"method":"POST","url":"/sell"},"params":{"quantity":{"type":"integer","min":1,"max":100}}},
 {"name":"look","description":"Look.","tier":"read","caps":{"cooldown_seconds":3600},"http":{"method":"GET","url":"/look"}}]}`

// Every way a game can fail, over a real connection. When the game may have acted, the approval is
// used, the daily caps are kept and the cooldown starts. When it certainly did not, all three are
// given back. The table is in docs/PROTOCOL.md, "When a call counts".
func TestWhatCountsWhenTheGameFails(t *testing.T) {
	cut := func(w http.ResponseWriter, _ *http.Request) { panic(http.ErrAbortHandler) }
	cutAnswer := func(status int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "50")
			w.WriteHeader(status)
			_, _ = w.Write([]byte("{"))
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}
	}
	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
	}
	tests := []struct {
		name     string
		game     http.HandlerFunc // nil: nothing listens
		hangUp   bool             // the caller leaves once the game has the request
		early    bool             // the caller has left before the call
		wantCode string
		wantKept bool
	}{
		{name: "connection refused", wantCode: "backend_unavailable"},
		{name: "caller gone before sending", game: status(200), early: true, wantCode: "backend_unavailable"},
		{name: "refused with 400", game: status(400), wantCode: "backend_rejected"},
		{name: "refused with 409 and a cut answer", game: cutAnswer(409), wantCode: "backend_rejected"},
		{name: "cut before the answer", game: cut, wantCode: "outcome_unknown", wantKept: true},
		{name: "cut during a 200", game: cutAnswer(200), wantCode: "outcome_unknown", wantKept: true},
		{name: "status 500", game: status(500), wantCode: "outcome_unknown", wantKept: true},
		{name: "status 503", game: status(503), wantCode: "outcome_unknown", wantKept: true},
		{name: "redirect", game: status(303), wantCode: "outcome_unknown", wantKept: true},
		{name: "caller hangs up", hangUp: true, wantCode: "outcome_unknown", wantKept: true},
	}
	args := json.RawMessage(`{"quantity":100}`)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, err := manifest.Parse(strings.NewReader(outcomeDoc))
			if err != nil {
				t.Fatal(err)
			}
			got := make(chan struct{}, 10)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				got <- struct{}{}
				if tc.hangUp {
					<-r.Context().Done()
					return
				}
				tc.game(w, r)
			}))
			defer srv.Close()
			if tc.game == nil && !tc.hangUp {
				srv.Close()
			}
			now := time.Now()
			clock := func() time.Time { return now }
			approvals, aud := confirm.NewMemory(clock), &audit.Memory{}
			pol := policy.NewMemory(policy.DefaultLimits, clock)
			svc := New(m, pol, connector.NewHTTP(srv.URL, "k1", secret, connector.AllowPrivate()), aud, WithConfirmations(approvals))
			id := idOf(t, svc.Call(context.Background(), player, "sell", args))
			if _, err := approvals.Approve(context.Background(), player, id, ""); err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.early {
				cancel()
			}
			if tc.hangUp {
				go func() { <-got; cancel() }()
			}
			if res := svc.Call(ctx, player, "sell", args); res.OK || res.Code != tc.wantCode {
				t.Fatalf("result = %+v, want %s", res, tc.wantCode)
			}
			ev := aud.Events()
			if last := ev[len(ev)-1]; last.Code != tc.wantCode || (tc.wantKept && last.Outcome != "error") {
				t.Errorf("audit event = %+v", last)
			}

			// The approval.
			next := New(m, pol, okConn{}, &audit.Memory{}, WithConfirmations(approvals))
			res := next.Call(context.Background(), player, "sell", args)
			if !tc.wantKept {
				if !res.OK {
					t.Fatalf("approval, cap and cooldown must all be given back, got %+v", res)
				}
				return
			}
			if res.Code != "confirmation_required" {
				t.Fatalf("the approval must be used up, got %+v", res)
			}
			// The cooldown, and after it the cap, for a call that is approved again.
			if _, err := approvals.Approve(context.Background(), player, idOf(t, res), ""); err != nil {
				t.Fatal(err)
			}
			if res := next.Call(context.Background(), player, "sell", args); res.Code != "cooldown" {
				t.Fatalf("the cooldown must have started, got %+v", res)
			}
			tool := m.Tools[0]
			tool.Caps.CooldownSeconds = 0
			if _, d, _ := pol.Reserve(context.Background(), player, tool, 1); d.Code != "daily_call_cap" {
				t.Fatalf("the daily cap must be kept, got %+v", d)
			}
		})
	}
}

// A read changes nothing, so a failed one costs nothing and says so.
func TestAFailedReadCostsNothing(t *testing.T) {
	m, err := manifest.Parse(strings.NewReader(outcomeDoc))
	if err != nil {
		t.Fatal(err)
	}
	broken := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if broken {
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	svc := New(m, policy.NewMemory(policy.DefaultLimits, nil), connector.NewHTTP(srv.URL, "k1", secret, connector.AllowPrivate()), &audit.Memory{})
	if res := svc.Call(context.Background(), player, "look", nil); res.Code != "backend_unavailable" || !strings.Contains(res.Message, "nothing was changed") {
		t.Fatalf("got %+v", res)
	}
	broken = false
	if res := svc.Call(context.Background(), player, "look", nil); !res.OK {
		t.Fatalf("no cooldown after a failed read, got %+v", res)
	}
}
