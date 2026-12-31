package portal_test

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/portal"
)

// newest is the last entry of the staff log, as "action detail".
func (r *rig) newest() string {
	r.t.Helper()
	all, err := r.store.Log(r.t.Context(), 0, 1)
	if err != nil || len(all) == 0 {
		r.t.Fatalf("log: %v %v", all, err)
	}
	return all[0].Action + " " + all[0].Detail
}

// block is what another admin does meanwhile.
func (r *rig) block(id string) {
	if err := r.store.UpdateStaff(r.t.Context(), portal.Operator, id, portal.Access{portal.AllGames: portal.RoleAdmin}, true); err != nil {
		r.t.Error(err)
	}
}

func (r *rig) idOf(c *http.Cookie) string {
	r.t.Helper()
	return r.do(c, "GET", "/api/session", "", 200)["id"].(string)
}

// lateBody is a body whose end comes after then ran.
type lateBody struct {
	io.Reader
	then func()
}

func (b *lateBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if err == io.EOF && b.then != nil {
		b.then()
		b.then = nil
	}
	return n, err
}

// serve is do for a request that a test made itself.
func (r *rig) serve(c *http.Cookie, req *http.Request) (int, string) {
	req.AddCookie(c)
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

// Somebody who is blocked while their request waits must not get it through. The wait can be for the
// body, for the gateway's answer to a question before it, or for another publication.
func TestBlockedWhileTheRequestWaits(t *testing.T) {
	const city = "/api/games/city"
	t.Run("for its body", func(t *testing.T) {
		for call, body := range map[string]string{
			"PUT " + city + "/switches":                   `{"stop":true}`,
			"POST " + city + "/changes":                   draft(manifestWith("two"), 1, 0),
			"POST " + city + "/versions/1/activate":       `{}`,
			"DELETE " + city + "/agents/g?player=a":       `{}`,
			"POST /api/games":                             game("new", "https://new.example"),
			"PUT " + city:                                 game("city", "https://new.example"),
			"POST /api/invites":                           `{"access":{"*":"admin"}}`,
			"POST /api/roles":                             `{"name":"Mine","permissions":[]}`,
			"PUT /api/staff/ada":                          `{"access":{"*":"admin"}}`,
			"PUT " + city + "/changes/draft":              draft(manifestWith("two"), 1, 1),
			"POST " + city + "/changes/draft/publish":     `{"rev":1}`,
			"DELETE " + city + "/changes/draft?because=x": `{}`,
		} {
			t.Run(call, func(t *testing.T) {
				r, admin, now, sb, before := toolRig(t)
				eve := r.join(admin, "eve", `{"*":"admin"}`)
				id := r.idOf(eve)
				made := r.do(admin, "POST", city+"/changes", draft(manifestWith("one more"), 1, 0), 201)["id"].(string)
				was := r.newest()
				var asked []string
				*before = func(q *http.Request) bool { asked = append(asked, q.Method+" "+q.URL.Path); return true }
				method, path, _ := strings.Cut(strings.Replace(call, "/draft", "/"+made, 1), " ")
				req := httptest.NewRequest(method, path, &lateBody{strings.NewReader(body), func() { r.block(id) }})
				if code, answer := r.serve(eve, req); code != 401 {
					t.Errorf("%d %s", code, answer)
				}
				if list, _ := sb.Switches(t.Context()); len(list) != 0 || now.m.Tools[0].Description != "one" || len(asked) != 0 || r.newest() != was {
					t.Errorf("asked the gateway for %v, log: %s", asked, r.newest())
				}
			})
		}
	})

	t.Run("for the gateway", func(t *testing.T) {
		for _, tc := range []struct{ name, method, path, body, blockAt string }{
			{"publish", "POST", "/changes/draft/publish", `{"rev":1}`, "GET /v1/studio/manifest"},
			{"save a draft", "PUT", "/changes/draft", draft(manifestWith("two"), 1, 1), "POST /v1/studio/manifest/validate"},
			{"make a draft", "POST", "/changes", draft(manifestWith("two"), 1, 0), "POST /v1/studio/manifest/validate"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				r, admin, now, _, before := toolRig(t)
				eve := r.join(admin, "eve", `{"*":"admin"}`)
				id := r.idOf(eve)
				made := r.do(admin, "POST", city+"/changes", draft(manifestWith("a draft"), 1, 0), 201)["id"].(string)
				*before = func(q *http.Request) bool {
					if q.Method+" "+q.URL.Path == tc.blockAt {
						r.block(id)
					} else {
						t.Errorf("then %s %s", q.Method, q.URL.Path)
					}
					return true
				}
				r.do(eve, tc.method, city+strings.Replace(tc.path, "/draft", "/"+made, 1), tc.body, 401)
				*before = nil
				all := r.do(admin, "GET", city+"/changes", "", 200)["changes"].([]any)
				if one := all[0].(map[string]any); len(all) != 1 || one["rev"] != 1.0 || one["state"] != "draft" || now.m.Tools[0].Description != "one" {
					t.Errorf("%v, live %q", all, now.m.Tools[0].Description)
				}
			})
		}
	})

	t.Run("for another publication", func(t *testing.T) {
		r, admin, now, _, before := toolRig(t)
		eve := r.join(admin, "eve", `{"*":"admin"}`)
		id := r.idOf(eve)
		publish := func(text string) string {
			return city + "/changes/" + r.do(admin, "POST", city+"/changes", draft(manifestWith(text), 1, 0), 201)["id"].(string) + "/publish"
		}
		first, second := publish("first"), publish("second")
		started, goOn := make(chan struct{}), make(chan struct{})
		*before = func(q *http.Request) bool {
			if q.Method == http.MethodPut {
				close(started)
				<-goOn
			}
			return true
		}
		done := make(chan int, 3)
		send := func(c *http.Cookie, path, body string) {
			code, _ := r.serve(c, httptest.NewRequest("POST", path, strings.NewReader(body)))
			done <- code
		}
		go send(admin, first, `{"rev":1}`)
		<-started
		go send(eve, second, `{"rev":1}`)
		go send(eve, city+"/versions/1/activate", ``)
		time.Sleep(50 * time.Millisecond) // both wait now
		r.block(id)
		close(goOn)
		got := map[int]int{}
		for range 3 {
			got[<-done]++
		}
		if got[200] != 1 || got[401] != 2 || now.m.Tools[0].Description != "first" {
			t.Errorf("answers %v, live %q", got, now.m.Tools[0].Description)
		}
	})
}

