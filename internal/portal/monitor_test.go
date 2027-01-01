package portal_test

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/activity"
	"github.com/Moustafa-Elgammal/gamewarden/internal/adminapi"
	"github.com/Moustafa-Elgammal/gamewarden/internal/portal"
	"github.com/Moustafa-Elgammal/gamewarden/pkg/agentsig"
)

// gatewayRig is a gateway that checks the signature and answers with answer.
func gatewayRig(t *testing.T, answer http.HandlerFunc) (*rig, *http.Cookie) {
	t.Helper()
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		at, _ := strconv.ParseInt(r.Header.Get(agentsig.HeaderTimestamp), 10, 64) // some tests let hours pass
		if _, err := agentsig.Verify(r, body, func(string) []byte { return []byte("key-of-city") }, time.Unix(at, 0), 0); err != nil {
			t.Errorf("%s: %v", r.URL, err)
		}
		answer(w, r)
	}))
	t.Cleanup(gw.Close)
	r := newRig(t)
	admin, _ := r.signIn("ada", setupCode)
	r.do(admin, "POST", "/api/games", game("city", gw.URL), 201)
	return r, admin
}

func TestReadsAreAFixedList(t *testing.T) {
	var got string
	r, admin := gatewayRig(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.RequestURI()
		_, _ = w.Write([]byte(`{"ok":1}`))
	})
	lead := r.join(admin, "lee", `{"city":"team_lead"}`)
	for path, want := range map[string]string{
		"tools?hours=3":                        "/v1/studio/manifest",
		"switches":                             "/v1/studio/switches",
		"usage?hours=3":                        adminapiPath(t, "usage") + "?hours=3",
		"activity?tool=a%26b&player=x&actor=y": activity.AdminPath + "?player=x&tool=a%26b",
		"players?minutes=60":                   adminapiPath(t, "players") + "?minutes=60",
		"clients":                              adminapiPath(t, "clients"),
		"agents?cursor=1_a":                    adminapiPath(t, "grants") + "?cursor=1_a",
	} {
		r.do(lead, "GET", "/api/games/city/read/"+path, "", 200)
		if got != want {
			t.Errorf("%s asked the gateway for %s, want %s", path, got, want)
		}
	}
	viewer := r.join(admin, "vic", `{"city":"viewer"}`)
	for path, want := range map[string]string{
		"economy?days=90&player=x&tool=y": "/v1/studio/admin/economy?days=90",
		"economy":                         "/v1/studio/admin/economy",
		"group?player=al%20ice&group=vip&until=never": "/v1/studio/admin/player-groups?player=al+ice",
	} {
		r.do(viewer, "GET", "/api/games/city/read/"+path, "", 200)
		if got != want {
			t.Errorf("%s asked the gateway for %s, want %s", path, got, want)
		}
	}
	// A gateway says who is in a group only to staff who may see the game, and nobody changes it here.
	got = ""
	r.do(admin, "POST", "/api/games", game("arena", "https://arena.example"), 201)
	other := r.join(admin, "eve", `{"arena":"admin"}`)
	for _, view := range []string{"economy", "group?player=mia"} {
		r.do(other, "GET", "/api/games/city/read/"+view, "", 404)
		r.do(nil, "GET", "/api/games/city/read/"+view, "", 401)
		r.do(admin, "PUT", "/api/games/city/read/"+view, `{}`, 404)
	}
	if got != "" {
		t.Errorf("a refused read reached the gateway: %s", got)
	}
	r.do(lead, "GET", "/api/games/city/read/grants", "", 404)
	r.do(lead, "GET", "/api/games/arena/read/tools", "", 404)
}

// adminapiPath finds a list route the gateway really serves.
func adminapiPath(t *testing.T, last string) string {
	t.Helper()
	for _, route := range adminapi.Routes {
		if path, ok := strings.CutPrefix(route, "GET "); ok && strings.HasSuffix(path, "/"+last) {
			return path
		}
	}
	t.Fatalf("the gateway has no route for %s", last)
	return ""
}

func TestGatewayFailuresAreNotSessionFailures(t *testing.T) {
	status := 0
	r, admin := gatewayRig(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
	for in, want := range map[int]struct {
		status int
		code   string
	}{
		200: {502, "gateway_error"}, // an empty body is not JSON
		302: {502, "gateway_error"}, 400: {400, "invalid_request"}, 401: {502, "gateway_key_refused"},
		404: {404, "not_available"}, 500: {502, "gateway_error"}, 503: {502, "gateway_busy"},
	} {
		status = in
		if got := r.do(admin, "GET", "/api/games/city/read/tools", "", want.status)["error"]; got != want.code {
			t.Errorf("%d became %v, want %s", in, got, want.code)
		}
	}
}

func TestRevokeAgent(t *testing.T) {
	var got string
	r, admin := gatewayRig(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.Method + " " + r.URL.RequestURI()
		w.WriteHeader(http.StatusNoContent)
	})
	lead := r.join(admin, "lee", `{"city":"team_lead"}`)
	r.do(lead, "DELETE", "/api/games/city/agents/g1?player=al%20ice", "", 403)
	r.do(admin, "DELETE", "/api/games/city/agents/g1", "", 400)
	if got != "" {
		t.Fatalf("a refused revoke reached the gateway: %s", got)
	}
	r.do(admin, "DELETE", "/api/games/city/agents/g1?player=al%20ice", "", 204)
	if got != "DELETE /v1/studio/admin/grants/g1?player=al+ice" {
		t.Error(got)
	}
	if e := r.do(admin, "GET", "/api/log", "", 200)["entries"].([]any)[0].(map[string]any); e["action"] != "agent.revoke" || e["detail"] != "player al ice agent g1" {
		t.Errorf("log: %v", e)
	}
}

