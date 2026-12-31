package relay

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/connector"
	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/gateway"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
)

const relayDoc = `{"version":1,"tools":[
 {"name":"build_farm","description":"Build a farm.","tier":"medium","backend":"relay",
  "params":{"plot":{"type":"integer","min":1,"max":9}}}]}`

// A relay tool runs the whole pipeline: validation, the relay connector, a fake game client
// on the other end, and an audit event. The client sits on replica 1, the call enters on 0.
func TestRelayToolThroughPipeline(t *testing.T) {
	m, err := manifest.Parse(strings.NewReader(relayDoc))
	if err != nil {
		t.Fatal(err)
	}
	r := newRig(t, 2)
	aud := &audit.Memory{}
	svc := gateway.New(m, policy.NewMemory(policy.DefaultLimits, nil),
		connector.Mux{Relay: NewConnector(r.hubs[0])}, aud)
	p := core.Principal{TenantID: "t1", PlayerID: "alice"}

	// Offline: an expected denial, not a crash.
	if res := svc.Call(context.Background(), p, "build_farm", json.RawMessage(`{"plot":3}`)); res.OK || res.Code != "client_offline" {
		t.Fatalf("offline = %+v", res)
	}

	ws := r.dial(1, "alice")
	done := make(chan core.Result, 1)
	go func() {
		done <- svc.Call(context.Background(), p, "build_farm", json.RawMessage(`{"plot":3}`))
	}()
	c := answer(t, ws, map[string]any{"ok": true, "data": map[string]any{"built": "farm"}})
	if c.Tool != "build_farm" || c.Player != "alice" || c.Args["plot"] != float64(3) {
		t.Fatalf("call frame = %+v", c)
	}
	if res := <-done; !res.OK || !strings.Contains(string(res.Data), "farm") {
		t.Fatalf("result = %+v", res)
	}

	// Validation still runs before anything reaches the socket.
	if res := svc.Call(context.Background(), p, "build_farm", json.RawMessage(`{"plot":99}`)); res.OK {
		t.Fatalf("out of range accepted: %+v", res)
	}
}

// A client that has the call and then goes away, or never answers, may have acted: the agent is told
// so and the daily cap is kept. A call the client refused gives it back.
func TestRelayCallThatMayHaveActedCounts(t *testing.T) {
	const doc = `{"version":1,"tools":[{"name":"build_farm","description":"Build a farm.","tier":"medium","backend":"relay",
	  "caps":{"per_day_calls":1}}]}`
	tests := []struct {
		name       string
		client     func(ws *websocket.Conn, id string)
		code, next string
	}{
		{"socket dropped", func(ws *websocket.Conn, _ string) { _ = ws.CloseNow() }, "outcome_unknown", "daily_call_cap"},
		{"no answer", func(*websocket.Conn, string) {}, "outcome_unknown", "daily_call_cap"},
		{"client says bye", func(ws *websocket.Conn, _ string) { writeJSON(t, ws, map[string]any{"type": "bye"}) }, "outcome_unknown", "daily_call_cap"},
		{"client refuses", func(ws *websocket.Conn, id string) {
			writeJSON(t, ws, map[string]any{"type": "result", "id": id, "ok": false, "code": "no_wood"})
		}, "no_wood", "client_offline"},
	}
	for _, tc := range tests {
		for hub, where := range []string{"same replica", "other replica"} {
			t.Run(tc.name+"/"+where, func(t *testing.T) {
				m, err := manifest.Parse(strings.NewReader(doc))
				if err != nil {
					t.Fatal(err)
				}
				r := newRig(t, 2, WithCallTimeout(300*time.Millisecond))
				svc := gateway.New(m, policy.NewMemory(policy.DefaultLimits, nil), connector.Mux{Relay: NewConnector(r.hubs[hub])}, &audit.Memory{})
				p := core.Principal{TenantID: "t1", PlayerID: "alice"}
				ws := r.dial(0, "alice")
				done := make(chan core.Result, 1)
				go func() { done <- svc.Call(context.Background(), p, "build_farm", nil) }()
				var c callFrame
				readJSON(t, ws, &c)
				tc.client(ws, c.ID)
				if res := <-done; res.OK || res.Code != tc.code {
					t.Fatalf("got %+v, want %s", res, tc.code)
				}
				_ = ws.CloseNow()
				waitFor(t, func() bool { _, on, _ := r.bus.Owner(context.Background(), "t1/alice"); return !on })
				if res := svc.Call(context.Background(), p, "build_farm", nil); res.Code != tc.next {
					t.Fatalf("next call: got %+v, want %s", res, tc.next)
				}
			})
		}
	}
}

