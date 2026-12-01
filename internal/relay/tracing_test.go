package relay

import (
	"context"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
)

func TestRelayCallSpan(t *testing.T) {
	const secretArg = "sk_live_RELAYSECRET42" //nolint:gosec // a fake secret the test must not find in spans
	cases := []struct {
		name    string
		online  bool
		answer  map[string]any
		code    string
		denied  bool
		failure bool
	}{
		{name: "ok", online: true, answer: map[string]any{"ok": true, "data": map[string]any{"echo": secretArg}}},
		{name: "client denied", online: true, answer: map[string]any{"ok": false, "message": "no " + secretArg}, code: "client_error", denied: true},
		{name: "offline", code: "client_offline", denied: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, 1)
			rec := tracetest.NewSpanRecorder()
			tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
			defer func() { _ = tp.Shutdown(context.Background()) }()
			ctx, parent := tp.Tracer("test").Start(context.Background(), "gamewarden.backend")

			conn := NewConnector(r.hubs[0])
			p := core.Principal{TenantID: "t1", PlayerID: "alice"}
			tool := core.Tool{Name: "build", Backend: core.BackendRelay}
			done := make(chan core.Result, 1)
			if tc.online {
				ws := r.dial(0, "alice")
				go func() {
					res, _ := conn.Call(ctx, p, tool, map[string]any{"note": secretArg}, "idem-secret-1")
					done <- res
				}()
				answer(t, ws, tc.answer)
			} else {
				res, _ := conn.Call(ctx, p, tool, map[string]any{"note": secretArg}, "idem-secret-1")
				done <- res
			}
			res := <-done
			parent.End()
			if res.Code != tc.code {
				t.Fatalf("result = %+v", res)
			}
			var span sdktrace.ReadOnlySpan
			for _, s := range rec.Ended() {
				if s.Name() == "gamewarden.relay" {
					span = s
				}
			}
			if span == nil || span.Parent().SpanID() != parent.SpanContext().SpanID() {
				t.Fatal("no gamewarden.relay span under the backend span")
			}
			got := map[string]string{}
			for _, kv := range span.Attributes() {
				v := kv.Value.String()
				got[string(kv.Key)] = v
				if strings.Contains(v, secretArg) || strings.Contains(v, "idem-secret") {
					t.Errorf("attribute %s holds call data: %q", kv.Key, v)
				}
			}
			if got["gamewarden.tool"] != "build" || got["gamewarden.code"] != tc.code || (got["gamewarden.denied"] == "true") != tc.denied {
				t.Errorf("attributes = %v", got)
			}
			if (span.Status().Code == codes.Error) != tc.failure {
				t.Errorf("status = %+v", span.Status())
			}
		})
	}
}
