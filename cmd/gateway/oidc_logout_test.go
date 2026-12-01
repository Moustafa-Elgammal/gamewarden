package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/Moustafa-Elgammal/gamewarden/internal/auth"
	"github.com/Moustafa-Elgammal/gamewarden/internal/auth/oidc"
)

// signInForTokens runs the whole OIDC sign-in for player and returns the agent's access token.
func (g *gatewayRig) signInForTokens(player string) string {
	g.t.Helper()
	clientID, verifier, idpReq, cookies := g.startSignIn()
	g.idp.issue(g.t, g.idp.key, idpReq.Query().Get("nonce"), player)
	w := g.callback(idpReq, cookies)
	back, _ := url.Parse(w.Header().Get("Location"))
	code := back.Query().Get("code")
	if code == "" {
		g.t.Fatalf("sign-in for %s: no code (%d %s)", player, w.Code, w.Header().Get("Location"))
	}
	w = g.do(g.form("POST", "/token", url.Values{
		"grant_type": {"authorization_code"}, "client_id": {clientID}, "redirect_uri": {e2eRedirect},
		"code": {code}, "code_verifier": {verifier}, "resource": {e2eResource},
	}))
	var tok map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &tok)
	at, _ := tok["access_token"].(string)
	if w.Code != 200 || at == "" {
		g.t.Fatalf("token for %s: %d %s", player, w.Code, w.Body)
	}
	return at
}

// linkCodeGrant gives player a grant the way a link code consent does (no OIDC identity) and
// returns its access token.
func (g *gatewayRig) linkCodeGrant(player string) string {
	g.t.Helper()
	gr, err := g.store.UpsertGrant(context.Background(), auth.Grant{Tenant: "t1", Player: player, ClientID: "link-code-client", Resource: e2eResource, Scope: auth.ScopeCoach})
	if err != nil {
		g.t.Fatal(err)
	}
	plain, hash := auth.NewToken()
	if err := g.store.PutAccess(context.Background(), hash, gr.ID, time.Now().Add(auth.AccessTTL)); err != nil {
		g.t.Fatal(err)
	}
	return plain
}