// A change that reaches a gateway is finished and in the staff log, also when the browser is gone
// before the answer.
func TestTheBrowserLeaves(t *testing.T) {
	for _, tc := range []struct{ name, method, path, body, log string }{
		{"stop", "PUT", "/switches", `{"stop":true}`, "tool.stop every tool"},
		{"roll back", "POST", "/versions/1/activate", "", "tools.rollback version 1"},
		{"publish", "POST", "/changes/draft/publish", `{"rev":1}`, "tools.publish New text, version 2, by ada@example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, admin, _, _, before := toolRig(t)
			made := r.do(admin, "POST", "/api/games/city/changes", draft(manifestWith("two"), 1, 0), 201)["id"].(string)
			ctx, leave := context.WithCancel(t.Context())
			*before = func(q *http.Request) bool {
				if q.Method != http.MethodGet {
					leave()
					time.Sleep(20 * time.Millisecond)
				}
				return true
			}
			path := "/api/games/city" + strings.Replace(tc.path, "/draft", "/"+made, 1)
			r.serve(admin, httptest.NewRequestWithContext(ctx, tc.method, path, strings.NewReader(tc.body)))
			if ctx.Err() == nil || r.newest() != tc.log {
				t.Errorf("log: %s", r.newest())
			}
			if c, _ := r.store.Change(t.Context(), "city", made); (c.State == portal.Published) != (tc.name == "publish") {
				t.Errorf("the draft is %s", c.State)
			}
		})
	}
}

