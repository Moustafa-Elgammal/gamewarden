package groups_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/groups"
	"github.com/Moustafa-Elgammal/gamewarden/internal/studiosig"
	"github.com/Moustafa-Elgammal/gamewarden/pkg/agentsig"
)

var key = []byte("studio-secret")

type api struct {
	h     http.Handler
	store groups.Store
	log   *audit.Memory
	n     int
}

func newAPI(s groups.Store) *api {
	a := &api{store: s, log: &audit.Memory{}}
	a.h = groups.Handler(groups.Config{Tenant: "t", Verifier: studiosig.New(studiosig.Config{KeyID: "k", Secret: key}), Store: s,
		Known: func(g string) bool { return g == "new" || g == "subscriber" }, Audit: a.log})
	return a
}

func (a *api) signed(target, body string) *http.Request {
	a.n++
	r := httptest.NewRequest("PUT", target, strings.NewReader(body))
	agentsig.Sign(r, "k", key, "shop", fmt.Sprint("i", a.n), []byte(body), time.Now())
	return r
}

func (a *api) send(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	a.h.ServeHTTP(w, r)
	return w
}

func (a *api) group(t *testing.T, player string) string {
	t.Helper()
	m, err := a.store.Get(ctx, "t", player)
	if err != nil {
		t.Fatal(err)
	}
	return m.Group
}

func players(n, length int) string {
	ids := make([]string, n)
	for i := range ids {
		ids[i] = fmt.Sprintf("%0*d", length, i)
	}
	b, _ := json.Marshal(ids)
	return string(b)
}

func TestPut(t *testing.T) {
	soon := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	tests := []struct {
		name, body string
		status     int
		answer     string
		want       string // group of p1 afterwards. It starts as "new"
	}{
		{"change", `{"players":["p1"],"group":"subscriber"}`, 200, `{"group":"subscriber","players":1}`, "subscriber"},
		{"until", `{"players":["p1"],"group":"subscriber","until":"` + soon.In(time.FixedZone("x", 7200)).Format(time.RFC3339) + `"}`, 200,
			`{"group":"subscriber","players":1,"until":"` + soon.Format(time.RFC3339) + `"}`, "subscriber"},
		{"until null", `{"players":["p1"],"group":"subscriber","until":null}`, 200, `{"group":"subscriber","players":1}`, "subscriber"},
		{"take out", `{"players":["p1","p1","p 2"],"group":""}`, 200, `{"group":"","players":2}`, ""},
		{"a thousand", `{"players":` + players(1000, 36) + `,"group":"subscriber"}`, 200, `"players":1000`, "new"},

		{"unknown group", `{"players":["p1"],"group":"vip"}`, 422, `"error":"unknown_group"`, "new"},
		{"group left out", `{"players":["p1"]}`, 400, "group is required", "new"},
		{"group null", `{"players":["p1"],"group":null}`, 400, "group is required", "new"},
		{"no players", `{"players":[],"group":"new"}`, 400, "1 to 1000", "new"},
		{"1001 players", `{"players":` + players(1001, 5) + `,"group":"subscriber"}`, 400, "1 to 1000", "new"},
		{"one bad player", `{"players":["p1",""],"group":"subscriber"}`, 400, "players[1]", "new"},
		{"a line break", `{"players":["p1","a\nb"],"group":"subscriber"}`, 400, "players[1]", "new"},
		{"not ASCII", `{"players":["p1","ü"],"group":"subscriber"}`, 400, "players[1]", "new"},
		{"129 characters", `{"players":["p1","` + strings.Repeat("x", 129) + `"],"group":"subscriber"}`, 400, "players[1]", "new"},
		{"until has passed", `{"players":["p1"],"group":"subscriber","until":"2020-01-01T00:00:00Z"}`, 400, "must be in the future", "new"},
		{"until without a zone", `{"players":["p1"],"group":"subscriber","until":"2099-01-01T00:00:00"}`, 400, "body must be", "new"},
		{"until in the year 10000", `{"players":["p1"],"group":"subscriber","until":"9999-12-31T23:59:59-10:00"}`, 400, "too far", "new"},
		{"until for no group", `{"players":["p1"],"group":"","until":"2099-01-01T00:00:00Z"}`, 400, "until needs a group", "new"},
		{"unknown field", `{"players":["p1"],"group":"subscriber","tenant":"x"}`, 400, "body must be", "new"},
		{"two bodies", `{"players":["p1"],"group":"subscriber"}{}`, 400, "unexpected data", "new"},
		{"a stray bracket", `{"players":["p1"],"group":"subscriber"}]`, 400, "unexpected data", "new"},
		{"no body", ``, 400, "body must be", "new"},
		{"more than 64 KiB", `{"players":` + players(1000, 100) + `,"group":"subscriber"}`, 413, "too_large", "new"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newAPI(groups.NewMemory(nil))
			_ = a.store.Set(ctx, "t", "new", time.Time{}, []string{"p1"})
			w := a.send(a.signed(groups.Path, tt.body))
			if w.Code != tt.status || !strings.Contains(w.Body.String(), tt.answer) {
				t.Fatalf("%d %s, want %d %s", w.Code, w.Body, tt.status, tt.answer)
			}
			if got := a.group(t, "p1"); got != tt.want {
				t.Errorf("group = %q, want %q", got, tt.want)
			}
			if n := len(a.log.Events()); (n == 1) != (tt.status == 200) {
				t.Errorf("%d audit events", n)
			}
		})
	}
}

