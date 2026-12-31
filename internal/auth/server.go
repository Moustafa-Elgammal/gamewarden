package auth

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/studiosig"
)

// ServerConfig configures the embedded authorization server.
type ServerConfig struct {
	Store    Store
	Issuer   string // public base URL, no trailing slash, e.g. https://gw.example
	Resource string // the MCP URL tokens are bound to, e.g. https://gw.example/mcp
	Tenant   string // the tenant this process serves
	// MaxScope caps what a player may grant. Coach hides the operator choice on the consent
	// page, rejects scope=operator, and clamps tokens and refreshes to coach. Empty means no cap.
	MaxScope Scope

	// The studio's signing key authenticates the request that mints link tickets,
	// the same way the studio's backend verifies the gateway's calls.
	StudioKeyID  string
	StudioSecret []byte
	// Verifier verifies studio-signed requests and refuses replays. Pass one shared
	// with the confirmations handler so a request cannot be replayed across
	// endpoints. Nil builds one from StudioKeyID and StudioSecret.
	Verifier *studiosig.Verifier

	// RegisterPerHour limits POST /register per client address. 0 means 10, negative disables.
	RegisterPerHour int
	// AttemptLimiter counts link code and sign-in attempts per client address (10 a minute).
	// Nil means one in this process. RegisterLimiter counts registrations per client address
	// (RegisterPerHour an hour); nil means one in this process. With several replicas, pass
	// shared limiters (redislimit) so each replica does not grant its own budget.
	AttemptLimiter  RateLimiter
	RegisterLimiter RateLimiter
	// MaxClients caps the live clients in the store: registration answers 503 while the store
	// holds this many. A client is live while it has an active grant or is younger than the
	// store's client grace period; the store's Prune removes the others. Every replica sharing
	// the store shares the cap (Store.RegisterClientCapped). 0 means 10000, negative disables.
	MaxClients int

	// ClientIPHeader names a header, such as X-Forwarded-For or X-Real-IP, whose first value is
	// used as the client address by the ticket limiter and the registration limiter. Empty means
	// use the connection's RemoteAddr.
	//
	// SECURITY: set this ONLY when the gateway sits behind a reverse proxy that overwrites the
	// header on every request. If clients can reach the gateway directly, or the proxy appends to
	// a client supplied value, any client can choose its own address and evade every limit.
	// A missing or unparsable value falls back to RemoteAddr.
	ClientIPHeader string

	// OIDC, when set, adds "sign in with your game account" to the consent page: the player
	// proves who they are at the studio's identity provider instead of typing a link code. Nil
	// (the default) leaves the consent page and the routes exactly as they were.
	OIDC OIDCLogin

	// OIDCLogout, when set, serves OpenID Connect Back-Channel Logout at
	// OIDCBackchannelLogoutPath: a verified logout token from the identity provider revokes the
	// grants consented through OIDC sign-in by that account. Nil (the default) answers 404.
	OIDCLogout OIDCLogout

	// Audit receives an event for every link a player makes and every one that ends. Nil records none.
	Audit audit.Auditor

	// Log receives operator facing events, today the reason an OIDC sign-in failed (the agent
	// only ever sees "sign-in failed"). Nil discards them. It never receives tokens, codes or
	// cookies.
	Log *slog.Logger

	Now func() time.Time // nil means time.Now
}

// Server is the embedded authorization server.
type Server struct {
	cfg      ServerConfig
	attempts RateLimiter // ticket guessing, per client address
	regLimit RateLimiter // POST /register, per client address; nil when disabled
	// logoutFails counts refused back-channel logout tokens per client address, in this process.
	logoutFails *MemoryLimiter
}

// NewServer builds the authorization server.
func NewServer(cfg ServerConfig) *Server {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	cfg.Issuer = strings.TrimRight(cfg.Issuer, "/")
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.RegisterPerHour == 0 {
		cfg.RegisterPerHour = 10
	}
	if cfg.MaxClients == 0 {
		cfg.MaxClients = 10000
	}
	if cfg.Verifier == nil {
		cfg.Verifier = studiosig.New(studiosig.Config{KeyID: cfg.StudioKeyID, Secret: cfg.StudioSecret, Now: cfg.Now})
	}
	s := &Server{cfg: cfg, attempts: cfg.AttemptLimiter, regLimit: cfg.RegisterLimiter,
		logoutFails: NewMemoryLimiter(logoutFailuresPerMinute, time.Minute, cfg.Now)}
	if s.attempts == nil {
		s.attempts = NewMemoryLimiter(AttemptsPerMinute, time.Minute, cfg.Now)
	}
	if cfg.RegisterPerHour < 0 {
		s.regLimit = nil
	} else if s.regLimit == nil {
		s.regLimit = NewMemoryLimiter(cfg.RegisterPerHour, time.Hour, cfg.Now)
	}
	return s
}

