package confirm

import (
	"context"
	"errors"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/tracing"
)

// Decide approves (approve true) or denies confirmation id for p under a span named
// gamewarden.confirm.approve or gamewarden.confirm.deny, a child of the span in ctx. Every
// front door that lets a player decide calls it, so they all trace the same way.
//
// The span links to the call that asked, and its own span context is stored as the decision,
// so the retried call can link to it (DECISIONS.md, "Confirmation traces are linked"). It
// carries tenant, player, tool and outcome only: never arguments, their hash or the id. With
// tracing off the span is a no-op and nothing is stored.
func Decide(ctx context.Context, s Store, p core.Principal, id string, approve bool) error {
	name, move := "gamewarden.confirm.deny", s.Deny
	if approve {
		name, move = "gamewarden.confirm.approve", s.Approve
	}
	ctx, span := tracing.Tracer(ctx).Start(ctx, name, trace.WithAttributes(
		tracing.AttrTenant.String(p.TenantID), tracing.AttrPlayer.String(p.PlayerID), tracing.AttrTool.String(core.UnknownTool)))
	defer span.End()
	c, err := move(ctx, p, id, tracing.RecordingTraceparent(span))
	outcome := "ok"
	switch {
	case err == nil:
		// Only now is the confirmation known to be the player's own, so its tool may be named.
		span.SetAttributes(tracing.AttrTool.String(c.Tool))
		tracing.AddLink(span, c.AskTrace, tracing.LinkAsk)
	case errors.Is(err, ErrNotFound):
		outcome = "not_found"
	case errors.Is(err, ErrState):
		outcome = "wrong_state"
	default:
		outcome = "error"
		span.SetStatus(codes.Error, "confirmation_unavailable")
	}
	span.SetAttributes(tracing.AttrOutcome.String(outcome))
	return err
}
