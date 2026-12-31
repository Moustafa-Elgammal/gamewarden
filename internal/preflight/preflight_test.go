package preflight

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/redisconf/redistest"
	"github.com/Moustafa-Elgammal/gamewarden/pkg/agentsig"
)

const (
	marker    = "MARKER-do-not-print"
	readPath1 = "/api/v1/city"
)

// setup is a studio whose setup is right. A test breaks one thing in it.
type setup struct {
	t     *testing.T
	o     Options
	roots *x509.CertPool

	lax      func(*http.Request) bool // a badly signed request that the backend lets in
	answer   func() string            // the backend's body
	resource map[string]any           // protected resource metadata
	server   map[string]any           // authorization server metadata
	idp      map[string]any           // discovery document
	keys     any
	mcp      func(*http.Request) int
	gateway  http.HandlerFunc // replaces the whole gateway when set
	info     map[string]string

	mu       sync.Mutex
	backend  []string // method and path of every request
	commands []string // sent to Redis
}

func newSetup(t *testing.T) *setup {
	t.Helper()
	s := &setup{t: t, roots: x509.NewCertPool()}
	writeJSON := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }

	s.lax = func(*http.Request) bool { return false }
	s.answer = func() string { return `{"note":"` + marker + `"}` }
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.backend = append(s.backend, r.Method+" "+r.URL.Path)
		s.mu.Unlock()
		if !signed(r, marker, time.Now()) && !s.lax(r) {
			http.Error(w, marker, http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprint(w, s.answer())
	}))
	t.Cleanup(backend.Close)

	gw := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case s.gateway != nil:
			s.gateway(w, r)
		case r.URL.Path == "/.well-known/oauth-protected-resource/mcp":
			writeJSON(w, s.resource)
		case r.URL.Path == "/.well-known/oauth-authorization-server":
			writeJSON(w, s.server)
		case r.URL.Path == "/mcp" && r.Method == http.MethodPost:
			http.Error(w, marker, s.mcp(r))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(gw.Close)
	s.roots.AddCert(gw.Certificate()) // every httptest server has the same one
	s.resource = map[string]any{"resource": gw.URL + "/mcp", "authorization_servers": []string{gw.URL}, "scopes_supported": []string{"coach"}, "x": marker}
	s.server = map[string]any{"issuer": gw.URL, "scopes_supported": []string{"coach"}}
	s.mcp = func(*http.Request) int { return http.StatusUnauthorized }

	idp := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			writeJSON(w, s.idp)
		case "/keys":
			writeJSON(w, s.keys)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(idp.Close)
	s.idp = map[string]any{
		"issuer": idp.URL, "authorization_endpoint": idp.URL + "/auth", "token_endpoint": idp.URL + "/token", "jwks_uri": idp.URL + "/keys",
		"code_challenge_methods_supported": []string{"plain", "S256"}, "id_token_signing_alg_values_supported": []string{"HS256", "RS256"},
	}
	s.keys = keySet(rsaKey(t, "sig", ""))

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	s.info = map[string]string{"persistence": "# Persistence\r\nloading:0\r\naof_enabled:1\r\n", "memory": "# Memory\r\nmaxmemory_policy:noeviction\r\n"}
	go redistest.Server{User: "gw", Pass: marker, Info: s.info, Seen: func(c string) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.commands = append(s.commands, c)
	}}.Serve(ln)

	s.o = Options{
		Manifest: "../../examples/city/manifest.yaml", BackendURL: backend.URL, BackendAllowPrivate: true, SigningSecret: []byte(marker),
		PublicURL: gw.URL, OIDCIssuer: idp.URL, RedisAddr: ln.Addr().String(), RedisUsername: "gw", RedisPassword: marker,
		Replicas: 2, ClientIPHeader: "X-Real-IP", Timeout: 20 * time.Second,
	}
	return s
}

func signed(r *http.Request, secret string, now time.Time) bool {
	_, err := agentsig.Verify(r, nil, func(string) []byte { return []byte(secret) }, now, 0)
	return err == nil
}