// Handler serves the authorization server endpoints.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /.well-known/oauth-authorization-server", cors("", http.HandlerFunc(s.metadata)))
	mux.Handle("OPTIONS /.well-known/oauth-authorization-server", preflight("GET", ""))
	// The protected resource metadata itself is served by ResourceServer.MetadataHandler, which
	// the caller mounts for GET. Preflights for it land here because this handler is mounted at "/".
	mux.Handle("OPTIONS /.well-known/oauth-protected-resource", preflight("GET", ""))
	mux.Handle("OPTIONS /.well-known/oauth-protected-resource/mcp", preflight("GET", ""))
	mux.Handle("POST /register", cors("Retry-After", http.HandlerFunc(s.register)))
	mux.Handle("OPTIONS /register", preflight("POST", "Content-Type"))
	mux.HandleFunc("GET /authorize", s.authorizeForm)
	mux.Handle("POST /authorize", s.ownPage(s.authorizeSubmit))
	// Always registered, so the route list is the same for every configuration. Without an OIDC
	// flow both answer 404 (see oidcEnabled).
	mux.Handle("POST /authorize/oidc", s.ownPage(s.oidcStart))
	mux.HandleFunc("GET /authorize/oidc/callback", s.oidcCallback)
	mux.HandleFunc("POST /authorize/oidc/backchannel-logout", s.oidcBackchannelLogout) // OIDCBackchannelLogoutPath
	mux.Handle("POST /token", cors("", http.HandlerFunc(s.token)))
	mux.Handle("OPTIONS /token", preflight("POST", "Content-Type"))
	mux.HandleFunc("POST /v1/studio/link-tickets", s.mintTicket)
	return mux
}

// ownPage lets a browser send the consent form only from the consent page. Without it any web page could
// send the form for a player who never saw it, and a provider with a live session signs in silently.
// It stands in front of the two form posts only. The other endpoints are for programs (token,
// registration, logout) or are reached from the identity provider (callback) and check their callers
// in their own ways. A request without Sec-Fetch-Site and Origin does not come from a browser and passes.
func (s *Server) ownPage(next http.HandlerFunc) http.Handler {
	c := http.NewCrossOriginProtection()
	// The public address, for a proxy in front that changes the Host header.
	if u, err := url.Parse(s.cfg.Issuer); err == nil && u.Host != "" {
		_ = c.AddTrustedOrigin(u.Scheme + "://" + u.Host)
	}
	c.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		securityHeaders(w, "")
		http.Error(w, "Cannot continue: this form was sent from another page. Start again from your agent.", http.StatusForbidden)
	}))
	return c.Handler(next)
}

const maxBody = 64 << 10

// scopesUpTo lists the scopes a player may choose under the cap.
func scopesUpTo(max Scope) []Scope {
	if max == ScopeCoach {
		return []Scope{ScopeCoach}
	}
	return []Scope{ScopeCoach, ScopeOperator}
}

func (s *Server) metadata(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                         s.cfg.Issuer,
		"authorization_endpoint":                         s.cfg.Issuer + "/authorize",
		"token_endpoint":                                 s.cfg.Issuer + "/token",
		"registration_endpoint":                          s.cfg.Issuer + "/register",
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"scopes_supported":                               scopesUpTo(s.cfg.MaxScope),
		"authorization_response_iss_parameter_supported": true,
	})
}

// register is dynamic client registration (RFC 7591) for public clients.
func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	// Every attempt counts, valid or not, like the ticket limiter.
	if s.regLimit != nil {
		ok, wait, err := s.regLimit.Allow(r.Context(), s.clientAddr(r))
		if err != nil {
			oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "registration is unavailable, try again later")
			return
		}
		if !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
			oauthError(w, http.StatusTooManyRequests, "temporarily_unavailable", "too many registrations from this address, try again later")
			return
		}
	}
	var req struct {
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	if err := dec.Decode(&req); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "body must be JSON with client_name and redirect_uris")
		return
	}
	name := strings.TrimSpace(req.ClientName)
	if name == "" || len(name) > 100 {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "client_name is required, at most 100 characters")
		return
	}
	if !printableText(name) {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "client_name must be printable text without control characters")
		return
	}
	if len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > 10 {
		oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "give between 1 and 10 redirect_uris")
		return
	}
	seen := map[string]bool{}
	for _, u := range req.RedirectURIs {
		if len(u) > maxRedirectURI {
			oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "a redirect_uri is longer than 2048 bytes")
			return
		}
		if err := validRedirectURI(u); err != nil {
			oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", err.Error())
			return
		}
		if seen[u] {
			oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uris must not contain duplicates")
			return
		}
		seen[u] = true
	}
	c := Client{ID: NewID(), Name: name, RedirectURIs: req.RedirectURIs, CreatedAt: s.cfg.Now()}
	// The store checks the cap and inserts in one step. Any store error fails closed.
	err := s.cfg.Store.RegisterClientCapped(r.Context(), c, max(s.cfg.MaxClients, 0))
	switch {
	case errors.Is(err, ErrClientCap):
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "this server is not accepting new client registrations")
		return
	case err != nil:
		s.cfg.Log.Error("register client", "err", err)
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "try again later")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id": c.ID, "client_name": c.Name, "redirect_uris": c.RedirectURIs,
		"token_endpoint_auth_method": "none",
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
	})
}

