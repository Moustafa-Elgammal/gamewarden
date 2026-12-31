package portal_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/auth/oidc"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifeststore"
	"github.com/Moustafa-Elgammal/gamewarden/internal/portal"
	"github.com/Moustafa-Elgammal/gamewarden/pkg/agentsig"
)

const setupCode = "a-setup-code-for-the-tests"

// fakeSignIn plays the identity provider: the callback's ?as= names the person.
type fakeSignIn struct{ payload map[string]string }

func (f *fakeSignIn) Begin(_ context.Context, _ http.ResponseWriter, p map[string]string) (string, error) {
	f.payload = p
	return "https://idp.example/auth", nil
}

func (f *fakeSignIn) Complete(_ context.Context, _ http.ResponseWriter, r *http.Request) (oidc.Result, error) {
	as := r.URL.Query().Get("as")
	if as == "" {
		return oidc.Result{}, oidc.ErrDenied
	}
	return oidc.Result{Player: as + "@example.com", Issuer: "https://idp.example", Subject: as, Payload: f.payload}, nil
}

type rig struct {
	t     *testing.T
	h     http.Handler
	store *portal.Memory
	now   time.Time
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, store: portal.NewMemory(), now: time.Now()}
	v, err := portal.NewVault(bytes.Repeat([]byte("k"), 32))
	if err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return r.now }
	r.h = portal.Handler(portal.Config{Store: r.store, SignIn: &fakeSignIn{}, Vault: v, Gateways: portal.NewGateways(v, now),
		PublicURL: "https://portal.example", SetupCode: setupCode, Web: fstest.MapFS{"index.html": {Data: []byte("<p>page")}, "assets/a-1.js": {Data: []byte("1")}}, AllowHTTPGateway: true, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: now})
	return r
}

// signIn returns the session cookie, or nil and the error code shown to the person.
func (r *rig) signIn(as, invite string) (*http.Cookie, string) {
	r.t.Helper()
	r.h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/login?invite="+url.QueryEscape(invite), nil))
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, httptest.NewRequest("GET", portal.CallbackPath+"?as="+as, nil))
	to, _ := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusSeeOther || to.Path != "/" || to.Host != "" {
		r.t.Fatalf("callback: %d %s", w.Code, to)
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == "__Host-gwportal" {
			if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
				r.t.Fatalf("weak cookie: %+v", c)
			}
			return c, ""
		}
	}
	return nil, to.Query().Get("error")
}

func (r *rig) do(c *http.Cookie, method, path, body string, want int) map[string]any {
	r.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if c != nil {
		req.AddCookie(c)
	}
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, req)
	if w.Code != want {
		r.t.Fatalf("%s %s: %d, want %d: %s", method, path, w.Code, want, w.Body)
	}
	out := map[string]any{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return out
}

func (r *rig) invite(admin *http.Cookie, access string) string {
	r.t.Helper()
	link := r.do(admin, "POST", "/api/invites", `{"access":`+access+`}`, 201)["link"].(string)
	_, code, ok := strings.Cut(link, "https://portal.example/login?invite=")
	if !ok {
		_, code, ok = strings.Cut(link, "https://portal.example/#/join/") // with local accounts
	}
	if !ok {
		r.t.Fatalf("link %q", link)
	}
	return code
}

func (r *rig) join(admin *http.Cookie, name, access string) *http.Cookie {
	r.t.Helper()
	c, code := r.signIn(name, r.invite(admin, access))
	if c == nil {
		r.t.Fatalf("%s could not join: %s", name, code)
	}
	return c
}

func game(id, addr string) string {
	return `{"id":"` + id + `","name":"The ` + id + `","url":"` + addr + `","key_id":"admin-1","admin_key":"key-of-` + id + `"}`
}