// run returns the findings and checks what holds for every run: nothing secret in them, and a
// remedy exactly when something is to be done.
func (s *setup) run() []Finding {
	s.t.Helper()
	found := run(context.Background(), s.o, s.roots)
	if text := fmt.Sprintf("%+v", found); strings.Contains(text, marker) || strings.Contains(text, "127.0.0.1") {
		s.t.Errorf("a finding shows a secret, a body or an address: %s", text)
	}
	seen, idle, broken := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, f := range found {
		if seen[f.Check] {
			s.t.Errorf("%q is reported twice", f.Check)
		}
		seen[f.Check] = true
		if strings.HasPrefix(f.Detail, "not run") {
			idle[f.Area] = true
			if f.Status == Pass {
				s.t.Errorf("%q did not run and is pass", f.Check)
			}
		}
		broken[f.Area] = broken[f.Area] || f.Status == Fix
		if (f.Remedy == "") != (f.Status == Pass) {
			s.t.Errorf("%q is %s with the remedy %q", f.Check, f.Status, f.Remedy)
		}
	}
	// What was asked for and did not run must not end as a good result.
	for area, address := range map[string]string{
		"backend": s.o.BackendURL, "gateway": s.o.PublicURL, "identity": s.o.OIDCIssuer, "redis": s.o.RedisAddr,
	} {
		if address != "" && idle[area] && !broken[area] {
			s.t.Errorf("checks of %s were asked for and did not run, and nothing there is fix", area)
		}
	}
	return found
}

// notPass returns the status of every finding that is not pass.
func notPass(found []Finding) map[string]Status {
	out := map[string]Status{}
	for _, f := range found {
		if f.Status != Pass {
			out[f.Check] = f.Status
		}
	}
	return out
}

func detail(found []Finding, check string) string {
	for _, f := range found {
		if f.Check == check {
			return f.Detail
		}
	}
	return ""
}

const allChecks = 26

func TestAGoodSetupPasses(t *testing.T) {
	s := newSetup(t)
	found := s.run()
	if bad := notPass(found); !maps.Equal(bad, reviews(checkClientIP)) { // nobody can see that from outside
		t.Fatalf("not pass: %v", bad)
	}
	if len(found) != allChecks {
		t.Errorf("%d findings, want %d", len(found), allChecks)
	}
	if !strings.Contains(detail(found, checkRepeat), "by hand") {
		t.Error("the repeated key must remind of testing an action by hand, also when it passes")
	}
	// Read only: one path with GET on the backend, and nothing but the sign-in, PING and INFO on Redis.
	for _, r := range s.backend {
		if r != "GET "+readPath1 {
			t.Errorf("the backend got %s", r)
		}
	}
	if len(s.backend) != 10 {
		t.Errorf("the backend got %d requests, want 10", len(s.backend))
	}
	for _, c := range s.commands {
		if !slices.Contains([]string{"hello", "auth", "ping", "info"}, c) {
			t.Errorf("Redis got %s", c)
		}
	}
}

// A Redis that knows HELLO is one where the client would also ask for maintenance messages and
// name itself. Preflight sends neither.
func TestRedisGetsOnlyPingAndInfo(t *testing.T) {
	s := newSetup(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	var mu sync.Mutex
	var got []string
	go redistest.Server{User: "gw", Pass: marker, Info: s.info, RESP3: true, Seen: func(c string) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, c)
	}}.Serve(ln)
	s.o.RedisAddr = ln.Addr().String()
	if bad := notPass(s.run()); !maps.Equal(bad, reviews(checkClientIP)) {
		t.Errorf("not pass: %v", bad)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"hello", "ping", "info", "info"}; !slices.Equal(got, want) {
		t.Errorf("Redis got %v, want %v", got, want)
	}
}

func TestWithoutFlagsOnlyTheManifestPasses(t *testing.T) {
	found := Run(context.Background(), Options{Manifest: "../../examples/city/manifest.yaml"})
	if len(found) != allChecks {
		t.Errorf("%d findings, want %d: a check that did not run must be reported", len(found), allChecks)
	}
	for _, f := range found {
		want := Review
		if f.Area == "manifest" {
			want = Pass
		}
		if f.Status != want {
			t.Errorf("%s, %s: %s, want %s", f.Area, f.Check, f.Status, want)
		}
	}
}

func reviews(names ...string) map[string]Status {
	out := map[string]Status{}
	for _, n := range names {
		out[n] = Review
	}
	return out
}

func with(m map[string]Status, check string, s Status) map[string]Status {
	m[check] = s
	return m
}

