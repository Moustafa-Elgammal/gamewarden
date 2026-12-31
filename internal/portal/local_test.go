package portal_test

import (
	"bytes"
	"encoding/base32"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/portal"
)

const pw = "correct horse battery"

// localRig is a portal without an identity provider.
func localRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, store: portal.NewMemory(), now: time.Unix(1_800_000_000, 0)}
	v, err := portal.NewVault(bytes.Repeat([]byte("k"), 32))
	if err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return r.now }
	r.h = portal.Handler(portal.Config{Store: leaving{r.store, r}, Local: true, PasswordRounds: 1, Vault: v, Gateways: portal.NewGateways(v, now),
		PublicURL: "https://portal.example", SetupCode: setupCode, AllowHTTPGateway: true, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: now})
	return r
}

type person struct {
	email    string
	secret   []byte
	recovery []string
	cookie   *http.Cookie
}

// send posts JSON and returns the status, the answer and the session cookie, if any.
func (r *rig) send(path string, body any) (int, map[string]any, *http.Cookie) {
	r.t.Helper()
	b, _ := json.Marshal(body)
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, httptest.NewRequest("POST", path, bytes.NewReader(b)))
	out := map[string]any{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	for _, c := range w.Result().Cookies() {
		if c.Name == "__Host-gwportal" {
			return w.Code, out, c
		}
	}
	return w.Code, out, nil
}

func (r *rig) code(p person, off time.Duration) string {
	return portal.TOTPForTest(p.secret, r.now.Add(off))
}

// enroll goes through a link like a browser does. to is join or reset.
func (r *rig) enroll(to, link, email, password string) person {
	r.t.Helper()
	status, got, _ := r.send("/api/local/setup", map[string]any{"code": link})
	if status != 200 {
		r.t.Fatalf("setup: %d %v", status, got)
	}
	p := person{email: email}
	p.secret, _ = base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(got["secret"].(string))
	status, done, cookie := r.send("/api/local/"+to, map[string]any{"code": link, "email": email, "password": password, "setup": got["setup"], "totp": r.code(p, 0)})
	if status != 200 || cookie == nil {
		r.t.Fatalf("%s: %d %v", to, status, done)
	}
	p.cookie = cookie
	for _, c := range done["recovery"].([]any) {
		p.recovery = append(p.recovery, c.(string))
	}
	return p
}

func (r *rig) login(email, password, code string) (int, *http.Cookie) {
	r.t.Helper()
	status, got, c := r.send("/api/local/login", map[string]any{"email": email, "password": password, "totp": code})
	if status != 204 && got["error"] != "wrong_login" {
		r.t.Fatalf("login: %d %v", status, got)
	}
	return status, c
}

func (r *rig) staffID(p person) string {
	r.t.Helper()
	return r.do(p.cookie, "GET", "/api/session", "", 200)["id"].(string)
}

func TestAStudioWithoutAnIdentityProvider(t *testing.T) {
	r := localRig(t)
	if got := r.do(nil, "GET", "/api/signin", "", 200); got["sso"] != false || got["local"] != true {
		t.Fatalf("%v", got)
	}
	ada := r.enroll("join", setupCode, " Ada@Example.com ", pw)
	ada.email = "ada@example.com"
	if s := r.do(ada.cookie, "GET", "/api/session", "", 200); s["login"] != "ada@example.com" || s["local"] != true {
		t.Fatalf("%v", s)
	}
	if status, _, _ := r.send("/api/local/join", map[string]any{"code": setupCode, "email": "eve@example.com", "password": pw}); status != 403 {
		t.Errorf("the setup code works twice: %d", status)
	}
	link := r.invite(ada.cookie, `{"*":"viewer"}`)
	lee := r.enroll("join", link, "lee@example.com", pw)
	if status, _, _ := r.send("/api/local/setup", map[string]any{"code": link}); status != 403 {
		t.Errorf("an invite works twice: %d", status)
	}
	// The code of the enrollment is used up. The next one works, once.
	if status, _ := r.login(lee.email, pw, r.code(lee, 0)); status != 403 {
		t.Error("a code worked twice")
	}
	r.now = r.now.Add(time.Minute)
	for i, want := range []int{204, 403} {
		if status, c := r.login("LEE@example.com", pw, r.code(lee, 0)); status != want || (c != nil) != (want == 204) {
			t.Errorf("try %d: %d", i, status)
		}
	}
	// Recovery codes work once, in any spelling.
	if status, _ := r.login(lee.email, pw, strings.ToUpper(lee.recovery[0])); status != 204 {
		t.Error("recovery code refused")
	}
	if status, _ := r.login(lee.email, pw, lee.recovery[0]); status != 403 {
		t.Error("recovery code worked twice")
	}
	if status, _ := r.login(lee.email, "wrong password", lee.recovery[1]); status != 403 {
		t.Error("a recovery code replaces the password")
	}
	if status, _ := r.login(lee.email, pw, lee.recovery[1]); status != 204 {
		t.Error("a refused sign-in used the recovery code up")
	}
	for _, c := range []string{"", "000000", ada.recovery[0]} {
		if status, _ := r.login(lee.email, pw, c); status != 403 {
			t.Errorf("code %q accepted", c)
		}
	}
}