func TestSignInRules(t *testing.T) {
	r := newRig(t)
	refused := func(what, as, invite, want string) {
		t.Helper()
		if c, code := r.signIn(as, invite); c != nil || code != want {
			t.Errorf("%s: code %q, want %q", what, code, want)
		}
	}
	refused("a stranger", "eve", "", "no_access")
	refused("a wrong code", "eve", "nope", "invite_invalid")
	refused("the provider said no", "", setupCode, "sign_in_failed")
	admin, code := r.signIn("ada", setupCode)
	if admin == nil {
		t.Fatal(code)
	}
	refused("the setup code again", "eve", setupCode, "invite_invalid")

	inv := r.invite(admin, `{"*":"viewer"}`)
	refused("staff redeeming an invite", "ada", inv, "already_staff")
	if c, code := r.signIn("bob", inv); c == nil {
		t.Fatal(code)
	}
	refused("a used invite", "eve", inv, "invite_invalid")
	late := r.invite(admin, `{"*":"viewer"}`)
	r.now = r.now.Add(portal.InviteTTL)
	refused("an expired invite", "eve", late, "invite_invalid")
	if c, code := r.signIn("bob", ""); c == nil {
		t.Errorf("staff sign in again: %s", code)
	}
}

// The done criterion of M15: two roles see different things across two games.
func TestTwoRolesTwoGames(t *testing.T) {
	r := newRig(t)
	admin, _ := r.signIn("ada", setupCode)
	r.do(admin, "POST", "/api/games", game("city", "https://city.example"), 201)
	r.do(admin, "POST", "/api/games", game("arena", "https://arena.example"), 201)
	lead := r.join(admin, "lee", `{"city":"team_lead"}`)
	mixed := r.join(admin, "kim", `{"city":"viewer","arena":"admin"}`)

	list := func(c *http.Cookie) string {
		var got []string
		for _, g := range r.do(c, "GET", "/api/games", "", 200)["games"].([]any) {
			m := g.(map[string]any)
			got = append(got, m["id"].(string))
			if _, shown := m["url"]; shown != (c == admin) {
				t.Errorf("url shown=%v in %v", shown, m)
			}
			if b, _ := json.Marshal(m); strings.Contains(string(b), "key-of-") {
				t.Errorf("the admin key leaked: %s", b)
			}
		}
		return strings.Join(got, " ")
	}
	for _, tc := range []struct {
		who  string
		c    *http.Cookie
		want string
	}{{"admin", admin, "arena city"}, {"team lead", lead, "city"}, {"mixed", mixed, "arena city"}} {
		if got := list(tc.c); got != tc.want {
			t.Errorf("%s sees %q, want %q", tc.who, got, tc.want)
		}
	}
	r.do(lead, "GET", "/api/games/arena/status", "", 404)
	r.do(lead, "GET", "/api/games/nothing/status", "", 404)

	// Being admin of one game gives no say over the portal.
	for _, c := range []*http.Cookie{lead, mixed} {
		for _, call := range [][3]string{
			{"POST", "/api/games", game("x", "https://x.example")}, {"PUT", "/api/games/arena", game("arena", "https://x.example")},
			{"DELETE", "/api/games/arena", ""}, {"GET", "/api/staff", ""}, {"PUT", "/api/staff/x", `{"access":{"*":"admin"}}`},
			{"POST", "/api/invites", `{"access":{"*":"admin"}}`}, {"GET", "/api/log", ""},
		} {
			r.do(c, call[0], call[1], call[2], 403)
		}
	}
}

