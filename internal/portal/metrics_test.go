package portal_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/auth/oidc"
	"github.com/Moustafa-Elgammal/gamewarden/internal/obs"
	"github.com/Moustafa-Elgammal/gamewarden/internal/portal"
)

// counters reads the portal's metrics that are not 0, without the requests.
func counters(reg *obs.Registry) (all string, set map[string]string) {
	var out strings.Builder
	_, _ = reg.WriteTo(&out)
	set = map[string]string{}
	for line := range strings.Lines(out.String()) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), "} ")
		if !strings.Contains(line, "{") {
			name, value, _ = strings.Cut(strings.TrimSpace(line), " ")
		}
		if strings.HasPrefix(name, "portal_") && !strings.HasPrefix(name, "portal_http") && value != "0" {
			set[strings.TrimPrefix(name, "portal_")] = value
		}
	}
	return out.String(), set
}

// broken fails what a test asks it to.
type broken struct {
	portal.Store
	log, login bool
}

func (b *broken) AppendLog(ctx context.Context, e portal.LogEntry) error {
	if b.log {
		return errors.New("marker-error")
	}
	return b.Store.AppendLog(ctx, e)
}

func (b *broken) TryLogin(ctx context.Context, email string, now time.Time) (portal.Login, error) {
	if b.login {
		return portal.Login{}, errors.New("marker-error")
	}
	return b.Store.TryLogin(ctx, email, now)
}

// way is an identity provider that fails on demand.
type way struct {
	fakeSignIn
	err error
}

func (w *way) Begin(ctx context.Context, rw http.ResponseWriter, p map[string]string) (string, error) {
	if w.err != nil {
		return "", w.err
	}
	return w.fakeSignIn.Begin(ctx, rw, p)
}

func (w *way) Complete(ctx context.Context, rw http.ResponseWriter, r *http.Request) (oidc.Result, error) {
	if w.err != nil {
		return oidc.Result{}, w.err
	}
	return w.fakeSignIn.Complete(ctx, rw, r)
}

type meter struct {
	*rig
	reg   *obs.Registry
	store *broken
	log   *bytes.Buffer
	way   *way
	was   map[string]string
}

func newMeter(t *testing.T) *meter {
	t.Helper()
	v := vault(t, oldSecret)
	m := &meter{rig: &rig{t: t, now: time.Unix(1_800_000_000, 0)}, reg: obs.NewRegistry(), store: &broken{Store: portal.NewMemory()}, log: &bytes.Buffer{}, way: &way{}}
	m.h = portal.Handler(portal.Config{Store: m.store, SignIn: m.way, Issuer: idp, Local: true, PasswordRounds: 1, Vault: v, Gateways: portal.NewGateways(v, time.Now),
		PublicURL: "https://portal.example", SetupCode: setupCode, AllowHTTPGateway: true, Web: fstest.MapFS{"index.html": {Data: []byte("page")}},
		Metrics: portal.NewMetrics(m.reg), Log: slog.New(slog.NewTextHandler(m.log, nil)), Now: func() time.Time { return m.now }})
	_, m.was = counters(m.reg)
	return m
}

// moved checks which series grew since the last look, and by how much.
func (m *meter) moved(what string, want ...string) {
	m.t.Helper()
	_, now := counters(m.reg)
	got := map[string]bool{}
	for name, value := range now {
		if value != m.was[name] {
			var a, b int
			_, _ = fmt.Sscan(value, &a)
			_, _ = fmt.Sscan(m.was[name], &b)
			if strings.Contains(name, "{") {
				name += "}"
			}
			got[fmt.Sprintf("%s +%d", name, a-b)] = true
		}
	}
	m.was = now
	for _, w := range want {
		if !strings.Contains(w, "+") {
			w += " +1"
		}
		if !got[w] {
			m.t.Errorf("%s: no %s in %v", what, w, got)
		}
		delete(got, w)
	}
	if len(got) > 0 {
		m.t.Errorf("%s: also %v", what, got)
	}
}

func signIns(way, result string) string {
	return `sign_ins_total{way="` + way + `",result="` + result + `"}`
}
func used(kind, result string) string {
	return `links_used_total{kind="` + kind + `",result="` + result + `"}`
}
func gatewaySaid(result string) string { return `gateway_requests_total{result="` + result + `"}` }