// works reports whether an access token is still accepted by the MCP resource server.
func (g *gatewayRig) works(token string) bool {
	r := httptest.NewRequest("POST", "/mcp", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	_, err := g.rs.Authenticate(r)
	return err == nil
}

// logout posts a back-channel logout request with the given body and content type.
func (g *gatewayRig) logout(body, contentType string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", auth.OIDCBackchannelLogoutPath, strings.NewReader(body))
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	return g.do(r)
}

func (g *gatewayRig) logoutToken(token string) *httptest.ResponseRecorder {
	return g.logout(url.Values{"logout_token": {token}}.Encode(), "application/x-www-form-urlencoded")
}

// logoutClaims is a valid logout token for player, issued now.
func (g *gatewayRig) logoutClaims(player string) map[string]any {
	now := time.Now()
	return map[string]any{
		"iss": g.idp.srv.URL, "aud": "gw-client", "iat": now.Unix(), "exp": now.Add(2 * time.Minute).Unix(),
		"jti": auth.NewID(), "events": map[string]any{oidc.LogoutEvent: map[string]any{}},
		"sub": idpSub(player), "sid": idpSid(player),
	}
}

func signJWT(t *testing.T, alg jose.SignatureAlgorithm, key any, kid string, claims map[string]any) string {
	t.Helper()
	sg, err := jose.NewSigner(jose.SigningKey{Algorithm: alg, Key: jose.JSONWebKey{Key: key, KeyID: kid}},
		(&jose.SignerOptions{}).WithType("logout+jwt"))
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(claims)
	jws, err := sg.Sign(payload)
	if err != nil {
		t.Fatal(err)
	}
	out, err := jws.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func b64url(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// Back-Channel Logout through the gateway as main builds it, with logout tokens signed by the
// identity provider's real RSA key and checked by go-oidc against its JWKS. Every token that
// breaks a rule of section 2.6 answers 400 and revokes nothing; a good one revokes the grants the
// account consented through OIDC sign-in, and never the player's link code grants.
func TestBackchannelLogout(t *testing.T) {
	const player = "player-bcl"
	type tc struct {
		name string
		// token builds what is posted. edit, when token is nil, changes good claims signed by the
		// provider's key.
		edit        func(c map[string]any)
		token       func(g *gatewayRig) string
		body        func(g *gatewayRig) (string, string) // raw body and content type
		wantCode    int
		wantRevoked bool
	}
	del := func(keys ...string) func(map[string]any) {
		return func(c map[string]any) {
			for _, k := range keys {
				delete(c, k)
			}
		}
	}
	set := func(k string, v any) func(map[string]any) { return func(c map[string]any) { c[k] = v } }
	tests := []tc{
		{name: "sub and sid", wantCode: 200, wantRevoked: true},
		{name: "sub only", edit: del("sid"), wantCode: 200, wantRevoked: true},
		{name: "sid only", edit: del("sub"), wantCode: 200, wantRevoked: true},
		{name: "no exp (optional)", edit: del("exp"), wantCode: 200, wantRevoked: true},
		{name: "another account", edit: func(c map[string]any) { c["sub"], c["sid"] = "someone-else", "other-session" }, wantCode: 200},
		{name: "bad signature (unpublished key)", token: func(g *gatewayRig) string {
			other, err := rsa.GenerateKey(rand.Reader, 2048)
			if err != nil {
				t.Fatal(err)
			}
			return signJWT(t, jose.RS256, other, "k1", g.logoutClaims(player))
		}, wantCode: 400},
		{name: "tampered payload", token: func(g *gatewayRig) string {
			parts := strings.Split(signJWT(t, jose.RS256, g.idp.key, "k1", g.logoutClaims("nobody")), ".")
			pl, _ := json.Marshal(g.logoutClaims(player))
			return parts[0] + "." + b64url(pl) + "." + parts[2]
		}, wantCode: 400},
		{name: "wrong iss", edit: set("iss", "https://evil.example"), wantCode: 400},
		{name: "wrong aud", edit: set("aud", "another-client"), wantCode: 400},
		{name: "azp of another client", edit: set("azp", "another-client"), wantCode: 400},
		{name: "missing iat", edit: del("iat"), wantCode: 400},
		{name: "old iat", edit: set("iat", time.Now().Add(-10*time.Minute).Unix()), wantCode: 400},
		{name: "iat in the future", edit: set("iat", time.Now().Add(10*time.Minute).Unix()), wantCode: 400},
		{name: "expired", edit: set("exp", time.Now().Add(-5*time.Minute).Unix()), wantCode: 400},
		{name: "missing jti", edit: del("jti"), wantCode: 400},
		{name: "empty jti", edit: set("jti", ""), wantCode: 400},
		{name: "missing events", edit: del("events"), wantCode: 400},
		{name: "events without the logout event", edit: set("events", map[string]any{"http://schemas.openid.net/event/other": map[string]any{}}), wantCode: 400},
		{name: "logout event not an object", edit: set("events", map[string]any{oidc.LogoutEvent: "yes"}), wantCode: 400},
		{name: "events not an object", edit: set("events", []string{oidc.LogoutEvent}), wantCode: 400},
		{name: "nonce present", edit: set("nonce", "n-1"), wantCode: 400},
		{name: "neither sub nor sid", edit: del("sub", "sid"), wantCode: 400},
		{name: "sub not a string", edit: set("sub", 42), wantCode: 400},
		{name: "an ID token posted as a logout token", token: func(g *gatewayRig) string {
			c := g.logoutClaims(player)
			delete(c, "events")
			c["nonce"] = "n-1"
			return signJWT(t, jose.RS256, g.idp.key, "k1", c)
		}, wantCode: 400},
		{name: "alg none", token: func(g *gatewayRig) string {
			h := b64url([]byte(`{"alg":"none","typ":"logout+jwt"}`))
			pl, _ := json.Marshal(g.logoutClaims(player))
			return h + "." + b64url(pl) + "."
		}, wantCode: 400},
		{name: "HS256 with the client secret", token: func(g *gatewayRig) string {
			return signJWT(t, jose.HS256, []byte("idp-client-secret-padded-to-32-bytes"), "k1", g.logoutClaims(player))
		}, wantCode: 400},
		{name: "not a JWT", token: func(*gatewayRig) string { return "not.a.jwt" }, wantCode: 400},
		{name: "empty logout_token", token: func(*gatewayRig) string { return "" }, wantCode: 400},
		{name: "no logout_token", body: func(*gatewayRig) (string, string) {
			return "other=1", "application/x-www-form-urlencoded"
		}, wantCode: 400},
		{name: "logout_token twice", body: func(g *gatewayRig) (string, string) {
			tok := signJWT(t, jose.RS256, g.idp.key, "k1", g.logoutClaims(player))
			return url.Values{"logout_token": {tok, tok}}.Encode(), "application/x-www-form-urlencoded"
		}, wantCode: 400},
		{name: "JSON instead of a form", body: func(g *gatewayRig) (string, string) {
			tok := signJWT(t, jose.RS256, g.idp.key, "k1", g.logoutClaims(player))
			b, _ := json.Marshal(map[string]string{"logout_token": tok})
			return string(b), "application/json"
		}, wantCode: 400},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := newGatewayRig(t)
			oidcToken := g.signInForTokens(player)
			linkToken := g.linkCodeGrant(player)
			if !g.works(oidcToken) || !g.works(linkToken) {
				t.Fatal("both tokens must work before the logout")
			}
			var w *httptest.ResponseRecorder
			switch {
			case tt.body != nil:
				w = g.logout(tt.body(g))
			case tt.token != nil:
				w = g.logoutToken(tt.token(g))
			default:
				c := g.logoutClaims(player)
				if tt.edit != nil {
					tt.edit(c)
				}
				w = g.logoutToken(signJWT(t, jose.RS256, g.idp.key, "k1", c))
			}
			if w.Code != tt.wantCode {
				t.Fatalf("status = %d (%s), want %d", w.Code, w.Body, tt.wantCode)
			}
			if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", cc)
			}
			if tt.wantCode == 400 && !strings.Contains(w.Body.String(), `"error":"invalid_request"`) {
				t.Errorf("body = %s, want error invalid_request", w.Body)
			}
			if got := !g.works(oidcToken); got != tt.wantRevoked {
				t.Errorf("OIDC grant revoked = %v, want %v", got, tt.wantRevoked)
			}
			if !g.works(linkToken) {
				t.Error("the link code grant of the same player must never be revoked")
			}
		})
	}
}