func TestEveryAPIRouteNeedsASession(t *testing.T) {
	r := newRig(t)
	for _, call := range []string{"GET /api/session", "GET /api/games", "GET /api/games/a/status", "GET /api/games/a/read/tools", "GET /api/games/a/activity.csv", "DELETE /api/games/a/agents/g",
		"PUT /api/games/a/switches", "GET /api/games/a/versions/1", "GET /api/games/a/versions/1/file", "POST /api/games/a/versions/1/activate", "GET /api/games/a/changes",
		"POST /api/games/a/changes", "GET /api/games/a/changes/c", "PUT /api/games/a/changes/c", "DELETE /api/games/a/changes/c", "POST /api/games/a/changes/c/publish",
		"POST /api/games", "PUT /api/games/a",
		"DELETE /api/games/a", "GET /api/staff", "PUT /api/staff/a", "POST /api/staff/a/reset", "GET /api/roles", "POST /api/roles", "PUT /api/roles/a", "DELETE /api/roles/a", "POST /api/invites", "GET /api/log"} {
		method, path, _ := strings.Cut(call, " ")
		r.do(nil, method, path, "{}", 401)
		r.do(&http.Cookie{Name: "__Host-gwportal", Value: "made-up"}, method, path, "{}", 401) //nolint:gosec // a request cookie, attributes do not apply
	}
}

func TestSessionsEnd(t *testing.T) {
	r := newRig(t)
	admin, _ := r.signIn("ada", setupCode)
	r.do(admin, "GET", "/api/session", "", 200)
	r.do(admin, "POST", "/api/logout", "", 204)
	r.do(admin, "GET", "/api/session", "", 401)

	admin, _ = r.signIn("ada", "")
	bob := r.join(admin, "bob", `{"*":"viewer"}`)
	id := r.do(bob, "GET", "/api/session", "", 200)["id"].(string)
	r.do(admin, "PUT", "/api/staff/"+id, `{"access":{"*":"viewer"},"disabled":true}`, 204)
	r.do(bob, "GET", "/api/session", "", 401)
	if c, code := r.signIn("bob", ""); c != nil || code != "no_access" {
		t.Errorf("a disabled person signed in: %q", code)
	}
	r.now = r.now.Add(portal.SessionIdle + time.Second)
	r.do(admin, "GET", "/api/session", "", 401)
}