func TestMetrics(t *testing.T) {
	m := newMeter(t)
	all, set := counters(m.reg)
	if len(set) != 0 {
		t.Errorf("at the start: %v", set)
	}
	for _, line := range []string{signIns("password", "locked"), signIns("sso", "unavailable"), used("reset", "failed"), gatewaySaid("unreachable"), gatewaySaid("key_refused"),
		`refusals_total{reason="slow_down"}`, `refusals_total{reason="busy"}`, `refusals_total{reason="too_many_drafts"}`, "staff_log_failures_total", `sealed_values{state="unreadable"}`} {
		if !strings.Contains(all, "portal_"+line+" 0\n") {
			t.Errorf("%s does not start at 0", line)
		}
	}

	// Every name that people and players have here has "marker" in it.
	ada := m.enroll("join", setupCode, "marker-ada@example.com", pw)
	m.moved("the setup code", used("setup", "ok"))
	m.send("/api/local/join", map[string]any{"code": "marker-code", "email": "marker-x@example.com", "password": pw})
	m.moved("a wrong invite", used("invite", "failed"))
	m.send("/api/local/reset", map[string]any{"code": "marker-code", "password": pw})
	m.moved("a wrong reset link", used("reset", "failed"))
	bo := m.enroll("join", m.invite(ada.cookie, `{"*":"viewer"}`), "marker-bo@example.com", pw)
	m.moved("an invite", used("invite", "ok"))
	link := m.do(ada.cookie, "POST", "/api/staff/"+m.staffID(bo)+"/reset", "", 201)["link"].(string)
	bo = m.enroll("reset", link[strings.LastIndex(link, "/")+1:], "marker-bo@example.com", pw)
	m.moved("a reset link", used("reset", "ok"))

	m.now = m.now.Add(time.Minute)
	m.login("marker-bo@example.com", pw, m.code(bo, 0))
	m.moved("a sign-in", signIns("password", "ok"))
	m.login("marker-nobody@example.com", pw, "000000")
	m.moved("nobody", signIns("password", "failed"))
	for range portal.MaxTries {
		m.login("marker-bo@example.com", "marker-password", "000000")
	}
	m.moved("wrong passwords", signIns("password", "failed")+" +5")
	m.login("marker-bo@example.com", pw, "000000")
	m.moved("a locked account", signIns("password", "locked"))
	m.store.login = true
	m.send("/api/local/login", map[string]any{"email": "marker-ada@example.com", "password": pw, "totp": "1"})
	m.store.login = false
	m.moved("no database", signIns("password", "unavailable"))

	sso := func(as string) {
		m.h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", portal.CallbackPath+"?code=c&as="+as, nil))
	}
	sso("marker-stranger")
	m.moved("without access", signIns("sso", "failed"))
	m.do(nil, "POST", "/api/signin", `{"invite":"marker-invite"}`, 200)
	sso("marker-stranger")
	m.moved("with a wrong invite", signIns("sso", "failed"), used("invite", "failed"))
	m.do(nil, "POST", "/api/signin", `{"invite":"`+m.invite(ada.cookie, `{"*":"viewer"}`)+`"}`, 200)
	sso("marker-cy")
	m.moved("with an invite", signIns("sso", "ok"), used("invite", "ok"))
	for err, want := range map[error]string{oidc.ErrSession: "failed", oidc.ErrDenied: "failed", oidc.ErrToken: "failed", oidc.ErrExchange: "unavailable", oidc.ErrDiscovery: "unavailable"} {
		m.way.err = fmt.Errorf("marker-reason: %w", err)
		sso("marker-cy")
		m.moved(err.Error(), signIns("sso", want))
	}
	m.way.err = fmt.Errorf("%w: no code", oidc.ErrExchange) // what somebody can make up without the provider
	m.h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", portal.CallbackPath, nil))
	m.moved("a callback without a code", signIns("sso", "failed"))
	m.way.err = oidc.ErrDiscovery
	m.h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/login", nil))
	m.do(nil, "POST", "/api/signin", `{"invite":"marker-invite"}`, 503)
	m.moved("the provider is down", signIns("sso", "unavailable")+" +2")
	m.way.err = nil

	// The games' gateways.
	var status atomic.Int64
	status.Store(200)
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		code := int(status.Load())
		if code == 0 {
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(code)
	}))
	defer gw.Close()
	m.do(ada.cookie, "POST", "/api/games", game("marker-game", gw.URL), 201)
	m.do(ada.cookie, "POST", "/api/games", game("marker-gone", "http://127.0.0.1:1"), 201)
	m.moved("adding games")
	read := func(id string) {
		req := httptest.NewRequest("GET", "/api/games/"+id+"/read/activity?player=marker-player&tool=marker-tool", nil)
		m.serve(ada.cookie, req)
	}
	for code, want := range map[int]string{200: "ok", 204: "ok", 302: "error", 400: "refused", 401: "key_refused", 404: "refused", 500: "error", 503: "busy", 0: "unreachable"} {
		status.Store(int64(code))
		m.log.Reset()
		read("marker-game")
		if named := strings.Contains(m.log.String(), `msg="gateway call" game=marker-game`); named != (want == "key_refused" || want == "unreachable" || want == "error") {
			t.Errorf("status %d: the log names the game: %v", code, named)
		}
		m.moved(fmt.Sprintf("status %d", code), gatewaySaid(want))
	}
	read("marker-gone")
	m.moved("no gateway", gatewaySaid("unreachable"))
	m.do(ada.cookie, "GET", "/api/games/marker-gone/status", "", 200)
	m.moved("the check of a game counts too", gatewaySaid("unreachable"))
	gone, leave := context.WithCancel(t.Context())
	leave()
	m.serve(ada.cookie, httptest.NewRequestWithContext(gone, "GET", "/api/games/marker-gone/read/tools", nil))
	m.moved("the browser left")
	g, _ := m.store.Game(t.Context(), "marker-game")
	g.SealedKey = bytes.Repeat([]byte("x"), 60)
	if err := m.store.UpdateGame(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	read("marker-game")
	m.moved("a key that does not open", gatewaySaid("error"))

	m.store.log = true
	m.do(ada.cookie, "DELETE", "/api/games/marker-game", "", 204)
	m.store.log = false
	m.moved("the staff log fails", "staff_log_failures_total")

	for range 600 {
		m.do(ada.cookie, "GET", "/api/games/marker-none/status", "", 404)
	}
	m.moved("asking for nothing")

	m.do(ada.cookie, "GET", "/api/marker-path?marker=marker", "", 404)
	m.do(ada.cookie, "GET", "/marker%00path", "", 404)
	m.do(ada.cookie, "GET", "/metrics", "", 404)
	all, _ = counters(m.reg)
	if strings.Contains(all, "marker") || strings.Contains(all, "example") || strings.Contains(all, "127.0.0.1") {
		t.Errorf("a name is in the metrics:\n%s", all)
	}
	for _, line := range []string{`{route="POST /api/local/login",code="403"}`, `{route="DELETE /api/games/{id}",code="204"}`, `{route="/api/",code="404"}`, `{route="unmatched",code="404"}`} {
		if !strings.Contains(all, "portal_http_requests_total"+line) {
			t.Errorf("no %s", line)
		}
	}
}

