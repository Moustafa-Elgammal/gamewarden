// Package tracing sets up OpenTelemetry traces for the gateway: an OTLP over HTTP exporter
// configured by the standard OTEL_* environment variables, W3C traceparent in and out, and a
// server span for the front doors.
//
// Tracing is off unless Enabled says otherwise. Off, nothing here runs: the gateway keeps the
// no-op tracer and no traceparent is read or sent.
//
// Privacy: spans carry only the attribute keys defined in this package and the HTTP method,
// route template and status code. Never arguments, results, messages, error text, tokens,
// tickets, signatures, idempotency keys, confirmation ids, headers or secrets (DECISIONS.md,
// "Distributed tracing with OpenTelemetry"). Span links, which tie a confirmation's ask,
// decision and retried call together, carry only AttrLink.
package tracing

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// Name is the instrumentation scope of every gamewarden span.
const Name = "github.com/Moustafa-Elgammal/gamewarden"

// Span attributes. These, plus the HTTP ones set here and in the connector, are the only
// attributes the gateway puts on spans.
const (
	AttrTool    = attribute.Key("gamewarden.tool")        // manifest name, or core.UnknownTool
	AttrTier    = attribute.Key("gamewarden.tier")        // tool tier
	AttrTenant  = attribute.Key("gamewarden.tenant")      // tenant id
	AttrPlayer  = attribute.Key("gamewarden.player")      // player id, as the audit log stores it
	AttrArgsSHA = attribute.Key("gamewarden.args_sha256") // the audit hash of the raw arguments
	AttrOutcome = attribute.Key("gamewarden.outcome")     // ok, denied or error (the audit outcome)
	AttrCode    = attribute.Key("gamewarden.code")        // result code when not ok
	AttrDenied  = attribute.Key("gamewarden.denied")      // true for an expected denial
	AttrBackend = attribute.Key("gamewarden.backend")     // http or relay
	AttrKept    = attribute.Key("gamewarden.kept")        // settle: the reservation was kept
	AttrLink    = attribute.Key("gamewarden.link")        // on a span link: ask or decision
)

// Link kinds, the values of AttrLink. A confirmation ties three requests together with links:
// the call that asked, the approval or denial (the decision), and the retried call.
const (
	LinkAsk      = "ask"
	LinkDecision = "decision"
)

// Enabled reports whether tracing should run: forced by the flag, or an OTLP endpoint is set in
// the environment. OTEL_SDK_DISABLED=true or OTEL_TRACES_EXPORTER=none turn it off whatever
// else is set.
func Enabled(force bool, getenv func(string) string) bool {
	if strings.EqualFold(strings.TrimSpace(getenv("OTEL_SDK_DISABLED")), "true") {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(getenv("OTEL_TRACES_EXPORTER")), "none") {
		return false
	}
	return force || getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != "" || getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") != ""
}

// Setup builds a tracer provider that batches spans to an OTLP over HTTP endpoint. The exporter
// and the sampler read the standard environment variables (OTEL_EXPORTER_OTLP_*,
// OTEL_TRACES_SAMPLER, OTEL_TRACES_SAMPLER_ARG). The service name is gamewarden unless
// OTEL_SERVICE_NAME or OTEL_RESOURCE_ATTRIBUTES says otherwise. Call Shutdown on the provider
// before exit to flush the last spans.
func Setup(ctx context.Context, version string) (*sdktrace.TracerProvider, error) {
	exp, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, err
	}
	// Later detectors win, so the environment overrides the defaults set here. Plain attributes
	// (no schema URL) avoid a schema conflict between detectors.
	res, err := resource.New(ctx,
		resource.WithAttributes(attribute.String("service.name", "gamewarden"), attribute.String("service.version", version)),
		resource.WithTelemetrySDK(),
		resource.WithFromEnv(),
	)
	if err != nil {
		return nil, err
	}
	return sdktrace.NewTracerProvider(sdktrace.WithBatcher(exp), sdktrace.WithResource(res)), nil
}

var tc propagation.TraceContext

// Extract returns ctx carrying the remote span context of a W3C traceparent header, so the
// spans that follow join the caller's trace. tracestate and baggage are dropped: they are
// opaque values chosen by the caller. A missing or malformed header leaves ctx as it is.
func Extract(ctx context.Context, h http.Header) context.Context {
	sc := trace.SpanContextFromContext(tc.Extract(ctx, propagation.HeaderCarrier(h)))
	if !sc.IsValid() {
		return ctx
	}
	return trace.ContextWithRemoteSpanContext(ctx, sc.WithTraceState(trace.TraceState{}))
}

// Inject sets the traceparent header for the span in ctx, and nothing else (no tracestate, no
// baggage). Without a valid span context it does nothing.
func Inject(ctx context.Context, h http.Header) {
	sc := trace.SpanContextFromContext(ctx)
	if !sc.IsValid() {
		return
	}
	m := propagation.MapCarrier{}
	tc.Inject(trace.ContextWithSpanContext(ctx, sc.WithTraceState(trace.TraceState{})), m)
	if v := m.Get("traceparent"); v != "" {
		h.Set("traceparent", v)
	}
}

