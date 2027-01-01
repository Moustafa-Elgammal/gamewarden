package adminapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/adminapi"
	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/auth"
	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/economy"
	"github.com/Moustafa-Elgammal/gamewarden/internal/groups"
	"github.com/Moustafa-Elgammal/gamewarden/internal/studiosig"
	"github.com/Moustafa-Elgammal/gamewarden/pkg/agentsig"
)

var now = time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

const secret = "admin-secret"

type relayList []string

func (l relayList) Players(_ context.Context, tenant string, limit int) ([]string, error) {
	if tenant != "t" {
		return nil, errors.New("wrong tenant")
	}
	return l[:min(len(l), limit)], nil
}

type rig struct {
	cfg    adminapi.Config
	grants *auth.Memory
	events *audit.Ring
	n      int
}

func newRig(t *testing.T) *rig {
	t.Helper()
	clock := now.Add(-time.Hour)
	r := &rig{events: &audit.Ring{}}
	r.grants = auth.NewMemory(func() time.Time { clock = clock.Add(time.Second); return clock })
	r.cfg = adminapi.Config{Tenant: "t", Verifier: studiosig.New(studiosig.Config{KeyID: "admin-1", Secret: []byte(secret)}),
		Grants: r.grants, Activity: r.events, Audit: r.events, Relay: relayList{"alice", "bob", "carol"}, Groups: groups.Unavailable{},
		Economy: &adminapi.Economy{Totals: economy.NewMemory(), Tools: func() []core.Tool { return nil }},
		Now:     func() time.Time { return now }}
	return r
}