var (
	backendNames = func() []string {
		var out []string
		for _, c := range BackendChecks(Backend{}) {
			out = append(out, c.Name)
		}
		return append(out, checkRepeat)
	}()
	gatewayNames = []string{checkPublic, checkMetadata, checkNoToken, checkDevAuth, checkScopes}
	idNames      = []string{checkDiscovery, checkIssuer, checkPKCE, checkAlgs, checkKeys}
	redisNames   = []string{checkPing, checkAOF, checkEviction}
)

// Each case breaks one thing. want is every finding that is not pass, so a case also shows that
// nothing else is blamed.
func TestOneBrokenThing(t *testing.T) {
	scopes := func(m map[string]any, v ...string) { m["scopes_supported"] = v }
	n := 0 // counts backend answers
	for _, tc := range []struct {
		name string
		edit func(*setup)
		want map[string]Status
	}{
		{"backend takes unsigned requests", func(s *setup) {
			s.lax = func(r *http.Request) bool { return r.Header.Get(agentsig.HeaderSignature) == "" }
		}, map[string]Status{"a request with no signature is refused": Fix}},
		{"backend takes any secret", func(s *setup) {
			s.lax = func(r *http.Request) bool { return signed(r, "not-the-secret", time.Now()) }
		}, map[string]Status{"a request signed with the wrong secret is refused": Fix}},
		{"backend takes old requests", func(s *setup) {
			s.lax = func(r *http.Request) bool { return signed(r, marker, time.Now().Add(-time.Hour)) }
		}, map[string]Status{"a request with an old timestamp is refused": Fix}},
		{"backend takes requests from the future", func(s *setup) {
			s.lax = func(r *http.Request) bool { return signed(r, marker, time.Now().Add(time.Hour)) }
		}, map[string]Status{"a request with a timestamp far in the future is refused": Fix}},
		{"backend ignores the query", func(s *setup) {
			s.lax = func(r *http.Request) bool {
				r.URL.RawQuery = ""
				return signed(r, marker, time.Now())
			}
		}, map[string]Status{"a request whose signed query was changed in transit is refused": Fix}},
		{"backend ignores which player was signed", func(s *setup) {
			s.lax = func(r *http.Request) bool {
				if r.Header.Get(agentsig.HeaderPlayer) == "" {
					return false
				}
				r.Header.Set(agentsig.HeaderPlayer, "preflight")
				return signed(r, marker, time.Now())
			}
		}, map[string]Status{"a request for a different player than the one signed is refused": Fix}},
		{"backend does without a player", func(s *setup) {
			s.lax = func(r *http.Request) bool {
				return r.Header.Get(agentsig.HeaderPlayer) == "" && r.Header.Get(agentsig.HeaderSignature) != ""
			}
		}, map[string]Status{"a request with no player header is refused": Fix}},
		{"backend answers a repeated key differently", func(s *setup) {
			s.answer = func() string { n++; return fmt.Sprint(n) }
		}, map[string]Status{checkRepeat: Review}},
		{"the secret is not the backend's", func(s *setup) { s.o.SigningSecret = []byte("other") },
			with(reviews(backendNames...), backendNames[0], Fix)},
		{"backend is down", func(s *setup) { s.o.BackendURL = "http://" + closedPort(s.t) },
			with(reviews(backendNames...), backendNames[0], Fix)},
		{"backend is private", func(s *setup) { s.o.BackendAllowPrivate = false },
			with(reviews(backendNames...), backendNames[0], Fix)},
		{"backend address is not one", func(s *setup) { s.o.BackendURL = "ftp://user:" + marker + "@game" },
			with(reviews(backendNames...), backendNames[0], Fix)},
		{"no signing secret", func(s *setup) { s.o.SigningSecret = nil },
			with(reviews(backendNames...), backendNames[0], Fix)},

		{"gateway redirects", func(s *setup) {
			s.gateway = func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/mcp" {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				http.Redirect(w, r, "https://"+marker+".test/", http.StatusFound)
			}
		}, map[string]Status{checkPublic: Fix, checkMetadata: Review, checkScopes: Review}},
		{"gateway certificate is not trusted", func(s *setup) { s.roots = x509.NewCertPool(); s.o.OIDCIssuer = "" },
			with(reviews(append(slices.Clone(gatewayNames), idNames...)...), checkPublic, Fix)},
		{"gateway is down", func(s *setup) { s.o.PublicURL = "https://" + closedPort(s.t) },
			with(reviews(gatewayNames...), checkPublic, Fix)},
		{"public address has a password", func(s *setup) {
			s.o.PublicURL = strings.Replace(s.o.PublicURL, "https://", "https://user:"+marker+"@", 1)
		}, with(reviews(gatewayNames...), checkPublic, Fix)},
		{"metadata for another address", func(s *setup) { s.resource["resource"] = "https://" + marker + ".test/mcp" },
			map[string]Status{checkMetadata: Fix}},
		{"metadata names another authorization server", func(s *setup) { s.resource["authorization_servers"] = []string{"https://" + marker} },
			map[string]Status{checkMetadata: Fix}},
		{"another issuer", func(s *setup) { s.server["issuer"] = "https://" + marker }, map[string]Status{checkMetadata: Fix}},
		{"metadata too large", func(s *setup) { s.resource["pad"] = strings.Repeat("x", maxBody) },
			map[string]Status{checkMetadata: Fix, checkScopes: Review}},
		{"/mcp is open", func(s *setup) { s.mcp = func(*http.Request) int { return http.StatusOK } },
			map[string]Status{checkNoToken: Fix, checkDevAuth: Fix}},
		{"dev auth", func(s *setup) {
			s.mcp = func(r *http.Request) int {
				if r.Header.Get("X-Dev-Player") != "" {
					return http.StatusBadRequest
				}
				return http.StatusUnauthorized
			}
		}, map[string]Status{checkDevAuth: Fix}},
		{"resource offers operator", func(s *setup) { scopes(s.resource, "coach", "operator") }, map[string]Status{checkScopes: Fix}},
		{"server offers operator", func(s *setup) { scopes(s.server, "coach", "operator") }, map[string]Status{checkScopes: Fix}},
		{"operator is wanted", func(s *setup) {
			scopes(s.server, "coach", "operator")
			s.o.MaxScope = core.ScopeOperator
		}, map[string]Status{}},
		{"no scopes", func(s *setup) { delete(s.server, "scopes_supported") }, map[string]Status{checkScopes: Fix}},

		{"no discovery", func(s *setup) { s.o.OIDCIssuer += "/realm" }, with(reviews(idNames...), checkDiscovery, Fix)},
		{"provider over http", func(s *setup) { s.o.OIDCIssuer = "http://login.example.test" }, with(reviews(idNames...), checkDiscovery, Fix)},
		{"token endpoint over http", func(s *setup) { s.idp["token_endpoint"] = "http://127.0.0.1/token" }, map[string]Status{checkDiscovery: Fix}},
		{"issuer with a slash", func(s *setup) { s.o.OIDCIssuer += "/" }, map[string]Status{checkIssuer: Fix}},
		{"plain PKCE only", func(s *setup) { s.idp["code_challenge_methods_supported"] = []string{"plain"} }, map[string]Status{checkPKCE: Fix}},
		{"PKCE not announced", func(s *setup) { delete(s.idp, "code_challenge_methods_supported") }, map[string]Status{checkPKCE: Review}},
		{"no accepted algorithm", func(s *setup) { s.idp["id_token_signing_alg_values_supported"] = []string{"PS256"} }, map[string]Status{checkAlgs: Fix}},
		{"no keys", func(s *setup) { s.keys = map[string]any{"keys": []any{}} }, map[string]Status{checkKeys: Fix}},
		{"keys for encryption only", func(s *setup) {
			s.keys = keySet(rsaKey(s.t, "enc", ""))
		}, map[string]Status{checkKeys: Fix}},
		{"a symmetric key", func(s *setup) { s.keys = keySet(map[string]string{"kty": "oct", "k": "c2VjcmV0"}) }, map[string]Status{checkKeys: Fix}},
		{"a key of no known type", func(s *setup) { s.keys = keySet(map[string]string{"kty": "new"}) }, map[string]Status{checkKeys: Fix}},
		{"a key that is not one", func(s *setup) { s.keys = keySet(map[string]string{"kty": "RSA"}, rsaKey(s.t, "sig", "")) }, map[string]Status{checkKeys: Fix}},
		{"an unknown key next to a good one", func(s *setup) {
			s.keys = keySet(map[string]string{"kty": "EC", "crv": "secp256k1", "alg": "ES256K"}, map[string]string{"kty": "OKP", "crv": "Ed448"}, rsaKey(s.t, "", ""))
		}, map[string]Status{}},
		{"a key for another algorithm", func(s *setup) {
			s.idp["id_token_signing_alg_values_supported"], s.o.OIDCAlgs = []string{"ES256"}, "ES256"
		}, map[string]Status{checkKeys: Fix}},
		{"a key marked for another algorithm", func(s *setup) { s.keys = keySet(rsaKey(s.t, "sig", "RS512")) }, map[string]Status{checkKeys: Fix}},
		{"a key on another curve", func(s *setup) {
			s.idp["id_token_signing_alg_values_supported"], s.o.OIDCAlgs = []string{"ES256"}, "ES256"
			s.keys = keySet(ecKey(s.t, elliptic.P384()))
		}, map[string]Status{checkKeys: Fix}},
		{"an EC key", func(s *setup) {
			s.idp["id_token_signing_alg_values_supported"], s.o.OIDCAlgs = []string{"ES256"}, "ES256"
			s.keys = keySet(ecKey(s.t, elliptic.P256()))
		}, map[string]Status{}},
		{"an Ed25519 key", func(s *setup) {
			s.idp["id_token_signing_alg_values_supported"], s.o.OIDCAlgs = []string{"EdDSA"}, "EdDSA"
			pub, _, _ := ed25519.GenerateKey(rand.Reader)
			s.keys = keySet(jose.JSONWebKey{Key: pub})
		}, map[string]Status{}},
		{"key set over http", func(s *setup) { s.idp["jwks_uri"] = "http://127.0.0.1/keys" }, map[string]Status{checkKeys: Fix}},

		{"wrong Redis password", func(s *setup) { s.o.RedisPassword = "other" }, with(reviews(append(slices.Clone(redisNames), checkReplicas)...), checkPing, Fix)},
		{"Redis is down", func(s *setup) { s.o.RedisAddr = closedPort(s.t) }, with(reviews(append(slices.Clone(redisNames), checkReplicas)...), checkPing, Fix)},
		{"Redis address with a password", func(s *setup) { s.o.RedisAddr = marker + "@redis:6379" }, with(reviews(append(slices.Clone(redisNames), checkReplicas)...), checkPing, Fix)},
		{"Redis CA file is missing", func(s *setup) { s.o.RedisTLS, s.o.RedisTLSCAFile = true, "/nope/"+marker },
			with(reviews(append(slices.Clone(redisNames), checkReplicas)...), checkPing, Fix)},
		{"Redis without an append only file", func(s *setup) { s.info["persistence"] = "aof_enabled:0\r\n" }, map[string]Status{checkAOF: Review}},
		{"Redis evicts", func(s *setup) { s.info["memory"] = "maxmemory_policy:allkeys-lru\r\n" }, map[string]Status{checkEviction: Fix}},
		{"Redis hides INFO", func(s *setup) { clear(s.info) }, map[string]Status{checkAOF: Review, checkEviction: Review}},

		{"replicas without Redis", func(s *setup) { s.o.RedisAddr = "" }, with(reviews(redisNames...), checkReplicas, Fix)},
		{"one replica without Redis", func(s *setup) { s.o.RedisAddr, s.o.Replicas = "", 1 }, reviews(redisNames...)},
		{"no client address header", func(s *setup) { s.o.ClientIPHeader = "" }, map[string]Status{}},

		{"manifest is missing", func(s *setup) { s.o.Manifest = "/nope/" + marker },
			with(with(reviews(append(slices.Clone(backendNames), checkManifestRead)...), checkManifestValid, Fix), backendNames[0], Fix)},
		{"manifest is broken", func(s *setup) { s.o.Manifest = manifestFile(s.t, `{"version":1,"tools":[],"`+marker+`":1}`) },
			with(with(reviews(append(slices.Clone(backendNames), checkManifestRead)...), checkManifestValid, Fix), backendNames[0], Fix)},
		{"manifest without read tools", func(s *setup) {
			s.o.Manifest = manifestFile(s.t, `{"version":1,"tools":[{"name":"go_now","description":"d","tier":"safe","http":{"method":"GET","url":"/go"}}]}`)
		}, with(with(reviews(backendNames...), checkManifestRead, Fix), backendNames[0], Fix)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSetup(t)
			tc.edit(s)
			tc.want[checkClientIP] = Review // in every run, see TestAGoodSetupPasses
			if got := notPass(s.run()); !maps.Equal(got, tc.want) {
				t.Errorf("not pass: %v\nwant %v", got, tc.want)
			}
		})
	}
}