// Traceparent returns the W3C traceparent of sc ("00-<trace id>-<span id>-<flags>"), or "" when
// sc is not valid. It is how a span context is kept in a store for a later span link.
func Traceparent(sc trace.SpanContext) string {
	if !sc.IsValid() {
		return ""
	}
	m := propagation.MapCarrier{}
	tc.Inject(trace.ContextWithSpanContext(context.Background(), sc.WithTraceState(trace.TraceState{})), m)
	return m.Get("traceparent")
}

// RecordingTraceparent returns Traceparent of span when it is recording, otherwise "". With
// the no-op tracer or a sampled-out span there is nothing to link to later, so nothing is kept.
func RecordingTraceparent(span trace.Span) string {
	if !span.IsRecording() {
		return ""
	}
	return Traceparent(span.SpanContext())
}

// AddLink links span to the span context in traceparent (as Traceparent wrote it), with
// AttrLink set to kind. An empty or malformed value, or a span that is not recording, adds
// nothing.
func AddLink(span trace.Span, traceparent, kind string) {
	if traceparent == "" || !span.IsRecording() {
		return
	}
	sc := trace.SpanContextFromContext(tc.Extract(context.Background(), propagation.MapCarrier{"traceparent": traceparent}))
	if !sc.IsValid() {
		return
	}
	span.AddLink(trace.Link{SpanContext: sc, Attributes: []attribute.KeyValue{AttrLink.String(kind)}})
}

// Tracer returns the gamewarden tracer of the provider behind the span in ctx. Code below the
// gateway (connectors, the relay) uses it, so it needs no provider of its own: with tracing off
// the span is a no-op and so is the tracer.
func Tracer(ctx context.Context) trace.Tracer {
	return trace.SpanFromContext(ctx).TracerProvider().Tracer(Name)
}

// Method returns m if it is a standard HTTP method, otherwise "_OTHER", so a client cannot put
// an arbitrary string in a span name.
func Method(m string) string {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodConnect, http.MethodOptions, http.MethodTrace:
		return m
	}
	return "_OTHER"
}

// HandlerOption configures Handler.
type HandlerOption func(*handlerConfig)

type handlerConfig struct{ trust bool }

// TrustTraceparent makes an incoming traceparent the parent of the server span, so the gateway's
// spans join the caller's trace and the caller's sampled flag decides whether they are recorded.
// Use it only when the callers are trusted, for example an agent host you run in front of the
// gateway. Without it, a caller could force every one of its requests to be traced.
func TrustTraceparent() HandlerOption { return func(c *handlerConfig) { c.trust = true } }

// Handler wraps a front door with a server span named "<method> <route>". The route is the
// ServeMux pattern that served the request (for example "/mcp" or "/v1/tools/{name}/call"),
// never the request path, which can carry names and ids; with no pattern it is "unmatched".
//
// By default the callers are untrusted (agents): an incoming traceparent does not become the
// parent. The server span starts a new trace, so the gateway's own sampler decides, and it
// carries a link to the caller's span, so the two traces can still be joined in a backend. With
// TrustTraceparent the incoming traceparent is the parent instead. The span records the method,
// the route and the status code, and a 5xx sets the error status.
func Handler(tp trace.TracerProvider, next http.Handler, opts ...HandlerOption) http.Handler {
	var cfg handlerConfig
	for _, o := range opts {
		o(&cfg)
	}
	tr := tp.Tracer(Name)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method := Method(r.Method)
		start := []trace.SpanStartOption{
			trace.WithSpanKind(trace.SpanKindServer),
			trace.WithAttributes(attribute.String("http.request.method", method)),
		}
		parent := r.Context()
		if remote := Extract(r.Context(), r.Header); cfg.trust {
			parent = remote
		} else if sc := trace.SpanContextFromContext(remote); sc.IsValid() {
			// A new root: the caller's trace id and sampled flag decide nothing here.
			start = append(start, trace.WithNewRoot(), trace.WithLinks(trace.Link{SpanContext: sc}))
		}
		ctx, span := tr.Start(parent, method, start...)
		defer span.End()
		sw := &statusWriter{ResponseWriter: w}
		r2 := r.WithContext(ctx)
		next.ServeHTTP(sw, r2) // a ServeMux inside next sets r2.Pattern
		route := Route(r2.Pattern)
		span.SetName(method + " " + route)
		code := sw.code
		if code == 0 {
			code = http.StatusOK
		}
		span.SetAttributes(attribute.String("http.route", route), attribute.Int("http.response.status_code", code))
		if code >= 500 {
			span.SetStatus(codes.Error, strconv.Itoa(code))
		}
	})
}

// Route returns the path part of a ServeMux pattern ("POST /v1/tools/{name}/call" gives
// "/v1/tools/{name}/call"), or "unmatched" for an empty pattern.
func Route(pattern string) string {
	if pattern == "" {
		return "unmatched"
	}
	if i := strings.IndexByte(pattern, ' '); i >= 0 {
		pattern = strings.TrimSpace(pattern[i+1:])
	}
	return pattern
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(c int) {
	if w.code == 0 {
		w.code = c
	}
	w.ResponseWriter.WriteHeader(c)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// Flush passes through, so a streaming response still streams.
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the real writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