func TestLockout(t *testing.T) {
	r := localRig(t)
	ada := r.enroll("join", setupCode, "ada@example.com", pw)
	r.now = r.now.Add(time.Minute)
	var wg sync.WaitGroup
	for range portal.MaxTries {
		wg.Go(func() {
			w := httptest.NewRecorder()
			r.h.ServeHTTP(w, httptest.NewRequest("POST", "/api/local/login", strings.NewReader(`{"email":"ada@example.com","password":"nope","totp":"123456"}`)))
		})
	}
	wg.Wait()
	if status, _ := r.login(ada.email, pw, r.code(ada, 0)); status != 403 {
		t.Fatal("not locked")
	}
	r.do(ada.cookie, "GET", "/api/session", "", 200) // who is signed in stays signed in
	r.now = r.now.Add(portal.LockTime)
	for range portal.MaxTries - 1 {
		r.login(ada.email, "nope", "123456")
	}
	if status, _ := r.login(ada.email, pw, r.code(ada, 0)); status != 204 {
		t.Fatal("still locked after the lock time")
	}
	r.now = r.now.Add(time.Minute)
	for range portal.MaxTries - 1 {
		r.login(ada.email, "nope", "123456")
	}
	if status, _ := r.login(ada.email, pw, r.code(ada, 0)); status != 204 {
		t.Fatal("a sign-in did not reset the count")
	}
}

func TestResetLink(t *testing.T) {
	r := localRig(t)
	ada := r.enroll("join", setupCode, "ada@example.com", pw)
	lee := r.enroll("join", r.invite(ada.cookie, `{"*":"viewer"}`), "lee@example.com", pw)
	r.do(lee.cookie, "POST", "/api/staff/"+r.staffID(ada)+"/reset", "", 403)
	leeID := r.staffID(lee)
	reset := func() string {
		t.Helper()
		link := r.do(ada.cookie, "POST", "/api/staff/"+leeID+"/reset", "", 201)["link"].(string)
		code, ok := strings.CutPrefix(link, "https://portal.example/#/reset/")
		if !ok {
			t.Fatal(link)
		}
		return code
	}
	old, code := reset(), reset()
	if status, _, _ := r.send("/api/local/setup", map[string]any{"code": old}); status != 403 {
		t.Error("a replaced link still works")
	}
	if status, _, _ := r.send("/api/local/join", map[string]any{"code": code, "email": "new@example.com", "password": pw}); status != 403 {
		t.Error("a reset link makes a new account")
	}
	const next = "a completely new one"
	fresh := r.enroll("reset", code, "ignored@example.com", next)
	r.do(lee.cookie, "GET", "/api/session", "", 401)
	if s := r.do(fresh.cookie, "GET", "/api/session", "", 200); s["login"] != "lee@example.com" {
		t.Fatalf("%v", s)
	}
	r.now = r.now.Add(time.Minute)
	if status, _ := r.login(lee.email, pw, r.code(lee, 0)); status != 403 {
		t.Error("the old password and phone still work")
	}
	if status, _ := r.login(lee.email, next, lee.recovery[0]); status != 403 {
		t.Error("an old recovery code still works")
	}
	if status, _ := r.login(lee.email, next, r.code(fresh, 0)); status != 204 {
		t.Error("the new ones do not work")
	}
	if status, _, _ := r.send("/api/local/setup", map[string]any{"code": code}); status != 403 {
		t.Error("the link works twice")
	}
	late := reset()
	r.now = r.now.Add(portal.ResetTTL)
	if status, _, _ := r.send("/api/local/setup", map[string]any{"code": late}); status != 403 {
		t.Error("the link does not expire")
	}
}

