package confirm

import (
	"context"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
)

// Audit events of a player's decision. The name of the tool follows, for example
// player.approve.sell_resource.
const (
	AuditApprove = "player.approve."
	AuditDeny    = "player.deny."
)

// decisionTimeout bounds a decision that goes on after its caller left.
const decisionTimeout = 10 * time.Second

// Audited is s with an audit event for every approval and denial that changes something, whichever front
// door the player uses. A decision finishes although the caller leaves: a change without its event would be worse.
func Audited(s Store, a audit.Auditor) Store { return audited{s, a} }

type audited struct {
	Store
	audit audit.Auditor
}

func (s audited) Approve(ctx context.Context, p core.Principal, id, trace string) (Confirmation, error) {
	return s.decide(ctx, p, id, trace, AuditApprove, s.Store.Approve)
}

func (s audited) Deny(ctx context.Context, p core.Principal, id, trace string) (Confirmation, error) {
	return s.decide(ctx, p, id, trace, AuditDeny, s.Store.Deny)
}

func (s audited) decide(ctx context.Context, p core.Principal, id, trace, name string,
	move func(context.Context, core.Principal, string, string) (Confirmation, error)) (Confirmation, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), decisionTimeout)
	defer cancel()
	c, err := move(ctx, p, id, trace)
	if err == nil && c.Changed { // a second tap on the same button decides nothing
		audit.RecordDetached(ctx, s.audit, audit.Event{Time: time.Now().UTC(), Tenant: p.TenantID, Player: p.PlayerID,
			Tool: name + c.Tool, Tier: audit.PlayerTier, Outcome: "ok", ArgsSHA: c.ArgsSHA})
	}
	return c, err
}
