package adminapi

import (
	"context"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

// Bounds of the list of players with an agent. A page reads every event of its days.
const (
	MaxAgentPlayers    = 1000
	MaxAgentPlayerDays = 31
	maxAfter           = 1024 // bytes of a player id
)

// agentPlayers lists who used an agent from one UTC day to another, both included.
func (h *handler) agentPlayers(w http.ResponseWriter, r *http.Request, _ string) {
	q := r.URL.Query()
	from, errF := time.Parse(time.DateOnly, q.Get("from"))
	to, errT := time.Parse(time.DateOnly, q.Get("to"))
	if errF != nil || errT != nil {
		invalid(w, "from and to must be days such as 2027-01-31")
		return
	}
	end := to.AddDate(0, 0, 1)
	if to.Before(from) || end.After(from.AddDate(0, 0, MaxAgentPlayerDays)) {
		invalid(w, "to must not be before from, and the range at most 31 days")
		return
	}
	limit, ok := number(r, "limit", MaxAgentPlayers, MaxAgentPlayers)
	if !ok {
		invalid(w, "limit must be a positive number")
		return
	}
	after := q.Get("after")
	if len(after) > maxAfter || !utf8.ValidString(after) || strings.ContainsRune(after, 0) {
		invalid(w, "after must be the last player of an earlier page")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	// The players first: a prune in between then shows in oldest_event, although the players are complete.
	rows, err := h.Activity.AgentPlayers(ctx, h.Tenant, after, from, end, limit+1)
	if err != nil {
		unavailable(w, "agent players", err)
		return
	}
	at, err := h.Activity.Oldest(ctx, h.Tenant)
	if err != nil {
		unavailable(w, "oldest event", err)
		return
	}
	rows, more := page(rows, limit)
	out := map[string]any{"from": from.Format(time.DateOnly), "to": to.Format(time.DateOnly), "players": rows, "more": more}
	if !at.IsZero() {
		out["oldest_event"] = at
	}
	reply(w, http.StatusOK, out)
}
