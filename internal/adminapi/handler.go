// Package adminapi serves what a studio's staff need to see across all players: linked agents,
// who is active, whose game client is connected, and how much each tool is used. Requests are
// signed (agentsig) with the ADMIN key. The tenant is fixed by the gateway, and the signed
// X-AG-Player names the acting admin, never a filter.
package adminapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/auth"
	"github.com/Moustafa-Elgammal/gamewarden/internal/studiosig"
	"github.com/Moustafa-Elgammal/gamewarden/internal/turns"
)

// Bounds of the list and summary endpoints. The windows are short on purpose: both read every
// audit event inside them.
const (
	DefaultLimit = 50
	MaxLimit     = 200

	DefaultMinutes = 15
	MaxMinutes     = 60
	DefaultHours   = 1
	MaxHours       = 24

	// queryTimeout ends a summary before the server's write timeout, so a slow database gives a
	// clean 503 and is not kept busy.
	queryTimeout = 20 * time.Second
)

// AuditGrantRevoke names the audit event of an admin revoking an agent.
const AuditGrantRevoke = "admin.grant.revoke"

// Grants is the part of auth.Store used here.
type Grants interface {
	AllGrants(ctx context.Context, tenant string, q auth.GrantQuery) ([]auth.Grant, error)
	Client(ctx context.Context, id string) (auth.Client, error)
	RevokeGrant(ctx context.Context, tenant, player, grantID string) error
}

// Activity is the part of audit.Store used here.
type Activity interface {
	ActivePlayers(ctx context.Context, tenant string, since time.Time, limit int) ([]audit.PlayerActivity, error)
	Usage(ctx context.Context, tenant string, since time.Time) ([]audit.ToolUsage, error)
	Calls(ctx context.Context, tenant string, tools []string, from, to time.Time, each func(audit.Call) bool) error
	AgentPlayers(ctx context.Context, tenant, after string, from, to time.Time, limit int) ([]audit.AgentPlayer, error)
	Oldest(ctx context.Context, tenant string) (time.Time, error)
}

// Relay lists connected game clients. relay.Hub implements it.
type Relay interface {
	Players(ctx context.Context, tenant string, limit int) ([]string, error)
}

// Config wires Handler.
type Config struct {
	Tenant   string
	Verifier *studiosig.Verifier // the admin key's
	Grants   Grants
	Activity Activity
	Groups   Groups
	Relay    Relay         // nil when the relay is off: its endpoint then answers 404
	Audit    audit.Auditor // nil: revocations are only logged
	Economy  *Economy      // nil: its endpoint answers 404
	Now      func() time.Time
}

