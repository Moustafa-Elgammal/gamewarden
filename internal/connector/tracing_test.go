package connector

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/tracing"
)

// The backend verifies every request with agentsig (see backend()). A traceparent header on the
// request must not break that, and it must name the connector's client span.
func TestTraceparentReachesBackendAndSignatureStillVerifies(t *testing.T) {
	for _, method := range []string{"POST", "GET"} {
		t.Run(method, func(t *testing.T) {
			var got http.Header
			srv := backend(t, func(w http.ResponseWriter, r *http.Request, _ []byte, pl string) {
				if pl != "p1" {
					t.Errorf("player = %q", pl)
				}
				got = r.Header.Clone()
				_, _ = w.Write([]byte(`{}`))
			})
			defer srv.Close()

			rec := tracetest.NewSpanRecorder()
			tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
			defer func() { _ = tp.Shutdown(context.Background()) }()

			// The caller's context carries a tracestate from upstream; it must not be forwarded.
			ts, _ := trace.ParseTraceState("vendor=opaque-upstream-value")
			ctx := tracing.Extract(context.Background(), http.Header{
				"Traceparent": {"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"},
			})
			ctx = trace.ContextWithRemoteSpanContext(ctx, trace.SpanContextFromContext(ctx).WithTraceState(ts))
			ctx, parent := tp.Tracer("test").Start(ctx, "gamewarden.backend")

			c := NewHTTP(srv.URL, "k1", secret, AllowPrivate())
			tool := core.Tool{Name: "sell", HTTP: core.HTTPBinding{Method: method, URL: "/api/{kind}"}}
			res, err := c.Call(ctx, player, tool, map[string]any{"kind": "food", "quantity": 5}, "idem-1")
			parent.End()
			if err != nil || !res.OK {
				t.Fatalf("the signed request with a traceparent must verify: res=%+v err=%v", res, err)
			}

			var client sdktrace.ReadOnlySpan
			for _, s := range rec.Ended() {
				if s.SpanKind() == trace.SpanKindClient {
					client = s
				}
			}
			if client == nil {
				t.Fatal("no client span")
			}
			sc := client.SpanContext()
			want := "00-" + sc.TraceID().String() + "-" + sc.SpanID().String() + "-01"
			if tp := got.Get("traceparent"); tp != want {
				t.Fatalf("traceparent = %q, want %q", tp, want)
			}
			if sc.TraceID().String() != "4bf92f3577b34da6a3ce929d0e0e4736" {
				t.Errorf("the backend call must stay in the caller's trace, got %s", sc.TraceID())
			}
			if got.Get("tracestate") != "" || got.Get("baggage") != "" {
				t.Errorf("only traceparent is propagated, got tracestate=%q baggage=%q", got.Get("tracestate"), got.Get("baggage"))
			}
			if client.Name() != method || client.Status().Code == codes.Error {
				t.Errorf("client span = %s %+v", client.Name(), client.Status())
			}
			for _, kv := range client.Attributes() {
				if v := kv.Value.String(); strings.Contains(v, "food") || strings.Contains(v, "idem-1") || strings.Contains(v, "quantity") {
					t.Errorf("client span attribute %s holds request data: %q", kv.Key, v)
				}
			}
		})
	}
}

// Without a span in the context (tracing off), no header is added.
func TestNoTraceparentWhenTracingIsOff(t *testing.T) {
	var got http.Header
	srv := backend(t, func(w http.ResponseWriter, r *http.Request, _ []byte, _ string) {
		got = r.Header.Clone()
		_, _ = w.Write([]byte(`{}`))
	})
	defer srv.Close()
	c := NewHTTP(srv.URL, "k1", secret, AllowPrivate())
	tool := core.Tool{Name: "x", HTTP: core.HTTPBinding{Method: "POST", URL: "/a"}}
	if res, err := c.Call(context.Background(), player, tool, nil, "i"); err != nil || !res.OK {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if v := got.Get("traceparent"); v != "" {
		t.Fatalf("traceparent = %q with tracing off", v)
	}
}
