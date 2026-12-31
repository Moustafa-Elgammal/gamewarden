package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/confirm"
	"github.com/Moustafa-Elgammal/gamewarden/internal/connector"
	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
	"github.com/Moustafa-Elgammal/gamewarden/pkg/agentsig"
)

const traceDoc = `{"version":1,"tools":[
 {"name":"get_state","description":"State.","tier":"read","http":{"method":"GET","url":"/state/{city}"},
  "params":{"city":{"type":"string"},"note":{"type":"string","optional":true}}},
 {"name":"sell_resource","description":"Sell.","tier":"medium",
  "caps":{"per_day_amount":100,"amount_param":"quantity"},
  "http":{"method":"POST","url":"/sell"},
  "params":{"resource":{"type":"string","enum":["food","water"]},
            "quantity":{"type":"integer","min":1,"max":1000},
            "note":{"type":"string","optional":true}}},
 {"name":"build","description":"Build.","tier":"medium","confirm":true,
  "http":{"method":"POST","url":"/build"},"params":{"note":{"type":"string","optional":true}}}
]}`

// secretValue looks like a credential. It goes into arguments and comes back from the backend
// in bodies, and must never reach a span.
const secretValue = "sk_live_SECRET7f3a9c0ffee" //nolint:gosec // a fake secret the test must not find in spans

// traceEnv is one gateway with a recording tracer and a backend whose answer the test picks.
type traceEnv struct {
	svc    *Service
	rec    *tracetest.SpanRecorder
	tp     *sdktrace.TracerProvider
	store  *confirm.Memory
	status *int

	mu   sync.Mutex
	seen []string // header values the backend saw that must not be in spans
}

func newTraceEnv(t *testing.T, limits policy.Limits, backendURL string) *traceEnv {
	t.Helper()
	m, err := manifest.Parse(strings.NewReader(traceDoc))
	if err != nil {
		t.Fatal(err)
	}
	e := &traceEnv{rec: tracetest.NewSpanRecorder(), status: new(int)}
	*e.status = 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		e.mu.Lock()
		e.seen = append(e.seen, r.Header.Get(agentsig.HeaderIdempotency), r.Header.Get(agentsig.HeaderSignature))
		st := *e.status
		e.mu.Unlock()
		w.WriteHeader(st)
		// Echo the arguments and the secret back, as a careless backend would.
		_, _ = fmt.Fprintf(w, `{"echo":%q,"token":%q}`, string(body)+r.URL.RawQuery, secretValue) //nolint:gosec // test backend, JSON quoted
	}))
	t.Cleanup(srv.Close)
	if backendURL == "" {
		backendURL = srv.URL
	}
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(e.rec))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	e.tp, e.store = tp, confirm.NewMemory(nil)
	e.svc = New(m, policy.NewMemory(limits, nil),
		connector.NewHTTP(backendURL, "k1", secret, connector.AllowPrivate()), &audit.Memory{},
		WithConfirmations(e.store), WithTracerProvider(tp))
	return e
}

func (e *traceEnv) setStatus(s int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	*e.status = s
}

// lastCall returns the last gamewarden.call span and the names of its direct children in start
// order, plus every span of that trace.
func (e *traceEnv) lastCall(t *testing.T) (sdktrace.ReadOnlySpan, []string, []sdktrace.ReadOnlySpan) {
	t.Helper()
	spans := e.rec.Ended()
	var root sdktrace.ReadOnlySpan
	for _, s := range spans {
		if s.Name() == "gamewarden.call" {
			root = s
		}
	}
	if root == nil {
		t.Fatal("no gamewarden.call span")
	}
	var children []string
	var trace []sdktrace.ReadOnlySpan
	for _, s := range spans {
		if s.SpanContext().TraceID() != root.SpanContext().TraceID() {
			continue
		}
		trace = append(trace, s)
		if s.Parent().SpanID() == root.SpanContext().SpanID() {
			children = append(children, s.Name())
		}
	}
	return root, sortByStart(children, trace), trace
}

