package relay

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"

	"github.com/coder/websocket"

	"github.com/Moustafa-Elgammal/gamewarden/internal/studiosig"
)

// HandlerOption configures Handler.
type HandlerOption func(*websocket.AcceptOptions)

// WithOriginPatterns allows browser clients (for example Unity WebGL) from these origins.
// Without it, requests that carry an Origin header must be same origin. Native game
// clients send no Origin and are unaffected. A pattern is a host ("game.example",
// "*.game.example", "127.0.0.1:8000") or, to pin the scheme too, an origin
// ("https://game.example"). Check patterns with ParseOriginPatterns first.
func WithOriginPatterns(p ...string) HandlerOption {
	return func(o *websocket.AcceptOptions) { o.OriginPatterns = p }
}

// ParseOriginPatterns splits a comma separated list of origin patterns (the
// --relay-allowed-origins flag) and rejects malformed ones, so a typo fails at startup
// instead of refusing every browser. "*" alone is refused: it would let any page open a
// socket with a ticket it got hold of.
func ParseOriginPatterns(list string) ([]string, error) {
	var out []string
	for _, p := range strings.Split(list, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		host := p
		if i := strings.Index(p, "://"); i >= 0 {
			host = p[i+3:]
		}
		// A host of only wildcards, dots and colons ("*", "*.*", "*:*") matches almost every
		// page: it would let any site open a socket with a ticket it got hold of.
		if strings.Trim(host, "*?.:") == "" {
			return nil, fmt.Errorf("origin pattern %q allows almost every page; list your game's origins", p)
		}
		if host == "" || strings.Contains(host, "/") {
			return nil, fmt.Errorf("origin pattern %q: use a host or scheme://host[:port], no path", p)
		}
		if _, err := path.Match(p, ""); err != nil {
			return nil, fmt.Errorf("origin pattern %q: %w", p, err)
		}
		out = append(out, p)
	}
	return out, nil
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// Handler serves GET /v1/relay/connect. The ticket comes from "Authorization: Bearer"
// (preferred) or the ?ticket= query parameter. It is checked before the upgrade.
func Handler(h *Hub, t *Tickets, opts ...HandlerOption) http.Handler {
	ao := &websocket.AcceptOptions{}
	for _, o := range opts {
		o(ao)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/relay/connect", func(w http.ResponseWriter, r *http.Request) {
		ticket := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			ticket = r.URL.Query().Get("ticket")
		}
		tenant, player, err := t.Verify(ticket)
		if err != nil {
			reply(w, http.StatusUnauthorized, map[string]string{"error": "invalid_ticket"})
			return
		}
		ws, err := websocket.Accept(w, r, ao)
		if err != nil {
			return // Accept already wrote the response
		}
		h.Serve(r.Context(), tenant, player, ws)
	})
	return mux
}

// MintHandler serves POST /v1/studio/relay/tickets. The studio's backend signs the request
// (agentsig, studio key); the signed X-AG-Player is the player the ticket is for.
func MintHandler(t *Tickets, v *studiosig.Verifier, tenant string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/studio/relay/tickets", func(w http.ResponseWriter, r *http.Request) {
		player, _, err := v.Verify(w, r)
		switch {
		case err == nil:
		case errors.Is(err, studiosig.ErrBusy):
			reply(w, http.StatusServiceUnavailable, map[string]string{"error": "temporarily_unavailable"})
			return
		case errors.Is(err, studiosig.ErrTooLarge):
			reply(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "too_large"})
			return
		default:
			reply(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
			return
		}
		ticket, exp := t.Mint(tenant, player)
		reply(w, http.StatusCreated, map[string]any{"ticket": ticket, "expires_at": exp.UTC()})
	})
	return mux
}
