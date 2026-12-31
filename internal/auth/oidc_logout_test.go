package auth_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/auth"
	"github.com/Moustafa-Elgammal/gamewarden/internal/auth/oidc"
)

type fakeLogout struct {
	logout   oidc.Logout
	err      error
	calls    int
	released int
}

func (f *fakeLogout) Release(context.Context, oidc.Logout) error {
	f.released++
	return nil
}

func (f *fakeLogout) Validate(context.Context, string) (oidc.Logout, error) {
	f.calls++
	return f.logout, f.err
}

// failingRevoke is a store whose RevokeOIDC cannot reach its database.
type failingRevoke struct {
	*auth.Memory
	calls int
}

func (f *failingRevoke) RevokeOIDC(context.Context, string, string, string, string) ([]auth.Grant, error) {
	f.calls++
	return nil, errors.New("connection refused")
}

func postLogout(h http.Handler) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", auth.OIDCBackchannelLogoutPath, strings.NewReader("logout_token=x.y.z"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.RemoteAddr = "192.0.2.1:1234"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// The handler never answers 200 unless the token was validated and the revoke succeeded: a replay
// cache or store failure is an error (fail closed), and a refused token never reaches the store.
func TestBackchannelLogoutFailsClosed(t *testing.T) {
	ok := oidc.Logout{Issuer: "https://idp.example", Subject: "sub-1", JTI: "j"}
	tests := []struct {
		name      string
		validate  *fakeLogout
		storeDown bool
		wantCode  int
		wantErr   string
		wantStore int // RevokeOIDC calls on the failing store
		wantRel   int // jti releases: only when the revoke failed, so the provider's retry can run
	}{
		{"accepted", &fakeLogout{logout: ok}, false, 200, "", 0, 0},
		{"store down", &fakeLogout{logout: ok}, true, 400, "temporarily_unavailable", 1, 1},
		{"replay cache down", &fakeLogout{err: oidc.ErrLogoutUnavailable}, true, 400, "temporarily_unavailable", 0, 0},
		{"bad token", &fakeLogout{err: oidc.ErrLogoutToken}, true, 400, "invalid_request", 0, 0},
		{"replayed token", &fakeLogout{err: oidc.ErrLogoutReplay}, true, 400, "invalid_request", 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mem := auth.NewMemory(nil)
			st := &failingRevoke{Memory: mem}
			var store auth.Store = mem
			if tt.storeDown {
				store = st
			}
			s := auth.NewServer(auth.ServerConfig{Store: store, Issuer: testIssuer, Tenant: "t1", OIDCLogout: tt.validate})
			w := postLogout(s.Handler())
			if w.Code != tt.wantCode || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("status = %d, Cache-Control = %q; want %d and no-store", w.Code, w.Header().Get("Cache-Control"), tt.wantCode)
			}
			if tt.wantErr != "" && !strings.Contains(w.Body.String(), `"error":"`+tt.wantErr+`"`) {
				t.Errorf("body = %s, want error %s", w.Body, tt.wantErr)
			}
			if st.calls != tt.wantStore {
				t.Errorf("RevokeOIDC called %d times, want %d", st.calls, tt.wantStore)
			}
			if tt.validate.released != tt.wantRel {
				t.Errorf("jti released %d times, want %d", tt.validate.released, tt.wantRel)
			}
		})
	}
}

// A logout revokes the OIDC grants of the account, by sub, and leaves the same player's link code
// grant and other accounts alone.
func TestBackchannelLogoutRevokesOnlyOIDCGrants(t *testing.T) {
	ctx := context.Background()
	st := auth.NewMemory(nil)
	mk := func(player, client string, link *auth.OIDCLink) string {
		g, _ := st.UpsertGrant(ctx, auth.Grant{Tenant: "t1", Player: player, ClientID: client, Resource: testResource, Scope: auth.ScopeCoach})
		if link != nil {
			if err := st.LinkOIDC(ctx, g.ID, *link); err != nil {
				t.Fatal(err)
			}
		}
		_ = st.PutAccess(ctx, "acc-"+g.ID, g.ID, time.Now().Add(time.Hour))
		return "acc-" + g.ID
	}
	viaOIDC := mk("alice", "c1", &auth.OIDCLink{Issuer: "https://idp.example", Subject: "sub-1", Session: "s1"})
	viaCode := mk("alice", "c2", nil)
	other := mk("bob", "c1", &auth.OIDCLink{Issuer: "https://idp.example", Subject: "sub-2", Session: "s2"})
	s := auth.NewServer(auth.ServerConfig{Store: st, Issuer: testIssuer, Tenant: "t1",
		OIDCLogout: &fakeLogout{logout: oidc.Logout{Issuer: "https://idp.example", Subject: "sub-1", SessionID: "s9", JTI: "j"}}})
	if w := postLogout(s.Handler()); w.Code != 200 {
		t.Fatalf("status = %d", w.Code)
	}
	if _, err := st.Access(ctx, viaOIDC); !errors.Is(err, auth.ErrNotFound) {
		t.Error("the OIDC grant must be revoked")
	}
	for name, tok := range map[string]string{"link code grant": viaCode, "another account": other} {
		if _, err := st.Access(ctx, tok); err != nil {
			t.Errorf("%s was revoked: %v", name, err)
		}
	}
}