func TestMetricsOfRefusals(t *testing.T) {
	m := newMeter(t)
	ada := m.enroll("join", setupCode, "ada@example.com", pw)
	m.do(ada.cookie, "POST", "/api/games", game("city", "http://127.0.0.1:1"), 201)
	m.moved("the setup code", used("setup", "ok"))
	for range 600 {
		m.serve(ada.cookie, httptest.NewRequest("GET", "/api/games/city/read/tools", nil))
	}
	m.moved("many reads", gatewaySaid("unreachable")+" +600")
	m.do(ada.cookie, "GET", "/api/games/city/read/tools", "", 429)
	m.moved("one more", `refusals_total{reason="slow_down"}`) // and the gateway was not asked
	for range 120 {
		m.do(ada.cookie, "POST", "/api/games/city/changes", `{}`, 400)
	}
	m.do(ada.cookie, "POST", "/api/games/city/changes", `{}`, 429)
	m.moved("many drafts", `refusals_total{reason="too_many_drafts"}`)
	for range 20 {
		m.do(ada.cookie, "GET", "/api/games/city/changes/nix/preview", "", 404)
	}
	m.do(ada.cookie, "GET", "/api/games/city/changes/nix/preview", "", 429)
	m.moved("many previews", `refusals_total{reason="slow_down"}`)
}

func TestSealedMetric(t *testing.T) {
	reg, s := obs.NewRegistry(), portal.NewMemory()
	m := portal.NewMetrics(reg)
	mixed(t, s)
	for _, tc := range []struct {
		v    *portal.Vault
		want map[string]string
	}{
		{vault(t, newSecret, oldSecret), map[string]string{"current": "1", "old": "3"}},
		{vault(t, newSecret), map[string]string{"current": "1", "unreadable": "3"}}, // and none is old any more
	} {
		n, err := portal.CheckSealed(t.Context(), s, tc.v, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		m.Sealed(n)
		_, set := counters(reg)
		if len(set) != len(tc.want) {
			t.Errorf("%v", set)
		}
		for state, n := range tc.want {
			if got := set[`sealed_values{state="`+state+`"`]; got != n {
				t.Errorf("%s: %s, want %s", state, got, n)
			}
		}
	}
}