// What the staff log and the person get to know when a gateway does not simply say yes.
func TestAnswersToAChange(t *testing.T) {
	const maybe = " (no clear answer from the gateway, it may have happened)"
	huge := strings.Repeat("x", 100<<10)
	for name, tc := range map[string]struct {
		answer http.HandlerFunc
		status int
		code   string
		logged string // after the text of the action, or "no"
	}{
		"done":               {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }, 204, "", ""},
		"refused a value":    {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(400) }, 400, "invalid_request", "no"},
		"refused the key":    {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) }, 502, "gateway_key_refused", "no"},
		"unknown":            {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) }, 404, "not_available", "no"},
		"a proxy in between": {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(429) }, 502, "gateway_error", "no"},
		"redirect":           {func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/", http.StatusFound) }, 502, "unclear", maybe},
		"failed":             {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }, 502, "unclear", maybe},
		"its store failed":   {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }, 502, "unclear", maybe},
		"too large":          {func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, huge) }, 502, "unclear", maybe},
		"hung up":            {func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, 502, "unclear", maybe},
	} {
		t.Run(name, func(t *testing.T) {
			r, admin := gatewayRig(t, tc.answer)
			was := r.newest()
			for _, call := range [][3]string{
				{"PUT /api/games/city/switches", `{"stop":true}`, "tool.stop every tool"},
				{"DELETE /api/games/city/agents/g1?player=al", ``, "agent.revoke player al agent g1"},
				{"POST /api/games/city/versions/3/activate", ``, "tools.rollback version 3"},
			} {
				method, path, _ := strings.Cut(call[0], " ")
				if got := r.do(admin, method, path, call[1], tc.status)["error"]; fmt.Sprint(got) != tc.code && tc.code != "" {
					t.Errorf("%s: %v", path, got)
				}
				want := call[2] + tc.logged
				if tc.logged == "no" {
					want = was
				}
				if got := r.newest(); got != want {
					t.Errorf("%s: log %q, want %q", path, got, want)
				}
			}
		})
	}
	t.Run("not reached", func(t *testing.T) {
		r := newRig(t)
		admin, _ := r.signIn("ada", setupCode)
		r.do(admin, "POST", "/api/games", game("city", "http://127.0.0.1:1"), 201)
		was := r.newest()
		if e := r.do(admin, "PUT", "/api/games/city/switches", `{"stop":true}`, 502)["error"]; e != "gateway_unreachable" || r.newest() != was {
			t.Errorf("%v, log %q", e, r.newest())
		}
	})
	t.Run("publishing with an answer that cannot be read", func(t *testing.T) {
		r, admin := gatewayRig(t, func(w http.ResponseWriter, q *http.Request) {
			switch q.Method {
			case http.MethodPost:
				_, _ = w.Write([]byte(`{"tools":1,"sha256":"new","manifest":{"version":1}}`))
			case http.MethodGet:
				_, _ = w.Write([]byte(`{"version":{"id":1,"sha256":"old"}}`))
			default:
				w.WriteHeader(201)
			}
		})
		id := r.do(admin, "POST", "/api/games/city/changes", draft("{}", 1, 0), 201)["id"].(string)
		if e := r.do(admin, "POST", "/api/games/city/changes/"+id+"/publish", `{"rev":1}`, 502)["error"]; e != "unclear" || r.newest() != "tools.publish New text, by ada@example.com"+maybe {
			t.Errorf("%v, log %q", e, r.newest())
		}
	})
}

// leaving answers with the context's error after a change, as a database does when the connection is
// given up while it commits.
type leaving struct {
	portal.Store
	r *rig
}

func (l leaving) lost(ctx context.Context, done error) error {
	if l.r.leave != nil {
		l.r.leave()
	}
	return cmp.Or(done, ctx.Err())
}

func (l leaving) CreateGame(ctx context.Context, g portal.Game) error {
	return l.lost(ctx, l.Store.CreateGame(ctx, g))
}

func (l leaving) UpdateGame(ctx context.Context, g portal.Game) error {
	return l.lost(ctx, l.Store.UpdateGame(ctx, g))
}

func (l leaving) DeleteGame(ctx context.Context, id string) error {
	return l.lost(ctx, l.Store.DeleteGame(ctx, id))
}

func (l leaving) UpdateStaff(ctx context.Context, by, id string, a portal.Access, disabled bool) error {
	return l.lost(ctx, l.Store.UpdateStaff(ctx, by, id, a, disabled))
}