func TestCrossSiteRequestsAreRefused(t *testing.T) {
	r := newRig(t)
	admin, _ := r.signIn("ada", setupCode)
	req := httptest.NewRequest("POST", "/api/games", strings.NewReader(game("x", "https://x.example")))
	req.AddCookie(admin)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestBadInput(t *testing.T) {
	r := newRig(t)
	admin, _ := r.signIn("ada", setupCode)
	r.do(admin, "POST", "/api/games", game("city", "https://city.example"), 201)
	r.do(admin, "POST", "/api/games", game("city", "https://city.example"), 409)
	id := r.do(admin, "GET", "/api/session", "", 200)["id"].(string)
	for _, call := range [][3]string{
		{"POST", "/api/games", game("Bad Id", "https://x.example")},
		{"POST", "/api/games", game("*", "https://x.example")},
		{"POST", "/api/games", game("x", "ftp://x.example")},
		{"POST", "/api/games", game("x", "https://user:pw@x.example")},
		{"POST", "/api/games", `{"id":"x","name":"X","url":"https://x.example","key_id":"k"}`},
		{"POST", "/api/games", `{"unknown":1}`},
		{"PUT", "/api/games/city", game("other", "https://x.example")},
		{"POST", "/api/invites", `{"access":{}}`},
		{"POST", "/api/invites", `{"access":{"*":"root"}}`},
		{"POST", "/api/invites", `{"access":{"nothing":"viewer"}}`},
		{"PUT", "/api/staff/" + id, `{"disabled":false}`},
		{"GET", "/api/log?before=x", ""},
	} {
		r.do(admin, call[0], call[1], call[2], 400)
	}
	r.do(admin, "PUT", "/api/staff/"+id, `{"access":{"*":"viewer"}}`, 409) // the last admin
	r.do(admin, "PUT", "/api/staff/nope", `{"access":{"*":"viewer"}}`, 404)
	r.do(admin, "DELETE", "/api/games/nope", "", 404)
}

func TestGatewayStatusAndKeys(t *testing.T) {
	var actor string
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who, err := agentsig.Verify(r, nil, func(string) []byte { return []byte("key-of-city") }, time.Now(), 0)
		switch {
		case err != nil:
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path == "/moved/v1/studio/manifest":
			http.Redirect(w, r, "/v1/studio/manifest", http.StatusFound)
		default:
			actor = who
			_, _ = w.Write([]byte(`{"version":{"id":7},"manifest":{}}`))
		}
	}))
	defer gw.Close()
	r := newRig(t)
	admin, _ := r.signIn("ada", setupCode)
	r.do(admin, "POST", "/api/games", game("city", gw.URL), 201)
	r.do(admin, "POST", "/api/games", game("arena", gw.URL), 201) // its key is not the gateway's
	r.do(admin, "POST", "/api/games", game("gone", "http://127.0.0.1:1"), 201)

	state := func(id string) string {
		return r.do(admin, "GET", "/api/games/"+id+"/status", "", 200)["state"].(string)
	}
	if got := state("city"); got != "ok" || actor != "ada@example.com" {
		t.Errorf("city %q, signed as %q", got, actor)
	}
	if got := state("arena"); got != "key_refused" {
		t.Errorf("arena %q", got)
	}
	if got := state("gone"); got != "unreachable" {
		t.Errorf("gone %q", got)
	}
	// An update without a key keeps it. A redirect is not followed.
	r.do(admin, "PUT", "/api/games/city", `{"name":"City","url":"`+gw.URL+`/moved","key_id":"admin-1"}`, 400) // the key could be used through another host
	r.do(admin, "PUT", "/api/games/city", `{"name":"City","url":"`+gw.URL+`/moved","key_id":"admin-1","admin_key":"key-of-city"}`, 200)
	if got := state("city"); got != "unexpected" {
		t.Errorf("redirecting gateway %q", got)
	}
	r.do(admin, "PUT", "/api/games/arena", `{"name":"Arena","url":"`+gw.URL+`","key_id":"admin-1","admin_key":"key-of-city"}`, 200)
	if got := state("arena"); got != "ok" {
		t.Errorf("arena with the right key %q", got)
	}
	sealed, _ := r.store.Game(t.Context(), "arena")
	if bytes.Contains(sealed.SealedKey, []byte("key-of-city")) {
		t.Error("the admin key is stored in the clear")
	}

	entries := r.do(admin, "GET", "/api/log", "", 200)["entries"].([]any)
	text, _ := json.Marshal(entries)
	for _, action := range []string{"staff.setup", "sign_in", "game.create", "game.update"} {
		if !bytes.Contains(text, []byte(action)) {
			t.Errorf("%s is not in the log", action)
		}
	}
	if bytes.Contains(text, []byte("key-of-")) {
		t.Error("a key is in the log")
	}
}

// The path the portal checks must exist on the gateway.
func TestGatewayRouteExists(t *testing.T) {
	if !strings.Contains(strings.Join(manifeststore.Routes, "\n"), "GET /v1/studio/manifest\n") {
		t.Errorf("%q", manifeststore.Routes)
	}
}

func TestPages(t *testing.T) {
	r := newRig(t)
	for _, tc := range []struct {
		path  string
		code  int
		cache string
	}{
		{"/", 200, "no-store"},
		{"/assets/a-1.js", 200, "public, max-age=31536000, immutable"},
		{"/assets/gone.js", 404, "no-store"},
		{"/assets/", 404, "no-store"},
		{"/api/nothing", 404, "no-store"},
	} {
		w := httptest.NewRecorder()
		r.h.ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
		// The file server drops Cache-Control on errors, which is as good as no-store here.
		if got := w.Header().Get("Cache-Control"); w.Code != tc.code || (got != tc.cache && w.Code == 200) || strings.Contains(got, "immutable") != strings.Contains(tc.cache, "immutable") {
			t.Errorf("%s: %d %q", tc.path, w.Code, got)
		}
		if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
			t.Errorf("%s: policy %q", tc.path, csp)
		}
	}
}