func TestEnrollmentInput(t *testing.T) {
	r := localRig(t)
	_, got, _ := r.send("/api/local/setup", map[string]any{"code": setupCode})
	p := person{}
	p.secret, _ = base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(got["secret"].(string))
	form := func(edit func(map[string]any)) (int, any) {
		t.Helper()
		in := map[string]any{"code": setupCode, "email": "ada@example.com", "password": pw, "setup": got["setup"], "totp": r.code(p, 0)}
		edit(in)
		status, out, c := r.send("/api/local/join", in)
		if status != 200 && c != nil {
			t.Error("a session for a refused form")
		}
		return status, out["error"]
	}
	for name, tc := range map[string]struct {
		edit   func(map[string]any)
		status int
		code   string
	}{
		"no link":        {func(m map[string]any) { m["code"] = "x" }, 403, "link_invalid"},
		"email":          {func(m map[string]any) { m["email"] = "ada" }, 400, "invalid_request"},
		"look-alike":     {func(m map[string]any) { m["email"] = "ada\u200b@example.com" }, 400, "invalid_request"},
		"short password": {func(m map[string]any) { m["password"] = "short" }, 400, "invalid_request"},
		"wrong code":     {func(m map[string]any) { m["totp"] = "000000" }, 403, "wrong_code"},
		"no secret":      {func(m map[string]any) { delete(m, "setup") }, 403, "setup_expired"},
		"own secret":     {func(m map[string]any) { m["setup"] = bytes.Repeat([]byte("s"), 60) }, 403, "setup_expired"},
	} {
		if status, code := form(tc.edit); status != tc.status || code != tc.code {
			t.Errorf("%s: %d %v", name, status, code)
		}
	}
	r.now = r.now.Add(31 * time.Minute)
	if status, code := form(func(map[string]any) {}); status != 403 || code != "setup_expired" {
		t.Errorf("an old secret: %d %v", status, code)
	}
	if all, _ := r.store.ListStaff(t.Context()); len(all) != 0 {
		t.Fatalf("somebody was created: %v", all)
	}
}

func TestChangePassword(t *testing.T) {
	r := localRig(t)
	ada := r.enroll("join", setupCode, "ada@example.com", pw)
	r.now = r.now.Add(time.Minute)
	_, other := r.login(ada.email, pw, r.code(ada, 0))
	r.now = r.now.Add(time.Minute)
	const next = "a completely new one"
	put := func(old, code, new string, want int) {
		t.Helper()
		b, _ := json.Marshal(map[string]string{"password": old, "totp": code, "new": new})
		r.do(ada.cookie, "PUT", "/api/local/password", string(b), want)
	}
	put("wrong password", r.code(ada, 0), next, 403)
	put(pw, "000000", next, 403)
	put(pw, r.code(ada, 0), "short", 400)
	put(pw, r.code(ada, 0), next, 204)
	r.do(ada.cookie, "GET", "/api/session", "", 200)
	r.do(other, "GET", "/api/session", "", 401)
	r.now = r.now.Add(time.Minute)
	if status, _ := r.login(ada.email, pw, r.code(ada, 0)); status != 403 {
		t.Error("the old password still works")
	}
	if status, _ := r.login(ada.email, next, r.code(ada, 0)); status != 204 {
		t.Error("the new password does not work")
	}
}

func TestBlockedPersonCannotSignIn(t *testing.T) {
	r := localRig(t)
	ada := r.enroll("join", setupCode, "ada@example.com", pw)
	lee := r.enroll("join", r.invite(ada.cookie, `{"*":"viewer"}`), "lee@example.com", pw)
	id := r.staffID(lee)
	link := r.do(ada.cookie, "POST", "/api/staff/"+id+"/reset", "", 201)["link"].(string)
	r.do(ada.cookie, "PUT", "/api/staff/"+id, `{"access":{"*":"viewer"},"disabled":true}`, 204)
	r.now = r.now.Add(time.Minute)
	if status, _ := r.login(lee.email, pw, r.code(lee, 0)); status != 403 {
		t.Error("a blocked person signed in")
	}
	if status, _, _ := r.send("/api/local/setup", map[string]any{"code": link[strings.LastIndex(link, "/")+1:]}); status != 403 {
		t.Error("a reset link lets a blocked person in")
	}
}