func (r *rig) link(t *testing.T, tenant, player, client string) auth.Grant {
	t.Helper()
	if err := r.grants.RegisterClient(t.Context(), auth.Client{ID: client, Name: "Agent " + client}); err != nil {
		t.Fatal(err)
	}
	g, err := r.grants.UpsertGrant(t.Context(), auth.Grant{Tenant: tenant, Player: player, ClientID: client, Resource: "r", Scope: auth.ScopeCoach})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func (r *rig) call(method, path, key string, out any) *httptest.ResponseRecorder {
	r.n++
	var body []byte
	if method == "POST" { // only the limit preview
		body = []byte(oneLimit)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	agentsig.Sign(req, "admin-1", []byte(key), "ops-alice", "k"+strconv.Itoa(r.n), body, time.Now())
	w := httptest.NewRecorder()
	adminapi.Handler(r.cfg).ServeHTTP(w, req)
	if out != nil {
		_ = json.Unmarshal(w.Body.Bytes(), out)
	}
	return w
}

func TestEveryRouteNeedsTheAdminSignature(t *testing.T) {
	r := newRig(t)
	g := r.link(t, "t", "alice", "c1")
	for _, route := range adminapi.Routes {
		method, path, _ := strings.Cut(route, " ")
		path = strings.Replace(path, "{id}", g.ID, 1) + "?player=alice"
		if w := r.call(method, path, "wrong-secret", nil); w.Code != http.StatusUnauthorized {
			t.Errorf("%s with a wrong key: %d, want 401", route, w.Code)
		}
	}
	if left, _ := r.grants.Grants(t.Context(), "t", "alice"); len(left) != 1 {
		t.Error("an unsigned call revoked a grant")
	}
}

type grantPage struct {
	Grants []struct {
		ID, Player string
		ClientName string `json:"client_name"`
	}
	NextCursor string `json:"next_cursor"`
}

func TestGrantsPageThroughEveryPlayer(t *testing.T) {
	r := newRig(t)
	for _, p := range []string{"alice", "bob", "carol"} {
		r.link(t, "t", p, "c1")
	}
	r.link(t, "other", "mallory", "c1")
	var got []string
	path := "/v1/studio/admin/grants?limit=2"
	for path != "" {
		var p grantPage
		if w := r.call("GET", path, secret, &p); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		for _, g := range p.Grants {
			got = append(got, g.Player)
			if g.ClientName != "Agent c1" {
				t.Errorf("client name %q", g.ClientName)
			}
		}
		path = ""
		if p.NextCursor != "" {
			path = "/v1/studio/admin/grants?limit=2&cursor=" + url.QueryEscape(p.NextCursor)
		}
	}
	if s := strings.Join(got, " "); s != "carol bob alice" {
		t.Errorf("players = %q, want each once, newest first, without the other tenant", s)
	}
	var one grantPage
	r.call("GET", "/v1/studio/admin/grants?player=bob", secret, &one)
	if len(one.Grants) != 1 || one.Grants[0].Player != "bob" || one.NextCursor != "" {
		t.Errorf("player filter: %+v", one)
	}
}

func TestRevoke(t *testing.T) {
	r := newRig(t)
	g := r.link(t, "t", "alice", "c1")
	path := "/v1/studio/admin/grants/" + g.ID
	for _, tc := range []struct {
		name, path string
		want       int
	}{
		{"player missing", path, 400},
		{"another player", path + "?player=bob", 404},
		{"unknown id", "/v1/studio/admin/grants/nope?player=alice", 404},
		{"right pair", path + "?player=alice", 204},
		{"again", path + "?player=alice", 404},
	} {
		if w := r.call("DELETE", tc.path, secret, nil); w.Code != tc.want {
			t.Errorf("%s: %d, want %d: %s", tc.name, w.Code, tc.want, w.Body)
		}
	}
	if left, _ := r.grants.Grants(t.Context(), "t", "alice"); len(left) != 0 {
		t.Error("the grant is still active")
	}
	ev, _ := r.events.Query(t.Context(), audit.Query{Tenant: "t"})
	if len(ev) != 1 || ev[0].Tool != adminapi.AuditGrantRevoke || ev[0].Player != "ops-alice" || ev[0].Tier != audit.AdminTier || ev[0].ArgsSHA == "" {
		t.Errorf("audit = %+v, want one event naming the admin", ev)
	}
}

func TestPlayersAndUsage(t *testing.T) {
	r := newRig(t)
	rec := func(player, tool, outcome string, ago time.Duration) {
		r.events.Record(t.Context(), audit.Event{Tenant: "t", Player: player, Tool: tool, Tier: "read", Outcome: outcome, Time: now.Add(-ago)})
	}
	rec("alice", "build", "ok", time.Minute)
	rec("bob", "build", "denied", 5*time.Minute)
	rec("carol", "sell", "error", 30*time.Minute)
	rec("dave", "sell", "ok", 3*time.Hour)

	type players struct {
		Since   time.Time
		More    bool
		Players []audit.PlayerActivity
	}
	for _, tc := range []struct {
		query string
		want  string
		more  bool
	}{
		{"", "alice bob", false},
		{"?minutes=60", "alice bob carol", false},
		{"?minutes=100000", "alice bob carol", false}, // clamped to an hour
		{"?minutes=60&limit=1", "alice", true},
	} {
		var p players
		w := r.call("GET", "/v1/studio/admin/players"+tc.query, secret, &p)
		var names []string
		for _, x := range p.Players {
			names = append(names, x.Player)
		}
		if w.Code != 200 || strings.Join(names, " ") != tc.want || p.More != tc.more || p.Since.IsZero() {
			t.Errorf("players%s: %d %s", tc.query, w.Code, w.Body)
		}
	}

	var u struct{ Tools []audit.ToolUsage }
	if w := r.call("GET", "/v1/studio/admin/usage?hours=24", secret, &u); w.Code != 200 || len(u.Tools) != 2 {
		t.Fatalf("usage: %d %s", w.Code, w.Body)
	}
	if b := u.Tools[0]; b.Tool != "build" || b.OK != 1 || b.Denied != 1 || b.Players != 2 {
		t.Errorf("build = %+v", b)
	}
}

func TestEmptyListsAreArrays(t *testing.T) {
	r := newRig(t)
	r.cfg.Relay = relayList(nil)
	for path, want := range map[string]string{
		"/v1/studio/admin/grants": `"grants":[]`, "/v1/studio/admin/players": `"players":[]`,
		"/v1/studio/admin/usage": `"tools":[]`, "/v1/studio/admin/relay/clients": `"players":[]`,
	} {
		if w := r.call("GET", path, secret, nil); w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
}

func TestRelayClients(t *testing.T) {
	r := newRig(t)
	var got struct {
		Players []string
		More    bool
	}
	r.call("GET", "/v1/studio/admin/relay/clients?limit=2", secret, &got)
	if strings.Join(got.Players, " ") != "alice bob" || !got.More {
		t.Errorf("clients = %+v", got)
	}
	r.cfg.Relay = nil
	if w := r.call("GET", "/v1/studio/admin/relay/clients", secret, nil); w.Code != 404 {
		t.Errorf("relay off: %d, want 404", w.Code)
	}
}

func TestBadParametersAreRefused(t *testing.T) {
	r := newRig(t)
	for _, path := range []string{
		"/v1/studio/admin/grants?limit=0", "/v1/studio/admin/grants?limit=x", "/v1/studio/admin/grants?cursor=x",
		"/v1/studio/admin/grants?cursor=5_", "/v1/studio/admin/players?minutes=-1", "/v1/studio/admin/players?limit=x",
		"/v1/studio/admin/usage?hours=0", "/v1/studio/admin/economy?days=0", "/v1/studio/admin/relay/clients?limit=x",
	} {
		if w := r.call("GET", path, secret, nil); w.Code != 400 || !strings.Contains(w.Body.String(), "detail") {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
}

type broken struct{}

var errBroken = errors.New("store down")

func (broken) AllGrants(context.Context, string, auth.GrantQuery) ([]auth.Grant, error) {
	return nil, errBroken
}
func (broken) Client(context.Context, string) (auth.Client, error)       { return auth.Client{}, errBroken }
func (broken) RevokeGrant(context.Context, string, string, string) error { return errBroken }
func (broken) ActivePlayers(context.Context, string, time.Time, int) ([]audit.PlayerActivity, error) {
	return nil, errBroken
}
func (broken) Usage(context.Context, string, time.Time) ([]audit.ToolUsage, error) {
	return nil, errBroken
}
func (broken) Calls(context.Context, string, []string, time.Time, time.Time, func(audit.Call) bool) error {
	return errBroken
}
func (broken) AgentPlayers(context.Context, string, string, time.Time, time.Time, int) ([]audit.AgentPlayer, error) {
	return nil, errBroken
}
func (broken) Oldest(context.Context, string) (time.Time, error)      { return time.Time{}, errBroken }
func (broken) Players(context.Context, string, int) ([]string, error) { return nil, errBroken }

func TestStoreFailureIs503(t *testing.T) {
	r := newRig(t)
	r.cfg.Grants, r.cfg.Activity, r.cfg.Relay = broken{}, broken{}, broken{}
	r.cfg.Economy.Totals = brokenTotals{}
	for _, route := range adminapi.Routes {
		method, path, _ := strings.Cut(route, " ")
		w := r.call(method, strings.Replace(path, "{id}", "g", 1)+"?player=alice&from=2026-01-01&to=2026-01-02", secret, nil)
		if w.Code != 503 || strings.Contains(w.Body.String(), "store down") {
			t.Errorf("%s: %d %s", route, w.Code, w.Body)
		}
	}
}

// The list of connected clients is read as a whole each time, so one request at a time does it.
type slowRelay struct{ started, goOn chan struct{} }

func (s slowRelay) Players(ctx context.Context, _ string, _ int) ([]string, error) {
	s.started <- struct{}{}
	select {
	case <-s.goOn:
		return []string{"alice"}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestRelayClientsOneAtATime(t *testing.T) {
	r := newRig(t)
	relay := slowRelay{make(chan struct{}, 2), make(chan struct{})}
	r.cfg.Relay = relay
	h := adminapi.Handler(r.cfg)
	call := func(ctx context.Context, idem string) int {
		req := httptest.NewRequestWithContext(ctx, "GET", "/v1/studio/admin/relay/clients", nil)
		agentsig.Sign(req, "admin-1", []byte(secret), "ops-alice", idem, nil, time.Now())
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	first := make(chan int)
	go func() { first <- call(t.Context(), "one") }()
	<-relay.started
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	if got := call(ctx, "two"); got != 503 || len(relay.started) != 0 {
		t.Errorf("the second meanwhile: %d, asked %d times", got, len(relay.started))
	}
	close(relay.goOn)
	if got := <-first; got != 200 {
		t.Errorf("the first: %d", got)
	}
	if got := call(t.Context(), "three"); got != 200 {
		t.Errorf("after it: %d", got)
	}
}

type leavingGrants struct {
	adminapi.Grants
	leave func()
}

func (l leavingGrants) RevokeGrant(ctx context.Context, tenant, player, id string) error {
	l.leave()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return l.Grants.RevokeGrant(ctx, tenant, player, id)
}

// A revocation leaves its trace also when nobody waits for the answer.
func TestTheCallerLeaves(t *testing.T) {
	r := newRig(t)
	g := r.link(t, "t", "alice", "c1")
	ctx, leave := context.WithCancel(t.Context())
	r.cfg.Grants = leavingGrants{r.grants, leave}
	req := httptest.NewRequestWithContext(ctx, "DELETE", "/v1/studio/admin/grants/"+g.ID+"?player=alice", nil)
	agentsig.Sign(req, "admin-1", []byte(secret), "ops-alice", "k", nil, time.Now())
	adminapi.Handler(r.cfg).ServeHTTP(httptest.NewRecorder(), req)
	events, _ := r.events.Query(t.Context(), audit.Query{Tenant: "t"})
	if ctx.Err() == nil || len(events) != 1 || events[0].Tool != adminapi.AuditGrantRevoke {
		t.Fatalf("audit %+v", events)
	}
}
