package auth_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/auth"
	"github.com/Moustafa-Elgammal/gamewarden/internal/auth/oidc"
)

// Every link and every end of one is in the audit log, for the right player, without anything that
// opens a door.
func TestLinksAreRecorded(t *testing.T) {
	const id = "https://idp.example"
	type run struct {
		*env
		studio http.Handler
		client string
		login  *fakeLogin
	}
	secrets := []string{}
	keep := func(s ...string) { secrets = append(secrets, s...) }
	link := func(r *run, scope auth.Scope) map[string]any {
		verifier, ch := pkce()
		ticket := r.ticket("p1")
		u := location(r.t, r.consent(authzParams(r.client, cb, ch), ticket, scope))
		code := u.Query().Get("code")
		m := r.exchange(r.client, cb, code, verifier)
		keep(ticket, strings.ReplaceAll(ticket, "-", ""), code, auth.HashToken(code), m["access_token"].(string), m["refresh_token"].(string))
		return m
	}
	studio := func(r *run, method, path string) {
		w := httptest.NewRecorder()
		r.studio.ServeHTTP(w, signed(method, path, "p1"))
		if w.Code >= 300 {
			r.t.Fatalf("%s %s = %d", method, path, w.Code)
		}
	}
	grantID := func(r *run) string {
		gs, _ := r.store.Grants(context.Background(), "t1", "p1")
		keep(gs[0].ID)
		return gs[0].ID
	}
	tests := []struct {
		name string
		do   func(r *run)
		want []string
	}{
		{"link as coach", func(r *run) { link(r, auth.ScopeCoach) }, []string{"player.grant.coach"}},
		{"link as operator", func(r *run) { link(r, auth.ScopeOperator) }, []string{"player.grant.operator"}},
		{"revoke one", func(r *run) { link(r, auth.ScopeCoach); studio(r, "DELETE", "/v1/studio/grants/"+grantID(r)) },
			[]string{"player.grant.coach", "player.grant.revoke"}},
		{"revoke all", func(r *run) { link(r, auth.ScopeCoach); studio(r, "DELETE", "/v1/studio/grants") },
			[]string{"player.grant.coach", "player.grant.revoke"}},
		{"nothing to revoke", func(r *run) { studio(r, "DELETE", "/v1/studio/grants") }, nil},
		{"refresh token reused", func(r *run) {
			m := link(r, auth.ScopeCoach)
			for range 2 {
				_, _ = r.tokenPost(url.Values{"grant_type": {"refresh_token"}, "client_id": {r.client}, "refresh_token": {m["refresh_token"].(string)}})
			}
		}, []string{"player.grant.coach", "player.grant.reuse"}},
		{"sign-in and logout at the provider", func(r *run) {
			_, ch := pkce()
			r.login.result = oidc.Result{Issuer: id, Subject: "sub-1", Player: "p1", Payload: payloadFor(r.client, cb, ch, auth.ScopeOperator)}
			location(r.t, r.oidcCallback())
			if w := r.do(func() *http.Request {
				q := httptest.NewRequest("POST", auth.OIDCBackchannelLogoutPath, strings.NewReader("logout_token=x.y.z"))
				q.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				return q
			}()); w.Code != 200 {
				r.t.Fatalf("logout = %d", w.Code)
			}
		}, []string{"player.grant.operator", "player.grant.logout"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			secrets = nil
			clk, log, login := newEnv(t).clk, &audit.Memory{}, &fakeLogin{}
			st := auth.NewMemory(clk.now)
			s := auth.NewServer(auth.ServerConfig{Store: st, Issuer: testIssuer, Resource: testResource, Tenant: "t1",
				StudioKeyID: studioKey, StudioSecret: studioSecret, Now: clk.now, Audit: log, OIDC: login,
				OIDCLogout: &fakeLogout{logout: oidc.Logout{Issuer: id, Subject: "sub-1", JTI: "j"}}})
			r := &run{env: &env{t, s.Handler(), st, clk}, studio: s.StudioHandler(), login: login}
			r.client = r.env.client("Agent", cb)
			tc.do(r)

			var got []string
			for _, e := range log.Events() {
				got = append(got, e.Tool)
				if e.Player != "p1" || e.Tenant != "t1" || e.Tier != audit.PlayerTier || e.Outcome != "ok" || len(e.ArgsSHA) != 64 {
					t.Errorf("event = %+v", e)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("events = %v, want %v", got, tc.want)
			}
			b, _ := json.Marshal(log.Events())
			for _, x := range secrets {
				if x == "" || strings.Contains(string(b), x) {
					t.Errorf("the audit log holds %q", x)
				}
			}
		})
	}
}
