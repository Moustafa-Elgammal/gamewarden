package relay

import (
	"context"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/Moustafa-Elgammal/gamewarden/internal/connector"
	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/tracing"
)

type relayConnector struct{ h *Hub }

// NewConnector returns a connector that runs tools on the player's connected game client.
// A player with no socket gets a denied result (client_offline); a lost socket or a timeout
// is a Go error, so the gateway fails closed.
func NewConnector(h *Hub) connector.Connector { return relayConnector{h} }

// Call implements connector.Connector. When ctx carries a span, the call gets a
// gamewarden.relay span with the tool name and the outcome code, never the arguments or the
// client's answer. The trace context is not sent to the game client.
func (c relayConnector) Call(ctx context.Context, p core.Principal, t core.Tool, args map[string]any, idem string) (core.Result, error) {
	ctx, span := tracing.Tracer(ctx).Start(ctx, "gamewarden.relay", trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(tracing.AttrTool.String(t.Name)))
	defer span.End()
	res, err := c.h.Call(ctx, p.TenantID, p.PlayerID, t.Name, args, idem)
	switch {
	case err != nil:
		span.SetStatus(codes.Error, "relay call failed") // never err itself
	case !res.OK:
		span.SetAttributes(tracing.AttrDenied.Bool(true), tracing.AttrCode.String(res.Code))
	}
	return res, err
}