func sortByStart(names []string, spans []sdktrace.ReadOnlySpan) []string {
	start := map[string]int64{}
	for _, s := range spans {
		start[s.Name()] = s.StartTime().UnixNano()
	}
	out := append([]string(nil), names...)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && start[out[j]] < start[out[j-1]]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func attrs(s sdktrace.ReadOnlySpan) map[attribute.Key]attribute.Value {
	m := map[attribute.Key]attribute.Value{}
	for _, kv := range s.Attributes() {
		m[kv.Key] = kv.Value
	}
	return m
}

func spanNamed(spans []sdktrace.ReadOnlySpan, name string) sdktrace.ReadOnlySpan {
	for _, s := range spans {
		if s.Name() == name {
			return s
		}
	}
	return nil
}

func TestCallSpans(t *testing.T) {
	sell := `{"resource":"food","quantity":90,"note":"` + secretValue + `"}`
	cases := []struct {
		name       string
		limits     policy.Limits
		prime      int // successful calls made first
		status     int // backend status
		tool, args string
		code       string
		outcome    string
		errStatus  bool
		children   []string
		httpStatus int64 // client span status code, 0 for no client span
	}{
		{name: "success", status: 200, tool: "sell_resource", args: sell, outcome: "ok",
			children: []string{"gamewarden.admit", "gamewarden.validate", "gamewarden.reserve", "gamewarden.backend", "gamewarden.settle", "gamewarden.audit"}, httpStatus: 200},
		{name: "rate limited", limits: policy.Limits{ActionsPerMinute: 1, ReadsPerMinute: 1}, prime: 1, status: 200,
			tool: "sell_resource", args: `{"resource":"food","quantity":1,"note":"` + secretValue + `"}`, code: "rate_limited", outcome: "denied",
			children: []string{"gamewarden.admit", "gamewarden.audit"}},
		{name: "invalid arguments", status: 200, tool: "sell_resource", args: `{"resource":"` + secretValue + `","quantity":1}`,
			code: "invalid_arguments", outcome: "denied", children: []string{"gamewarden.admit", "gamewarden.validate", "gamewarden.audit"}},
		{name: "confirmation required", status: 200, tool: "build", args: `{"note":"` + secretValue + `"}`,
			code: "confirmation_required", outcome: "denied",
			children: []string{"gamewarden.admit", "gamewarden.validate", "gamewarden.confirm", "gamewarden.audit"}},
		{name: "backend failure", status: 500, tool: "sell_resource", args: sell, code: "outcome_unknown", outcome: "error", errStatus: true,
			children: []string{"gamewarden.admit", "gamewarden.validate", "gamewarden.reserve", "gamewarden.backend", "gamewarden.settle", "gamewarden.audit"}, httpStatus: 500},
		{name: "backend rejected", status: 400, tool: "sell_resource", args: sell, code: "backend_rejected", outcome: "denied",
			children: []string{"gamewarden.admit", "gamewarden.validate", "gamewarden.reserve", "gamewarden.backend", "gamewarden.settle", "gamewarden.audit"}, httpStatus: 400},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			limits := tc.limits
			if limits == (policy.Limits{}) {
				limits = policy.DefaultLimits
			}
			e := newTraceEnv(t, limits, "")
			for i := 0; i < tc.prime; i++ {
				if r := e.svc.Call(context.Background(), player, tc.tool, json.RawMessage(`{"resource":"food","quantity":1}`)); !r.OK {
					t.Fatalf("prime: %+v", r)
				}
			}
			e.setStatus(tc.status)
			res := e.svc.Call(context.Background(), player, tc.tool, json.RawMessage(tc.args))
			if res.Code != tc.code {
				t.Fatalf("code = %q, want %q (%+v)", res.Code, tc.code, res)
			}
			root, children, all := e.lastCall(t)
			a := attrs(root)
			if a["gamewarden.outcome"].AsString() != tc.outcome || a["gamewarden.code"].AsString() != tc.code {
				t.Errorf("outcome attrs = %v %v", a["gamewarden.outcome"], a["gamewarden.code"])
			}
			if a["gamewarden.tool"].AsString() != tc.tool || a["gamewarden.tier"].AsString() == "" ||
				a["gamewarden.tenant"].AsString() != "t" || a["gamewarden.player"].AsString() != "p1" ||
				a["gamewarden.args_sha256"].AsString() != audit.HashArgs([]byte(tc.args)) {
				t.Errorf("identity attrs = %v", a)
			}
			if got := a["gamewarden.denied"].AsBool(); got != (tc.outcome == "denied") {
				t.Errorf("denied = %v", got)
			}
			if tc.errStatus {
				if root.Status().Code != codes.Error || root.Status().Description != tc.code {
					t.Errorf("status = %+v, want error %s", root.Status(), tc.code)
				}
			} else if root.Status().Code == codes.Error {
				t.Errorf("an expected outcome must not be a span error: %+v", root.Status())
			}
			if strings.Join(children, ",") != strings.Join(tc.children, ",") {
				t.Errorf("children = %v, want %v", children, tc.children)
			}
			client := spanNamed(all, "POST")
			if tc.httpStatus == 0 {
				if client != nil {
					t.Error("no backend request was expected")
				}
			} else {
				if client == nil {
					t.Fatal("no client span for the backend request")
				}
				if got := attrs(client)["http.response.status_code"].AsInt64(); got != tc.httpStatus {
					t.Errorf("client status code = %d", got)
				}
				if be := spanNamed(all, "gamewarden.backend"); be == nil || client.Parent().SpanID() != be.SpanContext().SpanID() {
					t.Error("the client span must be a child of gamewarden.backend")
				}
				if (client.Status().Code == codes.Error) != tc.errStatus {
					t.Errorf("client status = %+v", client.Status())
				}
			}
			if tc.name == "backend failure" {
				if st := spanNamed(all, "gamewarden.settle"); !attrs(st)["gamewarden.kept"].AsBool() {
					t.Error("a call that may have acted must keep its reservation (kept=true)")
				}
			}
			if tc.name == "backend rejected" {
				if st := spanNamed(all, "gamewarden.settle"); attrs(st)["gamewarden.kept"].AsBool() {
					t.Error("a refused call must release its reservation (kept=false)")
				}
				e.setStatus(200)
				if r := e.svc.Call(context.Background(), player, tc.tool, json.RawMessage(tc.args)); !r.OK {
					t.Fatalf("the refused call must not consume the daily cap: %+v", r)
				}
			}
		})
	}
}

