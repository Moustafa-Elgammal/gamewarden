package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/auth/oidc"
	"github.com/Moustafa-Elgammal/gamewarden/internal/obs"
	"github.com/Moustafa-Elgammal/gamewarden/internal/portal"
)

var oldSecret, newSecret = strings.Repeat("o", 40), strings.Repeat("n", 40)

// vouch is an identity provider's signature check that takes everything as ada's.
type vouch struct{ issuer string }

func (v vouch) Verify(_ context.Context, _, nonce string) (oidc.Claims, error) {
	return oidc.Claims{Issuer: v.issuer, Subject: "ada", Audience: []string{"portal"}, Nonce: nonce, Expiry: time.Now().Add(time.Minute), Raw: map[string]any{"email": "ada@example.com"}}, nil
}

// A sign-in that starts on a replica from before a step ends on one from after it, or the other way round.
func TestSignInAcrossTheSteps(t *testing.T) {
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"id_token": "t", "access_token": "a", "token_type": "Bearer"})
	}))
	defer idp.Close()
	store := portal.NewMemory()
	const setup = "a-setup-code-for-the-tests"
	at := func(secret, second string) http.Handler {
		t.Helper()
		cfg := oidc.Config{Issuer: idp.URL, ClientID: "portal", AuthURL: idp.URL + "/auth", TokenURL: idp.URL + "/token", PlayerClaim: "email",
			RedirectURL: "http://127.0.0.1:8090" + portal.CallbackPath, AllowInsecureHTTP: true}
		way, err := flows(cfg, vouch{idp.URL}, options{secret: secret, secondSecret: second})
		if err != nil {
			t.Fatal(err)
		}
		v, err := portal.NewVault([]byte(secret), []byte(second))
		if err != nil {
			t.Fatal(err)
		}
		return portal.Handler(portal.Config{Store: store, SignIn: way, Issuer: idp.URL, Vault: v, Gateways: portal.NewGateways(v, time.Now),
			PublicURL: "http://127.0.0.1:8090", SetupCode: setup, Log: slog.New(slog.DiscardHandler)})
	}
	signIn := func(start, end http.Handler, invite string) string {
		t.Helper()
		w := httptest.NewRecorder()
		var to string
		if invite == "" {
			start.ServeHTTP(w, httptest.NewRequest("GET", "/login", nil))
			to = w.Header().Get("Location")
		} else {
			start.ServeHTTP(w, httptest.NewRequest("POST", "/api/signin", strings.NewReader(`{"invite":"`+invite+`"}`)))
			var out struct{ URL string }
			_ = json.Unmarshal(w.Body.Bytes(), &out)
			to = out.URL
		}
		u, err := url.Parse(to)
		if err != nil || u.Query().Get("state") == "" {
			t.Fatalf("sent to %q: %v", to, err)
		}
		back := httptest.NewRequest("GET", portal.CallbackPath+"?code=c&state="+u.Query().Get("state"), nil)
		for _, c := range w.Result().Cookies() {
			back.AddCookie(c)
		}
		w = httptest.NewRecorder()
		end.ServeHTTP(w, back)
		return w.Header().Get("Location")
	}
	steps := []http.Handler{at(oldSecret, ""), at(oldSecret, newSecret), at(newSecret, oldSecret), at(newSecret, "")}
	if to := signIn(steps[0], steps[1], setup); to != "/" { // the invite in the cookie comes along
		t.Fatalf("ended at %s", to)
	}
	for i := range len(steps) - 1 {
		for _, pair := range [][2]int{{i, i + 1}, {i + 1, i}} {
			if to := signIn(steps[pair[0]], steps[pair[1]], ""); to != "/" {
				t.Errorf("from step %d to %d: ended at %s", pair[0], pair[1], to)
			}
		}
	}
	if to := signIn(steps[0], steps[3], ""); to != "/?error=sign_in_failed" {
		t.Errorf("a secret that is gone still opens a sign-in: %s", to)
	}
}

func TestResealCommand(t *testing.T) {
	store := portal.NewMemory()
	before, _ := portal.NewVault([]byte(oldSecret))
	both, _ := portal.NewVault([]byte(newSecret), []byte(oldSecret))
	add := func(id string, value []byte) {
		t.Helper()
		if err := store.CreateGame(t.Context(), portal.Game{ID: id, SealedKey: value}); err != nil {
			t.Fatal(err)
		}
	}
	sealed, _ := before.Seal("city", []byte("the-admin-key"))
	add("city", sealed)
	add("arena", []byte("damaged"))
	var out bytes.Buffer
	if err := reseal(t.Context(), store, both, 0, &out); err == nil || !strings.Contains(out.String(), "unreadable: game arena") {
		t.Fatalf("%v: %s", err, &out)
	}
	if log, _ := store.Log(t.Context(), 0, 1); len(log) != 0 {
		t.Fatalf("nothing changed, but the log has %v", log)
	}
	if err := store.DeleteGame(t.Context(), "arena"); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := reseal(t.Context(), store, both, 0, &out); err != nil || !strings.Contains(out.String(), "1 encrypted again, 1 now current, 0 left, 0 unreadable") {
		t.Fatalf("%v: %s", err, &out)
	}
	log, _ := store.Log(t.Context(), 0, 1)
	if len(log) != 1 || log[0].Action != "secret.reseal" || log[0].Login != portal.Operator || log[0].Detail != "1 values encrypted again, key "+both.KeyID() {
		t.Fatalf("log %v", log)
	}
	if err := reseal(t.Context(), store, both, 0, io.Discard); err != nil {
		t.Fatalf("a second run: %v", err)
	}
	if all := out.String() + log[0].Detail; strings.Contains(all, "the-admin-key") || strings.Contains(all, oldSecret) || strings.Contains(all, newSecret) {
		t.Fatalf("a secret in %s", all)
	}
}