func TestExport(t *testing.T) {
	pages, broken := 0, false
	r, admin := gatewayRig(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("tool") != "sell" || q.Get("limit") != "200" {
			t.Errorf("query %s", r.URL.RawQuery)
		}
		pages++
		if broken && pages == 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		row := `{"id":1,"time":"2026-01-02T12:00:00Z","player":"=cmd()","tool":"sell","tier":"medium","outcome":"ok","args_sha256":"ab"}`
		_, _ = fmt.Fprintf(w, `{"events":[%s],"next_before":%d}`, strings.TrimSuffix(strings.Repeat(row+",", 200), ","), 100000-pages)
	})
	get := func() *httptest.ResponseRecorder {
		pages = 0
		req := httptest.NewRequest("GET", "/api/games/city/activity.csv?tool=sell&before=5", nil)
		req.AddCookie(admin)
		w := httptest.NewRecorder()
		r.h.ServeHTTP(w, req)
		return w
	}
	w := get()
	rows, err := csv.NewReader(w.Body).ReadAll()
	if err != nil || w.Code != 200 || len(rows) != portal.MaxExport+1 {
		t.Fatalf("%d, %d rows, %v", w.Code, len(rows), err)
	}
	if rows[1][1] != "'=cmd()" || rows[0][0] != "time" {
		t.Errorf("rows %v %v", rows[0], rows[1])
	}
	if d := w.Header().Get("Content-Disposition"); !strings.Contains(d, "city-activity.csv") {
		t.Error(d)
	}
	broken = true
	if w := get(); w.Code != 502 || strings.Contains(w.Body.String(), "time,player") {
		t.Errorf("a failure halfway: %d", w.Code)
	}
}

// One person cannot use up a gateway's memory of used requests, and with it everybody's stop button.
func TestTooManyCalls(t *testing.T) {
	r, admin := gatewayRig(t, func(w http.ResponseWriter, q *http.Request) {
		if q.Method != http.MethodGet {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})
	eve := r.join(admin, "eve", `{"city":"team_lead"}`)
	read := func(c *http.Cookie, want int) map[string]any {
		t.Helper()
		return r.do(c, "GET", "/api/games/city/read/switches", "", want)
	}
	for range 600 {
		read(eve, 200)
	}
	if e := read(eve, 429)["error"]; e != "slow_down" {
		t.Error(e)
	}
	r.do(eve, "GET", "/api/games/city/status", "", 429)
	r.do(eve, "GET", "/api/games/city/activity.csv", "", 429)
	stop := func(want int) { t.Helper(); r.do(eve, "PUT", "/api/games/city/switches", `{"stop":true}`, want) }
	for range 120 { // changes are counted apart
		stop(204)
	}
	stop(429)
	read(admin, 200)
	r.do(admin, "PUT", "/api/games/city/switches", `{"stop":true}`, 204)
	r.now = r.now.Add(time.Minute)
	read(eve, 200)
	stop(204)
}

// While hostile gateways hold every place for large documents, whatever does not need one goes on.
func TestStoppingNeedsNoPlace(t *testing.T) {
	var reading atomic.Int64
	goOn := make(chan struct{})
	r, admin := gatewayRig(t, func(w http.ResponseWriter, q *http.Request) {
		switch {
		case q.Method != http.MethodGet:
			w.WriteHeader(204)
		case q.URL.Path == "/v1/studio/manifest/versions":
			_, _ = w.Write(bytes.Repeat([]byte(" "), 200<<10))
			w.(http.Flusher).Flush()
			reading.Add(1)
			<-goOn
			_, _ = w.Write([]byte(`{}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	})
	var wg sync.WaitGroup
	for _, name := range []string{"a", "b"} {
		c := r.join(admin, name, `{"city":"viewer"}`)
		for range 2 {
			wg.Go(func() {
				if code, body := r.serve(c, httptest.NewRequest("GET", "/api/games/city/read/versions", nil)); code != 200 {
					t.Errorf("%d %.100s", code, body)
				}
			})
		}
	}
	for reading.Load() < 4 {
		time.Sleep(time.Millisecond)
	}
	start := time.Now()
	r.do(admin, "PUT", "/api/games/city/switches", `{"stop":true}`, 204)
	r.do(admin, "POST", "/api/games/city/versions/1/activate", "", 204)
	r.do(admin, "DELETE", "/api/games/city/agents/g?player=p", "", 204)
	r.do(admin, "GET", "/api/games/city/read/switches", "", 200)
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("took %s", took)
	}
	close(goOn)
	wg.Wait()
}

func TestExportRefusesWhatItDidNotAskFor(t *testing.T) {
	for name, page := range map[string]string{
		"more events than asked for": `{"events":[` + strings.TrimSuffix(strings.Repeat(`{},`, 201), ",") + `],"next_before":0}`,
		"not a list":                 `{"events":{"a":1},"next_before":0}`,
		"an endless file":            `{"events":[{"player":"` + strings.Repeat("x", 1<<20) + `"}],"next_before":7}`,
	} {
		r, admin := gatewayRig(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(page)) })
		if e := r.do(admin, "GET", "/api/games/city/activity.csv", "", 502)["error"]; e != "gateway_error" {
			t.Errorf("%s: %v", name, e)
		}
	}
}