func (l leaving) CreateInvite(ctx context.Context, i portal.Invite) error {
	return l.lost(ctx, l.Store.CreateInvite(ctx, i))
}

func (l leaving) CreateReset(ctx context.Context, staffID, maker, hash string, expires time.Time) error {
	return l.lost(ctx, l.Store.CreateReset(ctx, staffID, maker, hash, expires))
}

func (l leaving) CreateRole(ctx context.Context, o portal.Role) error {
	return l.lost(ctx, l.Store.CreateRole(ctx, o))
}

func (l leaving) UpdateRole(ctx context.Context, o portal.Role) error {
	return l.lost(ctx, l.Store.UpdateRole(ctx, o))
}

func (l leaving) DeleteRole(ctx context.Context, id string) error {
	return l.lost(ctx, l.Store.DeleteRole(ctx, id))
}

func (l leaving) CreateChange(ctx context.Context, c portal.Change) error {
	return l.lost(ctx, l.Store.CreateChange(ctx, c))
}

func (l leaving) UpdateChange(ctx context.Context, c portal.Change) error {
	return l.lost(ctx, l.Store.UpdateChange(ctx, c))
}

func (l leaving) Redeem(ctx context.Context, hash string, who portal.Identity, c *portal.Credential, now time.Time) (portal.Staff, error) {
	p, err := l.Store.Redeem(ctx, hash, who, c, now)
	return p, l.lost(ctx, err)
}

// Whoever closes the browser at the right moment must not get a change past the staff log.
func TestNothingIsStoredWithoutALogEntry(t *testing.T) {
	r, admin, _, _, _ := toolRig(t)
	lee := r.idOf(r.join(admin, "lee", `{"city":"viewer"}`))
	leaves := func(method, path, body, log string) {
		t.Helper()
		ctx, leave := context.WithCancel(t.Context())
		r.leave = leave
		if code, answer := r.serve(admin, httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))); code > 299 {
			t.Errorf("%s %s: %d %s", method, path, code, answer)
		}
		if r.leave = nil; ctx.Err() == nil || !strings.HasPrefix(r.newest(), log) {
			t.Errorf("%s %s: the log has %s", method, path, r.newest())
		}
	}
	leaves("POST", "/api/games", game("arena", "https://arena.example"), "game.create ")
	leaves("PUT", "/api/games/arena", game("arena", "https://arena2.example"), "game.update ")
	leaves("DELETE", "/api/games/arena", "", "game.delete ")
	leaves("PUT", "/api/staff/"+lee, `{"access":{"*":"admin"}}`, "staff.update lee@example.com")
	leaves("POST", "/api/invites", `{"access":{"*":"admin"}}`, "staff.invite ")
	leaves("POST", "/api/roles", `{"name":"Mine","permissions":["tool.stop"]}`, "role.create Mine")
	own, _ := r.store.Roles(t.Context())
	leaves("PUT", "/api/roles/"+own[0].ID, `{"name":"Ours","permissions":[]}`, "role.update Ours")
	leaves("DELETE", "/api/roles/"+own[0].ID, "", "role.delete ")
	leaves("POST", "/api/games/city/changes", draft(manifestWith("two"), 1, 0), "draft.create New text")
	made, _ := r.store.ListChanges(t.Context(), "city", 1)
	leaves("PUT", "/api/games/city/changes/"+made[0].ID, draft(manifestWith("three"), 1, 1), "draft.update New text")
	leaves("DELETE", "/api/games/city/changes/"+made[0].ID, "", "draft.discard New text")

	r.do(nil, "POST", "/api/signin", `{"invite":"`+r.invite(admin, `{"city":"viewer"}`)+`"}`, 200)
	ctx, leave := context.WithCancel(t.Context())
	r.leave = leave
	r.h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "GET", portal.CallbackPath+"?as=kim", nil))
	r.leave = nil
	if all, _ := r.store.Log(t.Context(), 0, 2); all[1].Action != "staff.join" || all[1].Login != "kim@example.com" {
		t.Errorf("joined with %v", all)
	}
}