// Nothing is sent to an address that the gateway would refuse.
func TestAPrivateBackendIsNotCalled(t *testing.T) {
	s := newSetup(t)
	s.o.BackendAllowPrivate = false
	found := s.run()
	if len(s.backend) != 0 {
		t.Errorf("the backend got %v", s.backend)
	}
	if d := detail(found, backendNames[0]); !strings.Contains(d, "--backend-allow-private") {
		t.Errorf("the detail does not name the flag: %q", d)
	}
}

// An action is never called, whatever the options say.
func TestAnActionIsNeverCalled(t *testing.T) {
	s := newSetup(t)
	s.o.ReadTool = "collect_taxes"
	if got := notPass(s.run()); got[backendNames[0]] != Fix || len(s.backend) != 0 {
		t.Errorf("not pass: %v, requests: %v", got, s.backend)
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	hits := 0
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer target.Close()
	redirect := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusTemporaryRedirect))
	defer redirect.Close()
	s := newSetup(t)
	s.o.BackendURL, s.o.PublicURL, s.o.OIDCIssuer = redirect.URL, redirect.URL, redirect.URL
	got := notPass(s.run())
	if hits != 0 {
		t.Errorf("%d requests followed a redirect", hits)
	}
	if got[backendNames[0]] != Fix || got[checkPublic] != Fix || got[checkDiscovery] != Fix {
		t.Errorf("a redirect must be fix: %v", got)
	}
}