type labels struct {
	mu   sync.Mutex
	seen []string
}

func (l *labels) ObserveCall(_, outcome string, _ time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seen = append(l.seen, outcome)
}

// What a game client puts in code and message reaches the agent, the audit log and metrics only in a
// bounded form, from this replica and from another one.
func TestClientCodesAreBounded(t *testing.T) {
	m, err := manifest.Parse(strings.NewReader(relayDoc))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, code, message          string
		wantCode, wantLabel, wantMsg string
	}{
		{"own code", "not_enough_wood", "5 wood", "not_enough_wood", "client_error", "5 wood"},
		{"own code in another style", "NotEnough.Wood-2", "", "NotEnough.Wood-2", "client_error", ""},
		{"busy", "client_busy", "", "client_busy", "client_busy", ""},
		{"no code", "", "", "client_error", "client_error", ""},
		{"NUL", "\x00", "a\x00b", "client_error", "client_error", "ab"},
		{"too long", strings.Repeat("a", 65), strings.Repeat("é", 501), "client_error", "client_error", strings.Repeat("é", 500) + "..."},
		{"spaces", "no wood", "", "client_error", "client_error", ""},
		{"a failure of the gateway", "policy_unavailable", "", "client_error", "client_error", ""},
		{"an unknown outcome", "outcome_unknown", "", "client_error", "client_error", ""},
	}
	for _, tc := range tests {
		for hub, where := range []string{"same replica", "other replica"} {
			t.Run(tc.name+"/"+where, func(t *testing.T) {
				r := newRig(t, 2)
				aud, obs := &audit.Memory{}, &labels{}
				svc := gateway.New(m, policy.NewMemory(policy.DefaultLimits, nil), connector.Mux{Relay: NewConnector(r.hubs[hub])}, aud, gateway.WithObserver(obs))
				ws := r.dial(0, "alice")
				done := make(chan core.Result, 1)
				go func() {
					done <- svc.Call(context.Background(), core.Principal{TenantID: "t1", PlayerID: "alice"}, "build_farm", json.RawMessage(`{"plot":3}`))
				}()
				answer(t, ws, map[string]any{"ok": false, "code": tc.code, "message": tc.message})
				res := <-done
				if res.OK || res.Code != tc.wantCode || res.Message != tc.wantMsg {
					t.Errorf("result = %+v", res)
				}
				if ev := aud.Events(); len(ev) != 1 || ev[0].Code != tc.wantCode || ev[0].Outcome != "denied" {
					t.Errorf("audit = %+v", ev)
				}
				if len(obs.seen) != 1 || obs.seen[0] != tc.wantLabel {
					t.Errorf("metric label = %q, want %q", obs.seen, tc.wantLabel)
				}
			})
		}
	}

	// A replica of an earlier version passes on what its client said.
	if got := checked(core.Denied("\x00", "")); got.Code != "client_error" {
		t.Errorf("result of an earlier replica = %+v", got)
	}
}

type relayObs struct {
	mu    sync.Mutex
	conns int
	calls map[string]int
}

func (o *relayObs) Connections(d int) { o.mu.Lock(); o.conns += d; o.mu.Unlock() }
func (o *relayObs) Call(r string) {
	o.mu.Lock()
	if o.calls == nil {
		o.calls = map[string]int{}
	}
	o.calls[r]++
	o.mu.Unlock()
}
func (o *relayObs) snapshot() (int, map[string]int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	c := map[string]int{}
	for k, v := range o.calls {
		c[k] = v
	}
	return o.conns, c
}

func TestHubObserver(t *testing.T) {
	obs := &relayObs{}
	r := newRig(t, 1, WithObserver(obs))
	ctx := context.Background()

	if _, err := r.hubs[0].Call(ctx, "t1", "bob", "x", nil, "i"); err != nil {
		t.Fatal(err)
	}
	ws := r.dial(0, "alice")
	waitFor(t, func() bool { c, _ := obs.snapshot(); return c == 1 })

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = r.hubs[0].Call(ctx, "t1", "alice", "x", nil, "i")
	}()
	answer(t, ws, map[string]any{"ok": true})
	<-done
	go func() {
		_, _ = r.hubs[0].Call(ctx, "t1", "alice", "x", nil, "i")
	}()
	answer(t, ws, map[string]any{"ok": false, "code": "nope"})

	_ = ws.Close(1000, "bye")
	waitFor(t, func() bool { c, _ := obs.snapshot(); return c == 0 })
	waitFor(t, func() bool { _, m := obs.snapshot(); return m["ok"] == 1 && m["denied"] == 1 && m["offline"] == 1 })
}
