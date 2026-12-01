package oidc

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/studiosig"
)

// LogoutEvent is the event a back-channel logout token must carry in its events claim
// (OpenID Connect Back-Channel Logout 1.0, section 2.4).
const LogoutEvent = "http://schemas.openid.net/event/backchannel-logout"

// DefaultLogoutMaxAge is how old a logout token may be (since iat) and still be accepted. The
// identity provider sends it the moment a session ends, so a few minutes covers delivery and
// clock differences; anything older is refused, which also bounds the replay cache.
const DefaultLogoutMaxAge = 5 * time.Minute

// maxJTI bounds the jti kept in the replay cache.
const maxJTI = 256

// Errors of back-channel logout. ErrLogoutToken and ErrLogoutReplay mean a bad request;
// ErrLogoutUnavailable means the replay cache could not answer and nothing was accepted.
var (
	ErrLogoutToken       = errors.New("oidc: logout token rejected")
	ErrLogoutReplay      = errors.New("oidc: logout token already used")
	ErrLogoutUnavailable = errors.New("oidc: logout replay cache unavailable")
)

// LogoutVerifier authenticates a raw logout token: the signature against the provider's keys
// with the same algorithm allow-list as ID tokens, the issuer and the audience. It must not
// require exp, which a logout token may leave out. GoOIDCVerifier implements it.
type LogoutVerifier interface {
	VerifyLogout(ctx context.Context, rawLogoutToken string) (Claims, error)
}

// Logout is a validated back-channel logout: who the provider says has logged out.
type Logout struct {
	Issuer    string
	Subject   string // empty when the token has only sid
	SessionID string // empty when the token has only sub
	JTI       string
}

// CheckLogoutClaims is the part of logout token validation that needs no cryptography (section
// 2.6, steps 3 to 7): issuer, audience, iat and exp, jti, the logout event, sub or sid, and the
// absence of nonce. maxAge <= 0 means DefaultLogoutMaxAge; cfg.Skew is the clock skew.
func CheckLogoutClaims(c Claims, cfg Config, maxAge time.Duration, now time.Time) (Logout, error) {
	bad := func(why string) (Logout, error) { return Logout{}, fmt.Errorf("%w: %s", ErrLogoutToken, why) }
	skew := cfg.Skew
	if skew <= 0 {
		skew = DefaultSkew
	}
	if maxAge <= 0 {
		maxAge = DefaultLogoutMaxAge
	}
	if c.Issuer == "" || c.Issuer != cfg.Issuer {
		return bad("wrong issuer")
	}
	found := false
	for _, a := range c.Audience {
		found = found || a == cfg.ClientID
	}
	if !found {
		return bad("not for this client")
	}
	if azp, ok := c.Raw["azp"]; ok && azp != cfg.ClientID {
		return bad("authorized party is another client")
	}
	// An ID token carries a nonce and a logout token never does, so a nonce here means someone
	// is posting an ID token (or something else) as a logout token.
	if _, ok := c.Raw["nonce"]; ok {
		return bad("nonce present")
	}
	if _, ok := c.Raw["iat"]; !ok || c.IssuedAt.IsZero() {
		return bad("no iat")
	}
	if c.IssuedAt.After(now.Add(skew)) || now.Sub(c.IssuedAt) > maxAge+skew {
		return bad("iat in the future or too old")
	}
	if _, ok := c.Raw["exp"]; ok && (c.Expiry.IsZero() || !now.Before(c.Expiry.Add(skew))) {
		return bad("expired")
	}
	jti, ok := c.Raw["jti"].(string)
	if !ok || jti == "" || len(jti) > maxJTI {
		return bad("no usable jti")
	}
	events, ok := c.Raw["events"].(map[string]any)
	if !ok {
		return bad("no events object")
	}
	if ev, ok := events[LogoutEvent].(map[string]any); !ok || ev == nil {
		return bad("no back-channel logout event")
	}
	sub, err1 := optString(c.Raw, "sub")
	sid, err2 := optString(c.Raw, "sid")
	if err1 != nil || err2 != nil {
		return bad("sub or sid is not a string")
	}
	if sub == "" && sid == "" {
		return bad("neither sub nor sid")
	}
	return Logout{Issuer: c.Issuer, Subject: sub, SessionID: sid, JTI: jti}, nil
}