func TestTheTimeForTheRunEnds(t *testing.T) {
	s := newSetup(t)
	s.answer = func() string { time.Sleep(time.Second); return "" }
	s.o.Timeout = 200 * time.Millisecond
	found := s.run()
	if d := detail(found, backendNames[0]); d != whyTimeout.Error() {
		t.Errorf("detail %q, want %q", d, whyTimeout.Error())
	}
	if len(found) != allChecks {
		t.Errorf("%d findings, want %d", len(found), allChecks)
	}
	for _, f := range found {
		if f.Status == Pass && f.Area != "manifest" && f.Area != "settings" {
			t.Errorf("%s passed without time to run", f.Check)
		}
	}
}

func TestAnAnswerIsReadUpToALimit(t *testing.T) {
	s := newSetup(t)
	s.resource["pad"] = strings.Repeat("x", maxBody)
	if d := detail(s.run(), checkMetadata); !strings.Contains(d, "larger than 1 MiB") {
		t.Errorf("detail %q, want the size as the reason", d)
	}
}

func TestTransportErrorsAreReduced(t *testing.T) {
	s := newSetup(t)
	for _, tc := range []struct {
		target string
		roots  *x509.CertPool
		want   noAnswer
	}{
		{"http://user:" + marker + "@" + closedPort(t), nil, whyRefused},
		{"http://user:" + marker + "@nowhere.invalid", nil, whyName},
		{strings.Replace(s.o.PublicURL, "//", "//user:"+marker+"@", 1), nil, whyCert},
		{strings.Replace(s.o.BackendURL, "http://", "https://user:"+marker+"@", 1), nil, whyOther},
	} {
		req, err := request(context.Background(), http.MethodGet, tc.target, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := do(newClient(true, tc.roots), req); err != tc.want { //nolint:errorlint // the exact value is the point
			t.Errorf("%v, want %v", err, tc.want)
		}
	}
	if _, err := request(context.Background(), http.MethodGet, "http://user:"+marker+"@bad host/", ""); err == nil || strings.Contains(err.Error(), marker) {
		t.Errorf("err = %v, want one that does not quote the address", err)
	}
}

func TestValidate(t *testing.T) {
	good := Options{Manifest: "../../examples/city/manifest.yaml"}
	for _, tc := range []struct {
		name string
		edit func(*Options)
		want string // part of the error, "" when it is fine
	}{
		{"defaults", func(*Options) {}, ""},
		{"a read tool", func(o *Options) { o.ReadTool = "get_city_state" }, ""},
		{"an action", func(o *Options) { o.ReadTool = "collect_taxes" }, "--read-tool"},
		{"an unknown tool", func(o *Options) { o.ReadTool = marker }, "--read-tool"},
		{"a read tool with POST", func(o *Options) {
			o.Manifest = manifestFile(t, `{"version":1,"tools":[{"name":"look_up","description":"d","tier":"read","http":{"method":"POST","url":"/q"}}]}`)
			o.ReadTool = "look_up"
		}, "--read-tool"},
		{"scope", func(o *Options) { o.MaxScope = marker }, "--max-scope"},
		{"replicas", func(o *Options) { o.Replicas = -1 }, "--replicas"},
		{"timeout", func(o *Options) { o.Timeout = -1 }, "--timeout"},
		{"player", func(o *Options) { o.Player = marker + "\r\nX: y" }, "--player"},
		{"key id", func(o *Options) { o.KeyID = marker + " " }, "--key-id"},
		{"symmetric algorithm", func(o *Options) { o.OIDCAlgs = "HS256" + marker }, "--oidc-algs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := good
			tc.edit(&o)
			err := o.Validate()
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if err != nil && strings.Contains(err.Error(), marker) {
				t.Errorf("the error repeats the value: %v", err)
			}
		})
	}
}