func TestUnknownToolNameStaysOutOfSpans(t *testing.T) {
	e := newTraceEnv(t, policy.DefaultLimits, "")
	res := e.svc.Call(context.Background(), player, secretValue, json.RawMessage(`{}`))
	if res.Code != "unknown_tool" {
		t.Fatal(res)
	}
	root, _, _ := e.lastCall(t)
	if got := attrs(root)["gamewarden.tool"].AsString(); got != core.UnknownTool {
		t.Fatalf("tool = %q, want (unknown)", got)
	}
	assertNoSecrets(t, e.rec.Ended(), secretValue)
}

// TestSpansNeverHoldSecrets runs calls carrying a recognisable secret through every outcome,
// including a GET whose arguments travel in the path and query and a backend that cannot be
// reached (the Go error then quotes the full URL). No span name, attribute, event, link or
// status may contain the secret, the idempotency key or the signature.
func TestSpansNeverHoldSecrets(t *testing.T) {
	get := `{"city":"` + secretValue + `","note":"` + secretValue + `"}`
	sell := `{"resource":"food","quantity":1,"note":"` + secretValue + `"}`

	e := newTraceEnv(t, policy.DefaultLimits, "")
	for _, st := range []int{200, 400, 500} {
		e.setStatus(st)
		e.svc.Call(context.Background(), player, "get_state", json.RawMessage(get))
		e.svc.Call(context.Background(), player, "sell_resource", json.RawMessage(sell))
	}
	e.svc.Call(context.Background(), player, "sell_resource", json.RawMessage(`{"resource":"`+secretValue+`"}`))

	// A confirmation: asked, approved, retried; another asked and denied; decisions on an id
	// that does not exist and on one in the wrong state. The approval spans may name the tool,
	// tenant, player and outcome, never the confirmation id or the hash it is bound to (the audit
	// log stores the hash of the raw arguments, which the call span carries; the whitespace here
	// makes the two hashes differ, so the check means something).
	var bound []string // confirmation ids and the hashes they are bound to
	for i, approve := range []bool{true, false} {
		note := fmt.Sprintf("%s-%d", secretValue, i)
		raw := ` { "note" : "` + note + `" } `
		ask := e.svc.Call(context.Background(), player, "build", json.RawMessage(raw))
		if ask.Code != "confirmation_required" {
			t.Fatalf("ask: %+v", ask)
		}
		id := idOf(t, ask)
		digest := argsDigest(map[string]any{"note": note})
		if digest == audit.HashArgs([]byte(raw)) {
			t.Fatal("test setup: the confirmation hash must differ from the audit hash")
		}
		bound = append(bound, id, digest)
		if err := decideTraced(e, id, approve); err != nil {
			t.Fatal(err)
		}
		e.svc.Call(context.Background(), player, "build", json.RawMessage(raw))
	}
	_ = decideTraced(e, secretValue, true) // not found: the id must not reach a span
	_ = decideTraced(e, bound[2], true)    // wrong state: a denied one cannot be approved
	_ = decideTraced(e, bound[0], false)   // wrong state: consumed
	for _, n := range []string{"gamewarden.confirm.approve", "gamewarden.confirm.deny"} {
		if spanNamed(e.rec.Ended(), n) == nil {
			t.Fatalf("no %s span", n)
		}
	}

	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()
	u := newTraceEnv(t, policy.DefaultLimits, deadURL)
	if r := u.svc.Call(context.Background(), player, "get_state", json.RawMessage(get)); r.Code != "backend_unavailable" {
		t.Fatalf("unreachable backend: %+v", r)
	}

	spans := append(e.rec.Ended(), u.rec.Ended()...)
	if len(spans) < 20 {
		t.Fatalf("only %d spans recorded", len(spans))
	}
	e.mu.Lock()
	forbidden := append(append([]string{secretValue}, e.seen...), bound...)
	e.mu.Unlock()
	if len(forbidden) < 3 {
		t.Fatal("the backend saw no signed requests")
	}
	assertNoSecrets(t, spans, forbidden...)
}

func assertNoSecrets(t *testing.T, spans []sdktrace.ReadOnlySpan, forbidden ...string) {
	t.Helper()
	check := func(where, s string) {
		for _, f := range forbidden {
			if f != "" && strings.Contains(s, f) {
				t.Errorf("%s holds a forbidden value: %q", where, s)
			}
		}
	}
	checkKV := func(where string, kvs []attribute.KeyValue) {
		for _, kv := range kvs {
			check(where+" attribute "+string(kv.Key), string(kv.Key)+"="+kv.Value.String())
		}
	}
	for _, s := range spans {
		check("span name", s.Name())
		checkKV(s.Name(), s.Attributes())
		check(s.Name()+" status", s.Status().Description)
		for _, ev := range s.Events() {
			check(s.Name()+" event", ev.Name)
			checkKV(s.Name()+" event "+ev.Name, ev.Attributes)
		}
		for _, l := range s.Links() {
			checkKV(s.Name()+" link", l.Attributes)
		}
		check(s.Name()+" tracestate", s.SpanContext().TraceState().String())
	}
}
