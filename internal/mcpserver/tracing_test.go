package mcpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/gateway"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
	"github.com/Moustafa-Elgammal/gamewarden/internal/tracing"
)

type traceRT struct{ player, traceparent string }

func (h traceRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("X-Dev-Player", h.player)
	r.Header.Set("traceparent", h.traceparent)
	return http.DefaultTransport.RoundTrip(r)
}

// An agent host that sends a traceparent sees the gateway's spans in its own trace: the MCP
// request's server span joins it, and the tool call's spans sit under that server span.
func TestMCPCallJoinsIncomingTrace(t *testing.T) {
	const traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	m, err := manifest.Parse(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	defer func() { _ = tp.Shutdown(context.Background()) }()
	svc := gateway.New(m, policy.NewMemory(policy.DefaultLimits, nil), &fakeConn{}, &audit.Memory{}, gateway.WithTracerProvider(tp))
	mux := http.NewServeMux()
	mux.Handle("/mcp", tracing.Handler(tp, Handler(svc, DevAuth("t")), tracing.TrustTraceparent()))
	ts := httptest.NewServer(mux)
	defer ts.Close()

	c := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	cs, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   ts.URL + "/mcp",
		HTTPClient: &http.Client{Transport: traceRT{"p1", "00-" + traceID + "-00f067aa0ba902b7-01"}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_state"}); err != nil {
		t.Fatal(err)
	}

	byID := map[trace.SpanID]sdktrace.ReadOnlySpan{}
	var call sdktrace.ReadOnlySpan
	for _, s := range rec.Ended() {
		byID[s.SpanContext().SpanID()] = s
		if s.Name() == "gamewarden.call" {
			call = s
		}
	}
	if call == nil {
		t.Fatal("no gamewarden.call span")
	}
	if call.SpanContext().TraceID().String() != traceID {
		t.Fatalf("call span trace = %s, want the incoming %s", call.SpanContext().TraceID(), traceID)
	}
	server, ok := byID[call.Parent().SpanID()]
	if !ok || server.Name() != "POST /mcp" || server.SpanKind() != trace.SpanKindServer {
		t.Fatalf("the call span's parent must be the MCP server span, got %v", call.Parent())
	}
	if server.Parent().SpanID().String() != "00f067aa0ba902b7" {
		t.Errorf("server span parent = %s", server.Parent().SpanID())
	}
}
