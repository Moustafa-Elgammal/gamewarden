package gateway

import (
	"context"
	"encoding/json"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"github.com/Moustafa-Elgammal/gamewarden/internal/confirm"
	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
	"github.com/Moustafa-Elgammal/gamewarden/internal/tracing"
)

// decideTraced approves or denies the way a front door does: under a server span of the same
// provider, through confirm.Decide.
func decideTraced(e *traceEnv, id string, approve bool) error {
	ctx, server := e.tp.Tracer(tracing.Name).Start(context.Background(), "POST /v1/confirmations/{id}/approve",
		trace.WithSpanKind(trace.SpanKindServer))
	defer server.End()
	return confirm.Decide(ctx, e.store, player, id, approve)
}

// callSpans returns the gamewarden.call spans in start order and, for each, its
// gamewarden.confirm child (nil when it has none).
func callSpans(spans []sdktrace.ReadOnlySpan) (calls, confirms []sdktrace.ReadOnlySpan) {
	for _, s := range spans {
		if s.Name() == "gamewarden.call" {
			calls = append(calls, s)
		}
	}
	for i := 1; i < len(calls); i++ {
		for j := i; j > 0 && calls[j].StartTime().Before(calls[j-1].StartTime()); j-- {
			calls[j], calls[j-1] = calls[j-1], calls[j]
		}
	}
	for _, c := range calls {
		var found sdktrace.ReadOnlySpan
		for _, s := range spans {
			if s.Name() == "gamewarden.confirm" && s.Parent().SpanID() == c.SpanContext().SpanID() {
				found = s
			}
		}
		confirms = append(confirms, found)
	}
	return calls, confirms
}

// linksTo reports the AttrLink kind of the link from s to target, or "" when there is none.
func linksTo(s sdktrace.ReadOnlySpan, target trace.SpanContext) string {
	for _, l := range s.Links() {
		if l.SpanContext.TraceID() == target.TraceID() && l.SpanContext.SpanID() == target.SpanID() {
			for _, kv := range l.Attributes {
				if kv.Key == tracing.AttrLink {
					return kv.Value.AsString()
				}
			}
			return "unlabelled"
		}
	}
	return ""
}

// TestConfirmationSpansAreLinked follows one confirmation through its three requests: the call
// that asks, the player's decision and the retried call. Each is its own trace; links join them.
func TestConfirmationSpansAreLinked(t *testing.T) {
	cases := []struct {
		name     string
		approve  bool
		decision string // span name of the decision
		retry    string // result code of the retried call
	}{
		{"approved", true, "gamewarden.confirm.approve", ""},
		{"denied", false, "gamewarden.confirm.deny", "confirmation_denied"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newTraceEnv(t, policy.DefaultLimits, "")
			args := json.RawMessage(`{"note":"x"}`)
			ask := e.svc.Call(context.Background(), player, "build", args)
			if ask.Code != "confirmation_required" {
				t.Fatalf("ask: %+v", ask)
			}
			id := idOf(t, ask)
			if err := decideTraced(e, id, tc.approve); err != nil {
				t.Fatal(err)
			}
			retry := e.svc.Call(context.Background(), player, "build", args)
			if retry.Code != tc.retry {
				t.Fatalf("retry: %+v", retry)
			}

			spans := e.rec.Ended()
			calls, confirms := callSpans(spans)
			if len(calls) != 2 || confirms[0] == nil || confirms[1] == nil {
				t.Fatalf("want two calls with a confirm stage, got %d", len(calls))
			}
			asker, retried := calls[0].SpanContext(), confirms[1]
			dec := spanNamed(spans, tc.decision)
			if dec == nil {
				t.Fatalf("no %s span", tc.decision)
			}
			// The decision is a child of the front door's span, in its own trace.
			if server := spanNamed(spans, "POST /v1/confirmations/{id}/approve"); dec.Parent().SpanID() != server.SpanContext().SpanID() {
				t.Error("the decision span must be a child of the front door span")
			}
			traces := map[trace.TraceID]bool{asker.TraceID(): true, dec.SpanContext().TraceID(): true, calls[1].SpanContext().TraceID(): true}
			if len(traces) != 3 {
				t.Errorf("ask, decision and retry must be three traces joined by links, got %d", len(traces))
			}

			if got := linksTo(dec, asker); got != tracing.LinkAsk {
				t.Errorf("decision span: link to the asking call = %q, want %q (links %+v)", got, tracing.LinkAsk, dec.Links())
			}
			if len(dec.Links()) != 1 {
				t.Errorf("decision span: %d links, want 1", len(dec.Links()))
			}
			a := attrs(dec)
			if a["gamewarden.tool"].AsString() != "build" || a["gamewarden.tenant"].AsString() != "t" ||
				a["gamewarden.player"].AsString() != "p1" || a["gamewarden.outcome"].AsString() != "ok" || len(a) != 4 {
				t.Errorf("decision span attributes = %v, want tool, tenant, player, outcome only", a)
			}

			if got := linksTo(retried, asker); got != tracing.LinkAsk {
				t.Errorf("retried confirm span: link to the asking call = %q (links %+v)", got, retried.Links())
			}
			if got := linksTo(retried, dec.SpanContext()); got != tracing.LinkDecision {
				t.Errorf("retried confirm span: link to the decision = %q (links %+v)", got, retried.Links())
			}
			if n := len(confirms[0].Links()); n != 0 {
				t.Errorf("the asking call's confirm span has %d links, want none", n)
			}
		})
	}
}