func TestLocalAccountsAreOffByDefault(t *testing.T) {
	r := newRig(t)
	for _, path := range []string{"setup", "join", "reset", "login"} {
		if status, _, _ := r.send("/api/local/"+path, map[string]any{}); status != 404 {
			t.Errorf("%s: %d", path, status)
		}
	}
	admin, _ := r.signIn("ada", setupCode)
	id := r.do(admin, "GET", "/api/session", "", 200)["id"].(string)
	r.do(admin, "POST", "/api/staff/"+id+"/reset", "", 404) // a provider's account has no password here
}

func TestCustomRoles(t *testing.T) {
	r := localRig(t)
	ada := r.enroll("join", setupCode, "ada@example.com", pw)
	r.do(ada.cookie, "POST", "/api/games", game("city", "http://gw"), 201)
	role := func(c *http.Cookie, name, perms string, want int) string {
		t.Helper()
		id, _ := r.do(c, "POST", "/api/roles", `{"name":"`+name+`","permissions":[`+perms+`]}`, want)["id"].(string)
		return id
	}
	hr := role(ada.cookie, "People", `"staff.manage"`, 201)
	stopper := role(ada.cookie, "Night shift", `"tool.stop"`, 201)
	role(ada.cookie, "night SHIFT", ``, 409)
	role(ada.cookie, "admin", ``, 400)
	role(ada.cookie, "Odd", `"root"`, 400)
	pat := r.enroll("join", r.invite(ada.cookie, `{"*":"`+hr+`"}`), "pat@example.com", pw)
	sam := r.enroll("join", r.invite(pat.cookie, `{"*":"viewer"}`), "sam@example.com", pw)
	adaID, patID, samID := r.staffID(ada), r.staffID(pat), r.staffID(sam)

	// Pat manages people, and must not get or give more than that.
	above := func(method, path, body string) {
		t.Helper()
		if e := r.do(pat.cookie, method, path, body, 403)["error"]; e != "above_you" {
			t.Errorf("%s %s: %v", method, path, e)
		}
	}
	above("PUT", "/api/staff/"+patID, `{"access":{"*":"admin"}}`)
	above("PUT", "/api/staff/"+samID, `{"access":{"city":"tech_manager"}}`)
	above("PUT", "/api/staff/"+samID, `{"access":{"*":"`+stopper+`"}}`)
	above("PUT", "/api/staff/"+adaID, `{"access":{},"disabled":true}`)
	above("POST", "/api/staff/"+adaID+"/reset", ``)
	above("POST", "/api/invites", `{"access":{"*":"admin"}}`)
	above("POST", "/api/roles", `{"name":"Boss","permissions":["games.manage"]}`)
	above("PUT", "/api/roles/"+hr, `{"name":"People","permissions":["staff.manage","tool.publish"]}`)
	above("PUT", "/api/roles/"+stopper, `{"name":"Night shift","permissions":[]}`)
	above("DELETE", "/api/roles/"+stopper, ``)
	r.do(pat.cookie, "PUT", "/api/roles/admin", `{"name":"x","permissions":[]}`, 404)
	r.do(pat.cookie, "GET", "/api/log", "", 403)

	// A change of the role works at once, and a role in use stays.
	r.do(ada.cookie, "PUT", "/api/staff/"+samID, `{"access":{"city":"`+stopper+`"}}`, 204)
	r.do(sam.cookie, "POST", "/api/games/city/changes", `{}`, 403)
	r.do(ada.cookie, "PUT", "/api/roles/"+stopper, `{"name":"Night shift","permissions":["tool.draft"]}`, 200)
	r.do(sam.cookie, "POST", "/api/games/city/changes", `{}`, 400)
	r.do(ada.cookie, "DELETE", "/api/roles/"+stopper, "", 409)
	r.do(ada.cookie, "PUT", "/api/staff/"+samID, `{"access":{"city":"viewer"}}`, 204)
	r.do(ada.cookie, "DELETE", "/api/roles/"+stopper, "", 204)
	if n := len(r.do(pat.cookie, "GET", "/api/roles", "", 200)["roles"].([]any)); n != 5 {
		t.Errorf("%d roles", n)
	}
}