// Handler serves the endpoints. Mount it at /v1/studio/admin/.
//
//	GET    /v1/studio/admin/grants         linked agents, newest first (?player, ?limit, ?cursor)
//	DELETE /v1/studio/admin/grants/{id}    revoke one (?player, required)
//	GET    /v1/studio/admin/players        players active in the last ?minutes
//	GET    /v1/studio/admin/relay/clients  players whose game client is connected
//	GET    /v1/studio/admin/usage          calls per tool in the last ?hours
//	GET    /v1/studio/admin/economy        totals of each tool for the last ?days
//	GET    /v1/studio/admin/player-groups  the group of ?player
//	GET    /v1/studio/admin/agent-players  players whose agents used the game, for gwctl agent-players
//	POST   /v1/studio/admin/limits/preview what other limits would have refused in the last days
func Handler(c Config) http.Handler {
	if c.Now == nil {
		c.Now = time.Now
	}
	h := &handler{Config: c, relay: turns.New(1), preview: turns.New(1), totals: turns.New(1)}
	if c.Economy != nil && c.Economy.Turns != nil {
		h.totals = c.Economy.Turns
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/studio/admin/grants", h.signed(h.grants))
	mux.HandleFunc("DELETE /v1/studio/admin/grants/{id}", h.signed(h.revoke))
	mux.HandleFunc("GET /v1/studio/admin/players", h.signed(h.players))
	mux.HandleFunc("GET /v1/studio/admin/relay/clients", h.signed(h.clients))
	mux.HandleFunc("GET /v1/studio/admin/usage", h.signed(h.usage))
	mux.HandleFunc("GET /v1/studio/admin/economy", h.signed(h.economy))
	mux.HandleFunc("GET /v1/studio/admin/player-groups", h.signed(h.playerGroup))
	mux.HandleFunc("GET /v1/studio/admin/agent-players", h.signed(h.agentPlayers))
	mux.HandleFunc("POST /v1/studio/admin/limits/preview", h.signedRead(h.limitsPreview))
	return mux
}

type handler struct {
	Config
	relay   turns.Turns // the list of all connected clients is read each time, so one at a time
	preview turns.Turns // see limitsPreview
	totals  turns.Turns // see Economy.Turns
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, code string) {
	reply(w, status, map[string]string{"error": code})
}

func invalid(w http.ResponseWriter, detail string) {
	reply(w, http.StatusBadRequest, map[string]string{"error": "invalid_request", "detail": detail})
}

// unavailable logs a store failure and answers 503.
func unavailable(w http.ResponseWriter, what string, err error) {
	slog.Error("admin api", "op", what, "err", err)
	fail(w, http.StatusServiceUnavailable, "temporarily_unavailable")
}

// signed checks the admin signature before next sees the request.
func (h *handler) signed(next func(w http.ResponseWriter, r *http.Request, actor string)) http.HandlerFunc {
	return verified(h.Verifier.Verify, func(w http.ResponseWriter, r *http.Request, actor string, _ []byte) { next(w, r, actor) })
}

type withBody func(w http.ResponseWriter, r *http.Request, actor string, body []byte)

// signedRead is signed for a request that changes nothing although it has a body.
func (h *handler) signedRead(next withBody) http.HandlerFunc {
	return verified(h.Verifier.VerifyRead, next)
}

func verified(verify func(http.ResponseWriter, *http.Request) (string, []byte, error), next withBody) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, body, err := verify(w, r)
		switch {
		case err == nil:
			next(w, r, actor, body)
		case errors.Is(err, studiosig.ErrBusy):
			fail(w, http.StatusServiceUnavailable, "temporarily_unavailable")
		case errors.Is(err, studiosig.ErrTooLarge):
			fail(w, http.StatusRequestEntityTooLarge, "too_large")
		default:
			fail(w, http.StatusUnauthorized, "invalid_client")
		}
	}
}

// number reads a positive query parameter, def when absent, at most limit.
func number(r *http.Request, name string, def, limit int) (int, bool) {
	s := r.URL.Query().Get(name)
	if s == "" {
		return def, true
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0, false
	}
	return min(n, limit), true
}

// page cuts one extra row off a list. The extra row says that there is more.
func page[T any](rows []T, limit int) ([]T, bool) {
	if len(rows) > limit {
		return rows[:limit], true
	}
	if rows == nil {
		rows = []T{} // [] in JSON, not null
	}
	return rows, false
}

type grant struct {
	ID         string     `json:"id"`
	Player     string     `json:"player"`
	ClientID   string     `json:"client_id"`
	ClientName string     `json:"client_name"`
	Scope      auth.Scope `json:"scope"`
	CreatedAt  time.Time  `json:"created_at"`
}

// A cursor is the last row's time and id. The time keeps nanoseconds, because the store compares
// it exactly.
func cursor(g auth.Grant) string {
	return strconv.FormatInt(g.CreatedAt.UnixNano(), 10) + "_" + g.ID
}

func parseCursor(s string) (time.Time, string, bool) {
	ns, id, ok := strings.Cut(s, "_")
	n, err := strconv.ParseInt(ns, 10, 64)
	return time.Unix(0, n).UTC(), id, ok && err == nil && id != ""
}