func TestEachChangeIsOneEventWithoutPlayers(t *testing.T) {
	a := newAPI(groups.NewMemory(nil))
	a.send(a.signed(groups.Path, `{"players":["secret-player","p2"],"group":"subscriber"}`))
	a.send(a.signed(groups.Path, `{"players":["secret-player"],"group":""}`))
	ev := a.log.Events()
	if len(ev) != 2 || ev[0].Tool != "studio.group.set.subscriber" || ev[1].Tool != "studio.group.clear" {
		t.Fatalf("%+v", ev)
	}
	for _, e := range ev {
		if e.Player != "shop" || e.Tenant != "t" || e.Tier != audit.AdminTier || e.Outcome != "ok" || len(e.ArgsSHA) != 64 {
			t.Errorf("%+v", e)
		}
		if b, _ := json.Marshal(e); strings.Contains(string(b), "secret-player") {
			t.Errorf("a player is in the event: %s", b)
		}
	}
}

// The signature covers the method, the path with the query, the signed name and the body, and is good once.
func TestPutNeedsTheSignature(t *testing.T) {
	const body = `{"players":["p1"],"group":"subscriber"}`
	tests := map[string]func(a *api) *http.Request{
		"unsigned": func(*api) *http.Request { return httptest.NewRequest("PUT", groups.Path, strings.NewReader(body)) },
		"another body": func(a *api) *http.Request {
			r := a.signed(groups.Path, body)
			r.Body = http.NoBody
			return r
		},
		"another query": func(a *api) *http.Request {
			r := a.signed(groups.Path+"?a=1", body)
			r.URL.RawQuery = "a=2"
			return r
		},
		"another name": func(a *api) *http.Request {
			r := a.signed(groups.Path, body)
			r.Header.Set(agentsig.HeaderPlayer, "somebody")
			return r
		},
		"another key": func(*api) *http.Request {
			r := httptest.NewRequest("PUT", groups.Path, strings.NewReader(body))
			agentsig.Sign(r, "admin-1", []byte("admin"), "shop", "i", []byte(body), time.Now())
			return r
		},
		"sent twice": func(a *api) *http.Request {
			r := a.signed(groups.Path, `{"players":["other"],"group":"new"}`)
			again := r.Clone(ctx)
			again.Body = httptest.NewRequest("PUT", "/", strings.NewReader(`{"players":["other"],"group":"new"}`)).Body
			a.send(r)
			return again
		},
	}
	for name, mk := range tests {
		t.Run(name, func(t *testing.T) {
			a := newAPI(groups.NewMemory(nil))
			if w := a.send(mk(a)); w.Code != 401 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if g := a.group(t, "p1"); g != "" {
				t.Fatalf("group = %q", g)
			}
		})
	}
}

func TestPutWithoutAStore(t *testing.T) {
	a := newAPI(groups.Unavailable{})
	if w := a.send(a.signed(groups.Path, `{"players":["p1"],"group":"new"}`)); w.Code != 503 || len(a.log.Events()) != 0 {
		t.Fatalf("%d %s, %d events", w.Code, w.Body, len(a.log.Events()))
	}
	if _, err := groups.NewCache(groups.Unavailable{}, 1, nil).Group(ctx, "t", "p1"); !errors.Is(err, groups.ErrUnavailable) {
		t.Fatal(err)
	}
}