func TestAcceptUnreadable(t *testing.T) {
	store := portal.NewMemory()
	right, _ := portal.NewVault([]byte(oldSecret))
	wrong, _ := portal.NewVault([]byte(newSecret))
	for _, id := range []string{"arena", "city"} {
		sealed, _ := right.Seal(id, []byte("the-admin-key"))
		if err := store.CreateGame(t.Context(), portal.Game{ID: id, SealedKey: sealed}); err != nil {
			t.Fatal(err)
		}
	}
	run := func(v *portal.Vault, accept int) (string, error) {
		t.Helper()
		var out bytes.Buffer
		err := reseal(t.Context(), store, v, accept, &out)
		if all := out.String(); strings.Contains(all, "the-admin-key") || strings.Contains(all, oldSecret) || strings.Contains(all, newSecret) {
			t.Fatalf("a secret in %s", all)
		}
		return out.String(), err
	}
	has := func(what, out string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("%s: no %q in %s", what, w, out)
			}
		}
	}
	out, err := run(wrong, 0)
	if !errors.Is(err, portal.ErrUnreadable) {
		t.Fatal(err)
	}
	has("never replaced", out, "unreadable: game arena\nunreadable: game city\n2 of 2 stored values", "WARNING: not one value opens")
	if _, err := run(right, 0); err != nil {
		t.Fatal(err)
	}
	for _, accept := range []int{0, 1} {
		out, err := run(wrong, accept)
		if !errors.Is(err, portal.ErrUnreadable) || strings.Contains(out, "Going on") {
			t.Fatalf("%v %s", err, out)
		}
		has("before", out, "WARNING: the portal uses the secret of key "+right.KeyID(), "If other replicas work", "--accept-unreadable=2 goes on", "deletes nothing", "nothing can be stored with another secret", wrong.KeyID())
		if key, _ := store.WriteKey(t.Context()); key != right.KeyID() {
			t.Fatal("changed without the right number")
		}
	}
	if out, err = run(wrong, 2); err != nil {
		t.Fatal(err)
	}
	warned, done := strings.Index(out, "WARNING"), strings.Index(out, "0 encrypted again")
	if warned < 0 || done < warned {
		t.Errorf("the warning comes too late: %s", out)
	}
	has("after", out, "Going on without them", "2 unreadable", "were not changed", "--reset-link=EMAIL", "If this was a mistake, go back now: run --reseal with the secret that the other replicas use")
	log, _ := store.Log(t.Context(), 0, 1)
	if want := "0 values encrypted again, key " + wrong.KeyID() + ", before it key " + right.KeyID() + ", 2 unreadable values left as they are"; log[0].Action != "secret.reseal" || log[0].Detail != want {
		t.Errorf("log %+v, want %s", log[0], want)
	}
	back, _ := portal.NewVault([]byte(oldSecret), []byte(newSecret))
	if out, err = run(back, 0); err != nil || !strings.Contains(out, "2 now current, 0 left, 0 unreadable") {
		t.Fatalf("%v %s", err, out)
	}
}

// What a provider says about the code decides whether staff cannot sign in, or somebody made the code up.
func TestSignInFailuresOfTheProvider(t *testing.T) {
	var status int
	var body string
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	defer idp.Close()
	cfg := oidc.Config{Issuer: idp.URL, ClientID: "portal", AuthURL: idp.URL + "/auth", TokenURL: idp.URL + "/token", PlayerClaim: "email",
		RedirectURL: "http://127.0.0.1:8090" + portal.CallbackPath, AllowInsecureHTTP: true}
	way, err := flows(cfg, vouch{idp.URL}, options{secret: oldSecret, secondSecret: newSecret})
	if err != nil {
		t.Fatal(err)
	}
	v, _ := portal.NewVault([]byte(oldSecret))
	for _, tc := range []struct {
		status     int
		body, want string
	}{
		{400, `{"error":"invalid_grant","error_description":"x"}`, "failed"},
		{400, `{"error":"invalid_client"}`, "unavailable"},
		{401, `{"error":"invalid_client"}`, "unavailable"},
		{400, "<html>", "unavailable"},
		{500, `{"error":"invalid_grant"}`, "unavailable"},
		{503, "", "unavailable"},
	} {
		status, body = tc.status, tc.body
		reg := obs.NewRegistry()
		h := portal.Handler(portal.Config{Store: portal.NewMemory(), SignIn: way, Issuer: idp.URL, Vault: v, Gateways: portal.NewGateways(v, time.Now),
			PublicURL: "http://127.0.0.1:8090", Metrics: portal.NewMetrics(reg), Log: slog.New(slog.DiscardHandler)})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/login", nil))
		to, err := url.Parse(w.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("GET", portal.CallbackPath+"?code=made-up&state="+to.Query().Get("state"), nil)
		for _, c := range w.Result().Cookies() {
			req.AddCookie(c)
		}
		h.ServeHTTP(httptest.NewRecorder(), req)
		var out strings.Builder
		_, _ = reg.WriteTo(&out)
		for _, result := range []string{"failed", "unavailable"} {
			n := map[bool]string{true: " 1\n", false: " 0\n"}[result == tc.want]
			if !strings.Contains(out.String(), `portal_sign_ins_total{way="sso",result="`+result+`"}`+n) {
				t.Errorf("%d %s: %s is not%s", tc.status, tc.body, result, n)
			}
		}
	}
}