// The code in an invite is all it takes to join. It must not be in an address that goes to a server.
func TestInvitesStayOutOfAddresses(t *testing.T) {
	v, _ := portal.NewVault(bytes.Repeat([]byte("k"), 32))
	for name, tc := range map[string]struct {
		sso, local bool
		login      string // where GET /login leads
		start      int    // POST /api/signin
	}{"provider": {true, false, idp + "/auth", 200}, "both": {true, true, idp + "/auth", 200}, "passwords": {false, true, "/", 404}} {
		t.Run(name, func(t *testing.T) {
			way := &fakeSignIn{}
			c := portal.Config{Store: portal.NewMemory(), Local: tc.local, Issuer: idp, Vault: v, Gateways: portal.NewGateways(v, time.Now),
				PublicURL: "https://portal.example", SetupCode: setupCode, Log: slog.New(slog.DiscardHandler)}
			if tc.sso {
				c.SignIn = way
			}
			r := &rig{t: t, h: portal.Handler(c)}
			w := httptest.NewRecorder()
			r.h.ServeHTTP(w, httptest.NewRequest("GET", "/login?invite=abc", nil))
			if got := w.Header().Get("Location"); got != tc.login || way.payload["invite"] != "" {
				t.Errorf("/login goes to %s with %v", got, way.payload)
			}
			r.do(nil, "POST", "/api/signin", `{"invite":"abc"}`, tc.start)
			if !tc.sso {
				return
			}
			if way.payload["invite"] != "abc" {
				t.Errorf("payload %v", way.payload)
			}
			for _, bad := range []string{"", strings.Repeat("a", 257)} {
				if e := r.do(nil, "POST", "/api/signin", `{"invite":"`+bad+`"}`, 403)["error"]; e != "link_invalid" {
					t.Errorf("%d characters: %v", len(bad), e)
				}
			}
			admin, code := r.signIn("ada", setupCode)
			if admin == nil {
				t.Fatal(code)
			}
			r.invite(admin, `{"*":"viewer"}`) // checks the link
		})
	}
}

// The review's way to become an admin: make a reset link for somebody, wait for their promotion.
func TestResetLinkDoesNotOutliveAPromotion(t *testing.T) {
	r := localRig(t)
	ada := r.enroll("join", setupCode, "ada@example.com", pw)
	hr := r.do(ada.cookie, "POST", "/api/roles", `{"name":"People","permissions":["staff.manage"]}`, 201)["id"].(string)
	pat := r.enroll("join", r.invite(ada.cookie, `{"*":"`+hr+`"}`), "pat@example.com", pw)
	sam := r.enroll("join", r.invite(ada.cookie, `{"*":"viewer"}`), "sam@example.com", pw)
	link := r.do(pat.cookie, "POST", "/api/staff/"+r.staffID(sam)+"/reset", "", 201)["link"].(string)
	code := link[strings.LastIndex(link, "/")+1:]
	if status, _, _ := r.send("/api/local/setup", map[string]any{"code": code}); status != 200 {
		t.Fatal(status)
	}
	r.do(ada.cookie, "PUT", "/api/staff/"+r.staffID(sam), `{"access":{"*":"admin"}}`, 204)
	for _, path := range []string{"setup", "reset"} {
		if status, got, _ := r.send("/api/local/"+path, map[string]any{"code": code}); status != 403 || got["error"] != "link_invalid" {
			t.Errorf("%s: %d %v", path, status, got)
		}
	}
}

// Turning a way to sign in off, or moving to another provider, ends the sessions it made.
func TestSessionsOfARemovedProviderEnd(t *testing.T) {
	r := newRig(t)
	admin, _ := r.signIn("ada", setupCode)
	v, _ := portal.NewVault(bytes.Repeat([]byte("k"), 32))
	for name, tc := range map[string]struct {
		way    portal.SignIn
		issuer string
		want   int
	}{"the same": {&fakeSignIn{}, idp, 200}, "none": {nil, "", 401}, "another": {&fakeSignIn{}, "https://new.example", 401}} {
		r.h = portal.Handler(portal.Config{Store: leaving{r.store, r}, SignIn: tc.way, Issuer: tc.issuer, Local: true, Vault: v, Gateways: portal.NewGateways(v, time.Now),
			PublicURL: "https://portal.example", Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return r.now }})
		t.Run(name, func(*testing.T) { r.do(admin, "GET", "/api/session", "", tc.want) })
	}
}
