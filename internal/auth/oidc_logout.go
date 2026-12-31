package auth

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/auth/oidc"
)

// OIDCBackchannelLogoutPath receives OpenID Connect Back-Channel Logout 1.0 requests. Register
// it, on the gateway's public URL, as the client's back-channel logout URI at the identity
// provider.
const OIDCBackchannelLogoutPath = "/authorize/oidc/backchannel-logout"

// OIDCLogout validates back-channel logout tokens. *oidc.BackchannelLogout implements it.
type OIDCLogout interface {
	// Validate returns who logged out, only for a token that passes every check and was not
	// seen before. See oidc.BackchannelLogout.Validate for the errors.
	Validate(ctx context.Context, rawLogoutToken string) (oidc.Logout, error)
	// Release forgets the jti of a token Validate accepted, when the revoke then failed, so the
	// provider's retry can run. See oidc.BackchannelLogout.Release.
	Release(ctx context.Context, l oidc.Logout) error
}

// logoutFailuresPerMinute is how many bad logout tokens one client address may send in a minute
// (per process) before the endpoint stops verifying its tokens. A forged token with an unknown
// key id makes the verifier fetch the provider's keys again, so this keeps the endpoint from
// becoming a way to flood the provider. A correctly configured provider never fails.
const logoutFailuresPerMinute = 20

// maxLogoutBody bounds the form a provider posts. A logout token is a few kilobytes at most.
const maxLogoutBody = 16 << 10

// storeTimeout bounds the revoke, so the provider gets its answer quickly.
const storeTimeout = 5 * time.Second

func logoutAnswer(w http.ResponseWriter, status int, code string) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Pragma", "no-cache")
	if code == "" {
		w.WriteHeader(status)
		return
	}
	h.Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

// oidcBackchannelLogout revokes the grants consented through OIDC sign-in by the account a
// verified logout token names. Grants made with a link code are never touched.
func (s *Server) oidcBackchannelLogout(w http.ResponseWriter, r *http.Request) {
	if s.cfg.OIDCLogout == nil {
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "back-channel logout is not enabled", http.StatusNotFound)
		return
	}
	addr := s.clientAddr(r)
	if over, wait := s.logoutFails.Over(addr); over {
		w.Header().Set("Retry-After", retryAfter(wait))
		logoutAnswer(w, http.StatusTooManyRequests, "")
		return
	}
	reject := func(why string, err error) {
		_, _, _ = s.logoutFails.Allow(r.Context(), addr)
		s.cfg.Log.Warn("oidc back-channel logout refused", "reason", why, "err", err)
		logoutAnswer(w, http.StatusBadRequest, "invalid_request")
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/x-www-form-urlencoded" {
		reject("content type", err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxLogoutBody)
	if err := r.ParseForm(); err != nil {
		reject("form", err)
		return
	}
	if len(r.PostForm["logout_token"]) != 1 {
		reject("logout_token missing or repeated", nil)
		return
	}
	l, err := s.cfg.OIDCLogout.Validate(r.Context(), r.PostForm.Get("logout_token"))
	switch {
	case errors.Is(err, oidc.ErrLogoutUnavailable):
		// Fail closed: nothing was accepted. The specification answers a failed logout with 400.
		s.cfg.Log.Error("oidc back-channel logout failed", "kind", "replay cache", "err", err)
		logoutAnswer(w, http.StatusBadRequest, "temporarily_unavailable")
		return
	case err != nil:
		reject("token", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), storeTimeout)
	defer cancel()
	ended, err := s.cfg.Store.RevokeOIDC(ctx, s.cfg.Tenant, l.Issuer, l.Subject, l.SessionID)
	if err != nil {
		// Nothing was revoked, so forget the jti: the provider's retry of this token must run, or
		// the player's agents would stay linked. Without a release the retry is refused as a replay.
		rctx, rcancel := context.WithTimeout(context.WithoutCancel(r.Context()), storeTimeout)
		rerr := s.cfg.OIDCLogout.Release(rctx, l)
		rcancel()
		s.cfg.Log.Error("oidc back-channel logout failed", "kind", "store", "err", err, "jti_released", rerr == nil)
		logoutAnswer(w, http.StatusBadRequest, "temporarily_unavailable")
		return
	}
	for _, g := range ended {
		s.record(ctx, AuditGrantLogout, g)
	}
	// sub and sid are opaque identifiers at the provider, logged so an operator can match the
	// provider's own logout record.
	s.cfg.Log.Info("oidc back-channel logout", "sub", l.Subject, "sid", l.SessionID, "grants_revoked", len(ended))
	logoutAnswer(w, http.StatusOK, "")
}
