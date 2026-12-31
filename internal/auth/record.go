package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
)

// Audit events about a player's links. Their Player is the player of the grant, and the hash is that of
// the player and the grant id, as for admin.grant.revoke. They hold no code, token or link code.
const (
	AuditGrantCoach    = "player.grant.coach"    // linked an agent, read only
	AuditGrantOperator = "player.grant.operator" // linked an agent that may act
	AuditGrantRevoke   = "player.grant.revoke"   // ended a link in the game
	AuditGrantLogout   = "player.grant.logout"   // ended by a logout at the identity provider
	AuditGrantReuse    = "player.grant.reuse"    // ended because an old refresh token came back
)

// changeTimeout bounds a change of grants that goes on after its caller left.
const changeTimeout = 10 * time.Second

// finish is a context for a change and its audit event. Both happen although the caller leaves: a change
// without its event would be worse.
func finish(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), changeTimeout)
}

func (s *Server) record(ctx context.Context, what string, g Grant) {
	if s.cfg.Audit == nil {
		return
	}
	sum := sha256.Sum256([]byte(g.Player + "\n" + g.ID))
	audit.RecordDetached(ctx, s.cfg.Audit, audit.Event{Time: s.cfg.Now().UTC(), Tenant: g.Tenant, Player: g.Player,
		Tool: what, Tier: audit.PlayerTier, Outcome: "ok", ArgsSHA: hex.EncodeToString(sum[:])})
}