const maxRedirectURI = 2048

// printableText reports whether s is valid UTF-8 made only of printable characters
// (no control, format or bidi override characters).
func printableText(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// validRedirectURI accepts https URLs and http URLs on a literal loopback address
// (RFC 8252). It rejects fragments, user info and everything else.
func validRedirectURI(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Host == "" {
		return errString("redirect_uris must be absolute URLs")
	}
	if u.Fragment != "" || u.User != nil {
		return errString("redirect_uris must not contain a fragment or user info")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if isLoopback(u.Hostname()) {
			return nil
		}
		return errString("http redirect_uris are only allowed on 127.0.0.1 or [::1]")
	}
	return errString("redirect_uris must use https (or http on loopback)")
}

func isLoopback(host string) bool {
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type errString string

func (e errString) Error() string { return string(e) }

// redirectMatches compares a requested redirect_uri with a registered one. They must be
// identical, except that a registered loopback URI matches any port (RFC 8252 section 7.3).
func redirectMatches(registered, requested string) bool {
	if registered == requested {
		return true
	}
	a, err1 := url.Parse(registered)
	b, err2 := url.Parse(requested)
	if err1 != nil || err2 != nil || a.Scheme != "http" || b.Scheme != "http" {
		return false
	}
	if b.User != nil || b.Fragment != "" {
		return false
	}
	return isLoopback(a.Hostname()) && a.Hostname() == b.Hostname() && a.Path == b.Path && a.RawQuery == b.RawQuery
}

const ticketAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789" // no 0, O, 1, I

// newTicketCode returns a code a player can type: XXXX-XXXX, 40 bits.
func newTicketCode() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	out := make([]byte, 0, 9)
	for i, v := range b {
		if i == 4 {
			out = append(out, '-')
		}
		out = append(out, ticketAlphabet[int(v)%len(ticketAlphabet)])
	}
	return string(out)
}

func normalizeTicket(s string) string {
	s = strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(s)))
	if len(s) != 8 {
		return ""
	}
	for _, c := range s {
		if !strings.ContainsRune(ticketAlphabet, c) {
			return ""
		}
	}
	return s[:4] + "-" + s[4:]
}

// mintTicket lets the studio's backend create a link ticket for a logged-in player.
// The request is signed like every studio call, with the player in X-AG-Player.
func (s *Server) mintTicket(w http.ResponseWriter, r *http.Request) {
	player, _, err := s.cfg.Verifier.Verify(w, r)
	switch {
	case err == nil:
	case errors.Is(err, studiosig.ErrTooLarge):
		oauthError(w, http.StatusRequestEntityTooLarge, "invalid_request", "body too large")
		return
	case errors.Is(err, studiosig.ErrReplay):
		oauthError(w, http.StatusUnauthorized, "invalid_client", "this signed request was already used")
		return
	case errors.Is(err, studiosig.ErrBusy):
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "try again later")
		return
	default:
		oauthError(w, http.StatusUnauthorized, "invalid_client", "a valid studio signature is required")
		return
	}
	code := newTicketCode()
	exp := s.cfg.Now().Add(TicketTTL)
	if err := s.cfg.Store.PutTicket(r.Context(), HashToken(normalizeTicket(code)), s.cfg.Tenant, player, exp); err != nil {
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "try again later")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ticket": code, "expires_at": exp.UTC()})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// oauthError writes an RFC 6749 error response.
func oauthError(w http.ResponseWriter, status int, code, desc string) {
	writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

// clientAddr is the address the limiters key on. With ClientIPHeader unset it is the host of
// RemoteAddr. With it set, it is the first comma separated value of that header, if it parses as
// an IP address, else RemoteAddr. See ServerConfig.ClientIPHeader for the trust requirement.
func (s *Server) clientAddr(r *http.Request) string {
	if h := s.cfg.ClientIPHeader; h != "" {
		first, _, _ := strings.Cut(r.Header.Get(h), ",")
		if a, err := netip.ParseAddr(strings.TrimSpace(first)); err == nil {
			return limitKey(a)
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if a, err := netip.ParseAddr(host); err == nil {
		return limitKey(a)
	}
	return host
}

// limitKey is what stands for one client: an IPv4 address, or the /64 network of an IPv6 address. One
// customer gets at least a whole /64, so single IPv6 addresses would give them a new budget each time.
func limitKey(a netip.Addr) string {
	a = a.Unmap().WithZone("")
	if a.Is4() {
		return a.String()
	}
	p, _ := a.Prefix(64) // cannot fail for an IPv6 address
	return p.String()
}