func TestReadPath(t *testing.T) {
	const tool = `{"name":"%s","description":"d","tier":"read","http":{"method":"GET","url":"%s"},"params":{%s}}`
	needs := fmt.Sprintf(tool, "one_house", "/house/{id}", `"id":{"type":"string","optional":true}`)
	free := fmt.Sprintf(tool, "all_houses", "/houses", `"page":{"type":"integer","optional":true}`)
	s := newSetup(t)
	s.o.Manifest = manifestFile(t, `{"version":1,"tools":[`+needs+`,`+free+`]}`)
	s.run()
	if len(s.backend) == 0 || s.backend[0] != "GET /houses" {
		t.Errorf("the backend got %v, want the first tool that needs nothing", s.backend)
	}
	s.backend, s.o.ReadTool = nil, "one_house"
	if got := notPass(s.run()); len(s.backend) != 0 || got[backendNames[0]] != Fix {
		t.Errorf("a tool with a placeholder cannot be called: %v, %v", got, s.backend)
	}
}

func keySet(keys ...any) map[string]any { return map[string]any{"keys": keys} }

// One for all tests: making one takes a while.
var testRSA = sync.OnceValues(func() (*rsa.PrivateKey, error) { return rsa.GenerateKey(rand.Reader, 2048) })

func rsaKey(t *testing.T, use, alg string) any {
	t.Helper()
	k, err := testRSA()
	if err != nil {
		t.Fatal(err)
	}
	return jose.JSONWebKey{Key: &k.PublicKey, Use: use, Algorithm: alg}
}

