package tracing

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

func TestEnabled(t *testing.T) {
	cases := []struct {
		name  string
		force bool
		env   map[string]string
		want  bool
	}{
		{"off by default", false, nil, false},
		{"flag", true, nil, true},
		{"endpoint", false, map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://jaeger:4318"}, true},
		{"traces endpoint", false, map[string]string{"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "http://jaeger:4318/v1/traces"}, true},
		{"sdk disabled wins over flag", true, map[string]string{"OTEL_SDK_DISABLED": "true"}, false},
		{"exporter none wins over endpoint", false, map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://x", "OTEL_TRACES_EXPORTER": "none"}, false},
		{"service name alone does nothing", false, map[string]string{"OTEL_SERVICE_NAME": "gw"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Enabled(tc.force, func(k string) string { return tc.env[k] }); got != tc.want {
				t.Fatalf("Enabled = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestHandlerJoinsIncomingTrace(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	defer func() { _ = tp.Shutdown(context.Background()) }()

	inner := http.NewServeMux()
	var inside trace.SpanContext
	inner.HandleFunc("POST /v1/tools/{name}/call", func(w http.ResponseWriter, r *http.Request) {
		inside = trace.SpanContextFromContext(r.Context())
		w.WriteHeader(http.StatusTeapot)
	})
	inner.HandleFunc("GET /boom", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) })
	srv := httptest.NewServer(Handler(tp, inner, TrustTraceparent()))
	defer srv.Close()

	req, _ := http.NewRequest("POST", srv.URL+"/v1/tools/secret-tool-name/call?x=1", nil)
	req.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	req.Header.Set("tracestate", "vendor=caller-chosen")
	req.Header.Set("baggage", "user=caller-chosen")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	spans := rec.Ended()
	if len(spans) != 1 {
		t.Fatalf("spans = %d", len(spans))
	}
	s := spans[0]
	if s.Name() != "POST /v1/tools/{name}/call" || s.SpanKind() != trace.SpanKindServer {
		t.Errorf("span = %q kind %v; the name must use the route, never the path", s.Name(), s.SpanKind())
	}
	if s.SpanContext().TraceID().String() != "4bf92f3577b34da6a3ce929d0e0e4736" || s.Parent().SpanID().String() != "00f067aa0ba902b7" || !s.Parent().IsRemote() {
		t.Errorf("the span must join the incoming trace: trace %s parent %s", s.SpanContext().TraceID(), s.Parent().SpanID())
	}
	if s.SpanContext().TraceState().Len() != 0 || s.Parent().TraceState().Len() != 0 {
		t.Error("incoming tracestate must be dropped")
	}
	if inside.SpanID() != s.SpanContext().SpanID() {
		t.Error("the handler must run inside the server span")
	}
	want := map[string]string{"http.request.method": "POST", "http.route": "/v1/tools/{name}/call", "http.response.status_code": "418"}
	for _, kv := range s.Attributes() {
		if w, ok := want[string(kv.Key)]; !ok || w != kv.Value.String() {
			t.Errorf("unexpected attribute %s=%s", kv.Key, kv.Value.String())
		}
	}
	if s.Status().Code == codes.Error {
		t.Error("a 4xx is not a server error")
	}

	resp, err = http.Get(srv.URL + "/boom")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	resp, err = http.Get(srv.URL + "/nothing-here")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	spans = rec.Ended()
	if s := spans[1]; s.Name() != "GET /boom" || s.Status().Code != codes.Error || s.Parent().IsValid() {
		t.Errorf("5xx span = %q %+v (parent %v)", s.Name(), s.Status(), s.Parent().IsValid())
	}
	if s := spans[2]; s.Name() != "GET unmatched" {
		t.Errorf("unmatched span = %q", s.Name())
	}
}

func TestMalformedTraceparentStartsANewTrace(t *testing.T) {
	ctx := Extract(context.Background(), http.Header{"Traceparent": {"00-zzzz-yyyy-01"}})
	if trace.SpanContextFromContext(ctx).IsValid() {
		t.Fatal("a malformed traceparent must be ignored")
	}
}

func TestMethodAndRoute(t *testing.T) {
	for in, want := range map[string]string{"GET": "GET", "POST": "POST", "BREW": "_OTHER", "get": "_OTHER", "": "_OTHER"} {
		if got := Method(in); got != want {
			t.Errorf("Method(%q) = %q", in, got)
		}
	}
	for in, want := range map[string]string{"": "unmatched", "/mcp": "/mcp", "POST /v1/tools/{name}/call": "/v1/tools/{name}/call"} {
		if got := Route(in); got != want {
			t.Errorf("Route(%q) = %q", in, got)
		}
	}
}

func TestInjectWritesTraceparentOnly(t *testing.T) {
	h := http.Header{}
	Inject(context.Background(), h)
	if len(h) != 0 {
		t.Fatalf("no span, no header: %v", h)
	}
	ts, _ := trace.ParseTraceState("vendor=x")
	tid, _ := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	sid, _ := trace.SpanIDFromHex("00f067aa0ba902b7")
	sc := trace.NewSpanContext(trace.SpanContextConfig{TraceID: tid, SpanID: sid, TraceFlags: trace.FlagsSampled, TraceState: ts})
	Inject(trace.ContextWithSpanContext(context.Background(), sc), h)
	if len(h) != 1 || h.Get("traceparent") != "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01" {
		t.Fatalf("headers = %v", h)
	}
}

// By default callers are untrusted: a traceparent with the sampled flag set does not make the
// gateway join the caller's trace or trust its sampling decision. The server span starts a new
// trace under the gateway's own sampler and links to the caller's span instead.
func TestHandlerDoesNotTrustIncomingTraceByDefault(t *testing.T) {
	const callerTrace, callerSpan = "4bf92f3577b34da6a3ce929d0e0e4736", "00f067aa0ba902b7"
	cases := []struct {
		name        string
		sampler     sdktrace.Sampler
		wantSpans   int
		traceparent string
	}{
		// The caller asks for sampling (flag 01), the gateway samples nothing: no span.
		{"caller cannot force sampling", sdktrace.ParentBased(sdktrace.NeverSample()), 0, "00-" + callerTrace + "-" + callerSpan + "-01"},
		// The gateway samples everything: a span in a new trace, linked to the caller.
		{"new root linked to the caller", sdktrace.ParentBased(sdktrace.AlwaysSample()), 1, "00-" + callerTrace + "-" + callerSpan + "-00"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := tracetest.NewSpanRecorder()
			tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec), sdktrace.WithSampler(tc.sampler))
			defer func() { _ = tp.Shutdown(context.Background()) }()
			srv := httptest.NewServer(Handler(tp, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {})))
			defer srv.Close()
			req, _ := http.NewRequest("POST", srv.URL+"/mcp", nil)
			req.Header.Set("traceparent", tc.traceparent)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			spans := rec.Ended()
			if len(spans) != tc.wantSpans {
				t.Fatalf("spans = %d, want %d", len(spans), tc.wantSpans)
			}
			if tc.wantSpans == 0 {
				return
			}
			s := spans[0]
			if s.SpanContext().TraceID().String() == callerTrace || s.Parent().IsValid() {
				t.Fatalf("the span joined the caller's trace (trace %s, parent %v); it must be a new root", s.SpanContext().TraceID(), s.Parent())
			}
			links := s.Links()
			if len(links) != 1 || links[0].SpanContext.TraceID().String() != callerTrace || links[0].SpanContext.SpanID().String() != callerSpan {
				t.Fatalf("links = %v, want one link to the caller's span", links)
			}
		})
	}
}

func TestTraceparentRoundTripsIntoALink(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	_, asker := tp.Tracer(Name).Start(context.Background(), "ask")
	tpv := RecordingTraceparent(asker)
	asker.End()
	want := "00-" + asker.SpanContext().TraceID().String() + "-" + asker.SpanContext().SpanID().String() + "-01"
	if tpv != want {
		t.Fatalf("traceparent = %q, want %q", tpv, want)
	}

	_, later := tp.Tracer(Name).Start(context.Background(), "later")
	AddLink(later, tpv, LinkAsk)
	AddLink(later, "", LinkDecision)                 // nothing stored: no link
	AddLink(later, "00-garbage-ff-01", LinkDecision) // malformed: no link
	AddLink(later, "00-00000000000000000000000000000000-0000000000000000-01", LinkDecision)
	later.End()
	links := rec.Ended()[1].Links()
	if len(links) != 1 || links[0].SpanContext.SpanID() != asker.SpanContext().SpanID() ||
		links[0].SpanContext.TraceID() != asker.SpanContext().TraceID() || !links[0].SpanContext.IsSampled() {
		t.Fatalf("links = %+v, want one link to the asking span", links)
	}
	if a := links[0].Attributes; len(a) != 1 || a[0].Key != AttrLink || a[0].Value.AsString() != LinkAsk {
		t.Fatalf("link attributes = %v", a)
	}
}

// With the no-op tracer or a sampled-out span nothing is computed to be stored.
func TestRecordingTraceparentIsEmptyWhenNotRecording(t *testing.T) {
	remote := trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{1}, SpanID: trace.SpanID{2}, TraceFlags: trace.FlagsSampled})
	ctx := trace.ContextWithRemoteSpanContext(context.Background(), remote)
	_, noopSpan := noop.NewTracerProvider().Tracer(Name).Start(ctx, "x") // carries the remote context, records nothing
	if !noopSpan.SpanContext().IsValid() {
		t.Fatal("test setup: the no-op span should carry the parent context")
	}
	never := sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.NeverSample()))
	_, dropped := never.Tracer(Name).Start(context.Background(), "x")
	for name, s := range map[string]trace.Span{"no-op": noopSpan, "sampled out": dropped} {
		if got := RecordingTraceparent(s); got != "" {
			t.Errorf("%s: traceparent = %q, want empty", name, got)
		}
		AddLink(s, "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01", LinkAsk) // must not panic
	}
	if Traceparent(trace.SpanContext{}) != "" {
		t.Error("an invalid span context must give an empty traceparent")
	}
}