func (h *handler) grants(w http.ResponseWriter, r *http.Request, _ string) {
	limit, ok := number(r, "limit", DefaultLimit, MaxLimit)
	if !ok {
		invalid(w, "limit must be a positive number")
		return
	}
	q := auth.GrantQuery{Player: r.URL.Query().Get("player"), Limit: limit + 1}
	if c := r.URL.Query().Get("cursor"); c != "" {
		if q.BeforeTime, q.BeforeID, ok = parseCursor(c); !ok {
			invalid(w, "cursor must be next_cursor of an earlier page")
			return
		}
	}
	rows, err := h.Grants.AllGrants(r.Context(), h.Tenant, q)
	if err != nil {
		unavailable(w, "list grants", err)
		return
	}
	rows, more := page(rows, limit)
	names := map[string]string{} // many grants share a client
	out := make([]grant, 0, len(rows))
	for _, g := range rows {
		name, known := names[g.ClientID]
		if !known {
			c, err := h.Grants.Client(r.Context(), g.ClientID)
			if err != nil && !errors.Is(err, auth.ErrNotFound) {
				unavailable(w, "read client", err)
				return
			}
			name = c.Name
			names[g.ClientID] = name
		}
		out = append(out, grant{ID: g.ID, Player: g.Player, ClientID: g.ClientID, ClientName: name, Scope: g.Scope, CreatedAt: g.CreatedAt.UTC()})
	}
	body := map[string]any{"grants": out}
	if more {
		body["next_cursor"] = cursor(rows[len(rows)-1])
	}
	reply(w, http.StatusOK, body)
}

// revoke needs the player as well as the id, so a mixed up id cannot cut off somebody else.
func (h *handler) revoke(w http.ResponseWriter, r *http.Request, actor string) {
	id, player := r.PathValue("id"), r.URL.Query().Get("player")
	if player == "" {
		invalid(w, "player is required")
		return
	}
	// It finishes although the caller leaves: a change without its audit event would be worse.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
	defer cancel()
	err := h.Grants.RevokeGrant(ctx, h.Tenant, player, id)
	switch {
	case errors.Is(err, auth.ErrNotFound):
		fail(w, http.StatusNotFound, "not_found")
		return
	case err != nil:
		unavailable(w, "revoke grant", err)
		return
	}
	slog.Warn("grant revoked by admin", "actor", actor, "player", player, "grant", id)
	if h.Audit != nil {
		sum := sha256.Sum256([]byte(player + "\n" + id))
		audit.RecordDetached(ctx, h.Audit, audit.Event{Time: h.Now().UTC(), Tenant: h.Tenant, Player: actor,
			Tool: AuditGrantRevoke, Tier: audit.AdminTier, Outcome: "ok", ArgsSHA: hex.EncodeToString(sum[:])})
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) players(w http.ResponseWriter, r *http.Request, _ string) {
	limit, okL := number(r, "limit", DefaultLimit, MaxLimit)
	minutes, okM := number(r, "minutes", DefaultMinutes, MaxMinutes)
	if !okL || !okM {
		invalid(w, "limit and minutes must be positive numbers")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	since := h.Now().UTC().Add(-time.Duration(minutes) * time.Minute)
	rows, err := h.Activity.ActivePlayers(ctx, h.Tenant, since, limit+1)
	if err != nil {
		unavailable(w, "active players", err)
		return
	}
	rows, more := page(rows, limit)
	reply(w, http.StatusOK, map[string]any{"since": since, "players": rows, "more": more})
}

func (h *handler) usage(w http.ResponseWriter, r *http.Request, _ string) {
	hours, ok := number(r, "hours", DefaultHours, MaxHours)
	if !ok {
		invalid(w, "hours must be a positive number")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	since := h.Now().UTC().Add(-time.Duration(hours) * time.Hour)
	rows, err := h.Activity.Usage(ctx, h.Tenant, since)
	if err != nil {
		unavailable(w, "usage", err)
		return
	}
	rows, _ = page(rows, len(rows))
	reply(w, http.StatusOK, map[string]any{"since": since, "tools": rows})
}

func (h *handler) clients(w http.ResponseWriter, r *http.Request, _ string) {
	if h.Relay == nil {
		fail(w, http.StatusNotFound, "not_found")
		return
	}
	limit, ok := number(r, "limit", DefaultLimit, MaxLimit)
	if !ok {
		invalid(w, "limit must be a positive number")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	leave, err := h.relay.Wait(ctx)
	if err != nil {
		unavailable(w, "relay clients", err)
		return
	}
	defer leave()
	rows, err := h.Relay.Players(ctx, h.Tenant, limit+1)
	if err != nil {
		unavailable(w, "relay clients", err)
		return
	}
	rows, more := page(rows, limit)
	reply(w, http.StatusOK, map[string]any{"players": rows, "more": more})
}
