package oidc_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Moustafa-Elgammal/gamewarden/internal/auth/oidc"
	"github.com/Moustafa-Elgammal/gamewarden/internal/studiosig"
	"github.com/Moustafa-Elgammal/gamewarden/internal/studiosig/redisreplay"
)

func logoutClaims(iss, jti string) map[string]any {
	now := time.Now()
	return map[string]any{
		"iss": iss, "aud": clientID, "iat": now.Unix(), "jti": jti, "sub": "user-1", "sid": "session-1",
		"events": map[string]any{oidc.LogoutEvent: map[string]any{}},
	}
}

type brokenReplay struct{}

func (brokenReplay) Claim(context.Context, string, time.Duration) (bool, error) {
	return false, errors.New("redis: connection refused")
}

// Two replicas that share a replay store accept a logout token once in total. With Redis this is
// the store main uses when --redis-addr is set; the memory store shows the same contract.
func TestBackchannelLogoutReplayAcrossReplicas(t *testing.T) {
	p := newSigningIdP(t)
	key := newRSA(t, "k1")
	p.publish(key.pub)
	v := newVerifier(t, p, nil)
	cfg := oidc.Config{Issuer: p.srv.URL, ClientID: clientID}

	stores := map[string]func(t *testing.T) studiosig.ReplayStore{
		"memory": func(*testing.T) studiosig.ReplayStore { return studiosig.NewMemoryReplay(0, nil) },
		"redis": func(t *testing.T) studiosig.ReplayStore {
			addr := os.Getenv("GAMEWARDEN_TEST_REDIS_ADDR")
			if addr == "" {
				t.Skip("GAMEWARDEN_TEST_REDIS_ADDR not set; run through docker compose run --rm dev")
			}
			c := redis.NewClient(&redis.Options{Addr: addr})
			t.Cleanup(func() { _ = c.Close() })
			return redisreplay.New(c, "gamewarden:test:oidc-logout:"+time.Now().Format("150405.000000000")+":")
		},
	}
	for name, mk := range stores {
		t.Run(name, func(t *testing.T) {
			shared := mk(t)
			a, err := oidc.NewBackchannelLogout(cfg, v, shared, nil)
			if err != nil {
				t.Fatal(err)
			}
			b, _ := oidc.NewBackchannelLogout(cfg, v, shared, nil)
			tok := key.mint(t, logoutClaims(p.srv.URL, "jti-"+name))
			l, err := a.Validate(context.Background(), tok)
			if err != nil || l.Subject != "user-1" || l.SessionID != "session-1" || l.Issuer != p.srv.URL {
				t.Fatalf("replica a: %+v, %v", l, err)
			}
			if _, err := b.Validate(context.Background(), tok); !errors.Is(err, oidc.ErrLogoutReplay) {
				t.Fatalf("replica b accepted a replay: %v", err)
			}
			// The revoke failed on replica a, so it releases the jti: the provider's retry of the
			// same token runs on any replica, once, and then it is a replay again.
			if err := a.Release(context.Background(), l); err != nil {
				t.Fatalf("release: %v", err)
			}
			if _, err := b.Validate(context.Background(), tok); err != nil {
				t.Fatalf("retry after a release was refused: %v", err)
			}
			if _, err := a.Validate(context.Background(), tok); !errors.Is(err, oidc.ErrLogoutReplay) {
				t.Fatalf("a second retry was accepted: %v", err)
			}
		})
	}
}

