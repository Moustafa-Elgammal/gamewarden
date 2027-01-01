package confirm

import (
	"context"
	"encoding/hex"
	"errors"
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

// decisionTimeout bounds each try of a decision. It goes on after its caller left.
const decisionTimeout = 5 * time.Second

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
	if !isID(id) { // also text that a database refuses, which would look like an unclear answer
		return Confirmation{}, ErrNotFound
	}
	try := func() (Confirmation, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), decisionTimeout)
		defer cancel()
		return move(ctx, p, id, trace)
	}
	e := audit.Event{Tenant: p.TenantID, Player: p.PlayerID, Tier: audit.PlayerTier, Outcome: "ok"}
	c, err := try()
	changed := c.Changed // a second tap on the same button decides nothing
	if unclear(err) {
		// The store may have moved it and only its answer got lost. The same decision again changes nothing, and
		// its answer says how things are. Whether the first try or an earlier tap moved it is then
		// not known, so it is recorded: one event too many is better than an approval that nobody can find.
		again, second := try()
		if second != nil {
			e.Time, e.Tool, e.Outcome, e.Code = time.Now().UTC(), name+core.UnknownTool, "error", "outcome_unknown"
			audit.RecordDetached(ctx, s.audit, e)
			return Confirmation{}, err
		}
		c, err, changed = again, nil, true
	}
	if err == nil && changed {
		e.Time, e.Tool, e.ArgsSHA = time.Now().UTC(), name+c.Tool, c.ArgsSHA
		audit.RecordDetached(ctx, s.audit, e)
	}
	return c, err
}

// isID tells whether id has the form of NewID.
func isID(id string) bool {
	b, err := hex.DecodeString(id)
	return err == nil && len(b) == 16
}

// unclear tells an error that may hide a change from an answer of the store.
func unclear(err error) bool {
	return err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrState)
}
