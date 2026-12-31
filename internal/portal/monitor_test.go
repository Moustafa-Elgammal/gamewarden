package portal_test

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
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
		if _, err := agentsig.Verify(r, nil, func(string) []byte { return []byte("key-of-city") }, time.Now(), 0); err != nil {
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