func ecKey(t *testing.T, c elliptic.Curve) any {
	t.Helper()
	k, err := ecdsa.GenerateKey(c, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return jose.JSONWebKey{Key: &k.PublicKey}
}

// The path is the studio's own text: it can hold a key in its query, or characters that change what
// a terminal shows.
func TestTheReadToolsPathIsNotShown(t *testing.T) {
	s := newSetup(t)
	s.o.Manifest = manifestFile(t, `{"version":1,"tools":[{"name":"get_state","description":"d","tier":"read","http":{"method":"GET","url":"/state?key=PATH\u009b2J\u202e"}}]}`)
	s.o.SigningSecret = []byte("other")
	if text := fmt.Sprintf("%+v", s.run()); strings.ContainsAny(text, "\u009b\u202e") || strings.Contains(text, "PATH") || strings.Contains(text, "/state") {
		t.Errorf("a finding shows the path: %q", text)
	}
}

func TestSettingsSayWhatTheyRestOn(t *testing.T) {
	s := newSetup(t)
	for _, f := range s.run() {
		if f.Check == checkClientIP && !strings.Contains(f.Remedy, "X-Forwarded-For") {
			t.Errorf("client address: %q, want a word about a proxy that appends", f.Remedy)
		}
	}
	s.o.Replicas = 1
	if d := detail(s.run(), checkReplicas); !strings.Contains(d, "one replica") {
		t.Errorf("one replica: %q", d)
	}
}

func closedPort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().String()
}

func manifestFile(t *testing.T, text string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "manifest.json")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}