// A logout token is accepted once. Replayed after the player signed in again, it must not revoke
// the new grant.
func TestBackchannelLogoutReplay(t *testing.T) {
	g := newGatewayRig(t)
	const player = "player-replay"
	first := g.signInForTokens(player)
	tok := signJWT(t, jose.RS256, g.idp.key, "k1", g.logoutClaims(player))
	if w := g.logoutToken(tok); w.Code != 200 || g.works(first) {
		t.Fatalf("first logout: %d, token still works = %v", w.Code, g.works(first))
	}
	second := g.signInForTokens(player)
	w := g.logoutToken(tok)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "invalid_request") {
		t.Fatalf("replayed logout token: %d %s, want 400 invalid_request", w.Code, w.Body)
	}
	if !g.works(second) {
		t.Fatal("a replayed logout token revoked a grant made after it")
	}
}

// Refused tokens are counted per client address; past the budget the endpoint answers 429
// without verifying, so forged tokens cannot make the gateway hammer the provider's JWKS.
func TestBackchannelLogoutThrottlesFailures(t *testing.T) {
	g := newGatewayRig(t)
	for i := 0; i < 20; i++ {
		if w := g.logoutToken("not.a.jwt"); w.Code != 400 {
			t.Fatalf("bad token %d: %d", i, w.Code)
		}
	}
	w := g.logoutToken("not.a.jwt")
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("21st bad token: %d Retry-After=%q, want 429 with Retry-After", w.Code, w.Header().Get("Retry-After"))
	}
}

// Without --oidc-backchannel-logout the route exists and answers 404.
func TestBackchannelLogoutOffByDefault(t *testing.T) {
	idp := newE2EIdP(t)
	t.Setenv(envOIDCClientSecret, "idp-client-secret")
	t.Setenv(envOIDCSessionSecret, goodSession)
	login, logout, err := buildOIDC(context.Background(), discardLog(), oidcOptions{
		Issuer: idp.srv.URL, ClientID: "gw-client", AllowHTTP: true,
	}, "https://gw.example")
	if err != nil || login == nil || logout != nil {
		t.Fatalf("buildOIDC = %v, %v, %v; want a login and no logout", login, logout, err)
	}
	s := auth.NewServer(auth.ServerConfig{Store: auth.NewMemory(nil), Issuer: "https://gw.example", Tenant: "t1", OIDC: login, OIDCLogout: logout})
	r := httptest.NewRequest("POST", auth.OIDCBackchannelLogoutPath, strings.NewReader("logout_token=x"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}

	// The flag alone, without an issuer, is a start error.
	t.Setenv(envOIDCClientSecret, "")
	t.Setenv(envOIDCSessionSecret, "")
	if _, _, err := buildOIDC(context.Background(), discardLog(), oidcOptions{BackchannelLogout: true}, "https://gw.example"); err == nil ||
		!strings.Contains(err.Error(), "--oidc-backchannel-logout") {
		t.Fatalf("flag without an issuer: err = %v", err)
	}
}

func discardLog() *slog.Logger { return slog.New(slog.DiscardHandler) }