// optString reads an optional string claim. Absent is "", any other type is an error.
func optString(raw map[string]any, name string) (string, error) {
	v, ok := raw[name]
	if !ok {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("claim %q is not a string", name)
	}
	return s, nil
}

// BackchannelLogout validates logout tokens from one provider and accepts each at most once.
// It is safe for concurrent use.
type BackchannelLogout struct {
	cfg    Config
	v      LogoutVerifier
	replay studiosig.ReplayStore
	now    func() time.Time
	maxAge time.Duration
}

// NewBackchannelLogout builds a BackchannelLogout. replay remembers each accepted jti; pass a
// shared store (redisreplay) when several replicas serve the endpoint, or nil for one in this
// process. now may be nil.
func NewBackchannelLogout(cfg Config, v LogoutVerifier, replay studiosig.ReplayStore, now func() time.Time) (*BackchannelLogout, error) {
	if v == nil {
		return nil, errors.New("oidc: a LogoutVerifier is required")
	}
	if cfg.Issuer == "" || cfg.ClientID == "" {
		return nil, errors.New("oidc: back-channel logout needs the issuer and the client id")
	}
	if now == nil {
		now = time.Now
	}
	if replay == nil {
		replay = studiosig.NewMemoryReplay(0, now)
	}
	return &BackchannelLogout{cfg: cfg, v: v, replay: replay, now: now, maxAge: DefaultLogoutMaxAge}, nil
}

// Validate checks a raw logout token completely and claims its jti. Only a token that passes
// every check and was never seen before returns no error. Errors wrap ErrLogoutToken or
// ErrLogoutReplay (refuse as a bad request) or ErrLogoutUnavailable (fail closed).
func (b *BackchannelLogout) Validate(ctx context.Context, raw string) (Logout, error) {
	if raw == "" {
		return Logout{}, fmt.Errorf("%w: empty", ErrLogoutToken)
	}
	c, err := b.v.VerifyLogout(ctx, raw)
	if err != nil {
		return Logout{}, fmt.Errorf("%w: %v", ErrLogoutToken, err)
	}
	l, err := CheckLogoutClaims(c, b.cfg, b.maxAge, b.now())
	if err != nil {
		return Logout{}, err
	}
	// Claimed last, so a token that fails a check cannot burn the jti of a real one, and before
	// anything is revoked, so a replay revokes nothing. The window covers every iat accepted.
	skew := b.cfg.Skew
	if skew <= 0 {
		skew = DefaultSkew
	}
	first, err := b.replay.Claim(ctx, logoutKey(l), b.maxAge+2*skew)
	if err != nil {
		return Logout{}, fmt.Errorf("%w: %v", ErrLogoutUnavailable, err)
	}
	if !first {
		return Logout{}, ErrLogoutReplay
	}
	return l, nil
}

func logoutKey(l Logout) string { return "oidc-logout\x00" + l.Issuer + "\x00" + l.JTI }

// Release forgets the jti of a token Validate accepted, for a caller whose revoke then failed: the
// provider's retry of the same token can then run, instead of being refused as a replay while the
// player's agents stay linked. Call it only when nothing was revoked. It fails if the replay
// store cannot forget keys.
func (b *BackchannelLogout) Release(ctx context.Context, l Logout) error {
	r, ok := b.replay.(studiosig.ReplayReleaser)
	if !ok {
		return errors.New("oidc: the logout replay store cannot release a jti")
	}
	return r.Release(ctx, logoutKey(l))
}
