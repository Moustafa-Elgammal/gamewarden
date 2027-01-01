package groups

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/studiosig"
)

// MaxPlayers is how many players one request may name.
const MaxPlayers = 1000

// Names of the audit event of a change. The group follows AuditSet, and the event has no players.
const (
	AuditSet   = "studio.group.set."
	AuditClear = "studio.group.clear"
)

// ValidPlayer reports whether a player id is one that the gateway can sign: 1 to 128 printable ASCII characters.
func ValidPlayer(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for i := range len(id) {
		if id[i] < 0x20 || id[i] > 0x7e {
			return false
		}
	}
	return true
}

// Config wires Handler.
type Config struct {
	Tenant   string
	Verifier *studiosig.Verifier // the studio key's, which also bounds the body
	Store    Store
	Known    func(group string) bool // whether the active manifest names a group
	Audit    audit.Auditor           // nil: changes are only logged
	Now      func() time.Time
}

// Handler serves the endpoint with which the studio's server says who is in a group.
//
//	PUT /v1/studio/player-groups   {"players":["p1"],"group":"subscriber","until":"2027-02-01T00:00:00Z"}
//
// The signed X-AG-Player names the server or the job that asks. It is not a player.
func Handler(c Config) http.Handler {
	if c.Now == nil {
		c.Now = time.Now
	}
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /v1/studio/player-groups", c.put)
	return mux
}

type request struct {
	Players []string   `json:"players"`
	Group   *string    `json:"group"` // left out by mistake it must not take players out
	Until   *time.Time `json:"until"`
}

func (c Config) parse(body []byte) (req request, problem string) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return req, `body must be {"players":["..."],"group":"...","until":"2027-02-01T00:00:00Z"}`
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return req, "unexpected data after the body"
	}
	if n := len(req.Players); n < 1 || n > MaxPlayers {
		return req, fmt.Sprintf("players must name 1 to %d players", MaxPlayers)
	}
	for i, p := range req.Players {
		if !ValidPlayer(p) {
			return req, fmt.Sprintf("players[%d] must be 1 to 128 printable ASCII characters", i)
		}
	}
	if req.Group == nil {
		return req, `group is required, "" takes the players out of their group`
	}
	if req.Until != nil {
		switch until := req.Until.UTC(); {
		case *req.Group == "":
			return req, "until needs a group"
		case !until.After(c.Now()):
			return req, "until must be in the future"
		case until.Year() > 9999: // cannot be written as RFC 3339
			return req, "until is too far in the future"
		default:
			until = until.Truncate(time.Microsecond) // what Postgres keeps
			req.Until = &until
		}
	}
	return req, ""
}

func (c Config) put(w http.ResponseWriter, r *http.Request) {
	actor, body, err := c.Verifier.Verify(w, r)
	switch {
	case err == nil:
	case errors.Is(err, studiosig.ErrBusy):
		fail(w, http.StatusServiceUnavailable, "temporarily_unavailable", "")
		return
	case errors.Is(err, studiosig.ErrTooLarge):
		fail(w, http.StatusRequestEntityTooLarge, "too_large", "")
		return
	default:
		fail(w, http.StatusUnauthorized, "invalid_client", "")
		return
	}
	req, problem := c.parse(body)
	if problem != "" {
		fail(w, http.StatusBadRequest, "invalid_request", problem)
		return
	}
	group, event := *req.Group, AuditClear
	if group != "" {
		if !c.Known(group) {
			fail(w, http.StatusUnprocessableEntity, "unknown_group", fmt.Sprintf("the active manifest has no group %.80q", group))
			return
		}
		event = AuditSet + group
	}
	slices.Sort(req.Players)
	players := slices.Compact(req.Players)
	var until time.Time
	out := map[string]any{"players": len(players), "group": group}
	if req.Until != nil {
		until = *req.Until
		out["until"] = until
	}
	// It finishes although the caller leaves: a change without its audit event would be worse.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
	defer cancel()
	if err := c.Store.Set(ctx, c.Tenant, group, until, players); err != nil {
		slog.Error("groups of players were not changed", "actor", actor, "group", group, "players", len(players), "err", err)
		fail(w, http.StatusServiceUnavailable, "temporarily_unavailable", "")
		return
	}
	slog.Info("groups of players changed", "actor", actor, "group", group, "players", len(players), "until", until)
	if c.Audit != nil {
		audit.RecordDetached(ctx, c.Audit, audit.Event{Time: c.Now().UTC(), Tenant: c.Tenant, Player: actor, Tool: event,
			Tier: audit.AdminTier, Outcome: "ok", ArgsSHA: audit.HashArgs(body)})
	}
	reply(w, http.StatusOK, out)
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, code, detail string) {
	out := map[string]string{"error": code}
	if detail != "" {
		out["detail"] = detail
	}
	reply(w, status, out)
}