// TestDecisionSpanOutcomes: a refused decision is traced with its outcome, links to nothing and
// does not name the tool, so a player cannot learn another player's tool from a trace.
func TestDecisionSpanOutcomes(t *testing.T) {
	e := newTraceEnv(t, policy.DefaultLimits, "")
	ask := e.svc.Call(context.Background(), player, "build", json.RawMessage(`{}`))
	id := idOf(t, ask)
	if err := decideTraced(e, id, false); err != nil {
		t.Fatal(err)
	}
	if err := decideTraced(e, id, true); err == nil {
		t.Fatal("approving a denied confirmation must fail")
	}
	if err := decideTraced(e, "no-such-id", true); err == nil {
		t.Fatal("an unknown id must fail")
	}
	var outcomes []string
	for _, s := range e.rec.Ended() {
		if s.Name() != "gamewarden.confirm.approve" {
			continue
		}
		a := attrs(s)
		outcomes = append(outcomes, a["gamewarden.outcome"].AsString())
		if a["gamewarden.tool"].AsString() != core.UnknownTool || len(s.Links()) != 0 {
			t.Errorf("a refused decision must not name the tool or link: %v %+v", a, s.Links())
		}
	}
	if len(outcomes) != 2 || outcomes[0] != "wrong_state" || outcomes[1] != "not_found" {
		t.Fatalf("outcomes = %v", outcomes)
	}
}

// TestNoTraceStoredWithoutTracing: with the no-op tracer, or a tracer that samples the call
// out, the confirmation keeps no span context and the approval links nothing.
func TestNoTraceStoredWithoutTracing(t *testing.T) {
	cases := []struct {
		name string
		opts []Option
	}{
		{"no-op tracer", nil},
		{"sampled out", []Option{WithTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.NeverSample())))}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &traceSpy{Store: confirm.NewMemory(nil)}
			f := setupConfirm(t, store, tc.opts...)
			id := idOf(t, f.call("build", buildArgs))
			if err := confirm.Decide(context.Background(), store, player, id, true); err != nil {
				t.Fatal(err)
			}
			if r := f.call("build", buildArgs); !r.OK {
				t.Fatalf("retry: %+v", r)
			}
			if len(store.passed) != 3 {
				t.Fatalf("store saw %d calls, want gate, approve, gate", len(store.passed))
			}
			for i, v := range append(store.passed, store.returned...) {
				if v != "" {
					t.Errorf("value %d = %q, want nothing stored or returned with tracing off", i, v)
				}
			}
		})
	}
}

// traceSpy records the traceparents the gateway and Decide hand to the store, and the ones the
// store hands back.
type traceSpy struct {
	confirm.Store
	passed, returned []string
}

func (s *traceSpy) Gate(ctx context.Context, p core.Principal, tool, argsSHA, ask string) (confirm.Gate, error) {
	g, err := s.Store.Gate(ctx, p, tool, argsSHA, ask)
	s.passed = append(s.passed, ask)
	s.returned = append(s.returned, g.AskTrace, g.DecisionTrace)
	return g, err
}

func (s *traceSpy) Approve(ctx context.Context, p core.Principal, id, decision string) (confirm.Confirmation, error) {
	c, err := s.Store.Approve(ctx, p, id, decision)
	s.passed = append(s.passed, decision)
	s.returned = append(s.returned, c.AskTrace, c.DecisionTrace)
	return c, err
}