// A replay cache that cannot answer means no logout is accepted, and a token that fails a check
// does not use up the jti of a genuine one.
func TestBackchannelLogoutReplayCache(t *testing.T) {
	p := newSigningIdP(t)
	key := newRSA(t, "k1")
	p.publish(key.pub)
	v := newVerifier(t, p, nil)
	cfg := oidc.Config{Issuer: p.srv.URL, ClientID: clientID}

	broken, _ := oidc.NewBackchannelLogout(cfg, v, brokenReplay{}, nil)
	if _, err := broken.Validate(context.Background(), key.mint(t, logoutClaims(p.srv.URL, "j1"))); !errors.Is(err, oidc.ErrLogoutUnavailable) {
		t.Fatalf("replay cache down: err = %v, want ErrLogoutUnavailable", err)
	}

	bl, _ := oidc.NewBackchannelLogout(cfg, v, nil, nil)
	bad := logoutClaims(p.srv.URL, "j2")
	bad["nonce"] = "n"
	if _, err := bl.Validate(context.Background(), key.mint(t, bad)); !errors.Is(err, oidc.ErrLogoutToken) {
		t.Fatalf("token with a nonce: err = %v", err)
	}
	if _, err := bl.Validate(context.Background(), key.mint(t, logoutClaims(p.srv.URL, "j2"))); err != nil {
		t.Fatalf("a refused token burned the jti of a good one: %v", err)
	}
}

// CheckLogoutClaims on its own, for the claim rules that need no signature.
func TestCheckLogoutClaims(t *testing.T) {
	now := time.Now()
	cfg := oidc.Config{Issuer: "https://idp.example", ClientID: clientID}
	base := func() oidc.Claims {
		return oidc.Claims{
			Issuer: "https://idp.example", Audience: []string{clientID}, IssuedAt: now, Subject: "u",
			Raw: map[string]any{
				"iss": "https://idp.example", "aud": clientID, "iat": now.Unix(), "jti": "j", "sub": "u",
				"events": map[string]any{oidc.LogoutEvent: map[string]any{}},
			},
		}
	}
	tests := []struct {
		name string
		edit func(c *oidc.Claims)
		ok   bool
	}{
		{"good", func(*oidc.Claims) {}, true},
		{"sid only", func(c *oidc.Claims) { delete(c.Raw, "sub"); c.Raw["sid"] = "s" }, true},
		{"several audiences", func(c *oidc.Claims) { c.Audience = []string{"x", clientID} }, true},
		{"wrong issuer", func(c *oidc.Claims) { c.Issuer = "https://idp.example/" }, false},
		{"no audience", func(c *oidc.Claims) { c.Audience = nil }, false},
		{"azp of another client", func(c *oidc.Claims) { c.Raw["azp"] = "x" }, false},
		{"iat claim missing", func(c *oidc.Claims) { delete(c.Raw, "iat") }, false},
		{"iat just inside the window", func(c *oidc.Claims) { c.IssuedAt = now.Add(-oidc.DefaultLogoutMaxAge) }, true},
		{"iat too old", func(c *oidc.Claims) { c.IssuedAt = now.Add(-oidc.DefaultLogoutMaxAge - 2*time.Minute) }, false},
		{"exp passed", func(c *oidc.Claims) { c.Raw["exp"] = 1; c.Expiry = now.Add(-2 * time.Minute) }, false},
		{"jti too long", func(c *oidc.Claims) { c.Raw["jti"] = string(make([]byte, 300)) }, false},
		{"jti not a string", func(c *oidc.Claims) { c.Raw["jti"] = 7 }, false},
		{"nonce present but empty", func(c *oidc.Claims) { c.Raw["nonce"] = "" }, false},
		{"sid not a string", func(c *oidc.Claims) { c.Raw["sid"] = true }, false},
		{"empty sub, no sid", func(c *oidc.Claims) { c.Raw["sub"] = "" }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := base()
			tt.edit(&c)
			_, err := oidc.CheckLogoutClaims(c, cfg, 0, now)
			if (err == nil) != tt.ok {
				t.Fatalf("err = %v, want ok = %v", err, tt.ok)
			}
			if err != nil && !errors.Is(err, oidc.ErrLogoutToken) {
				t.Fatalf("err = %v, want ErrLogoutToken", err)
			}
		})
	}
}
