package adminapi

import (
	"context"
	"net/http"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/groups"
)

// Groups is the part of groups.Store used here.
type Groups interface {
	Get(ctx context.Context, tenant, player string) (groups.Member, error)
}

// playerGroup tells in which group a player is. Only the studio's server can change it, see groups.Handler.
func (h *handler) playerGroup(w http.ResponseWriter, r *http.Request, _ string) {
	player := r.URL.Query().Get("player")
	if !groups.ValidPlayer(player) {
		invalid(w, "player must be 1 to 128 printable ASCII characters")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	m, err := h.Groups.Get(ctx, h.Tenant, player)
	if err != nil {
		unavailable(w, "read player group", err)
		return
	}
	out := map[string]any{"player": player, "group": m.Group}
	if !m.Until.IsZero() {
		out["until"] = m.Until.UTC()
	}
	reply(w, http.StatusOK, out)
}
