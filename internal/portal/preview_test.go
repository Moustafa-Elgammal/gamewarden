package portal_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/adminapi"
	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifeststore"
	"github.com/Moustafa-Elgammal/gamewarden/internal/studiosig"
)

func toolWith(name, caps string) string {
	return `{"name":"` + name + `","description":"d","tier":"safe","caps":{` + caps + `},"http":{"method":"POST","url":"/s"},"params":{"n":{"type":"integer","min":0},"m":{"type":"integer","min":0}}}`
}

func manifestOf(tools ...string) string {
	return `{"version":1,"groups":["fresh"],"tools":[` + strings.Join(tools, ",") + `]}`
}

// previewRig is a game whose gateway has the real manifest handler and preview answering the previews.
func previewRig(t *testing.T, live string, preview http.HandlerFunc) (*rig, *http.Cookie) {
	t.Helper()
	v := studiosig.New(studiosig.Config{KeyID: "admin-1", Secret: []byte("key-of-city"), MaxBody: manifeststore.MaxUpload})
	m := manifeststore.NewManager(manifeststore.NewMemory(nil), "city", &served{})
	if _, _, err := m.Bootstrap(t.Context(), "file", []byte(live), manifeststore.JSON); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/v1/studio/manifest", manifeststore.Handler(m, v, nil))
	mux.Handle("/v1/studio/manifest/", manifeststore.Handler(m, v, nil))
	if preview != nil {
		mux.HandleFunc("/v1/studio/admin/", preview)
	}
	gw := httptest.NewServer(mux)
	t.Cleanup(gw.Close)
	r := newRig(t)
	admin, _ := r.signIn("ada", setupCode)
	r.do(admin, "POST", "/api/games", game("city", gw.URL), 201)
	return r, admin
}

func (r *rig) draftOf(c *http.Cookie, doc string) string {
	r.t.Helper()
	return "/api/games/city/changes/" + r.do(c, "POST", "/api/games/city/changes", draft(doc, 1, 0), 201)["id"].(string)
}

// The whole way, with the gateway's real endpoint.
func TestPreviewOfADraft(t *testing.T) {
	events := &audit.Ring{}
	v := studiosig.New(studiosig.Config{KeyID: "admin-1", Secret: []byte("key-of-city")})
	gw := adminapi.Handler(adminapi.Config{Tenant: "city", Verifier: v, Activity: events})
	r, admin := previewRig(t, manifestOf(toolWith("sell", `"per_day_calls":5`), toolWith("build", "")), gw.ServeHTTP)
	for i := range 3 {
		events.Record(t.Context(), audit.Event{Tenant: "city", Player: "p", Tool: "sell", Tier: "safe", Outcome: "ok", Time: time.Now().Add(-time.Duration(i) * time.Millisecond)})
	}
	at := r.draftOf(admin, manifestOf(toolWith("sell", `"cooldown_seconds":3600`), toolWith("build", "")))
	viewer := r.join(admin, "vic", `{"city":"viewer"}`)
	got := r.do(viewer, "GET", at+"/preview?days=7", "", 200)
	tools, _ := json.Marshal(got["tools"])
	if want := `[{"calls":3,"name":"sell","players":1,"players_refused":1,"refused_before":0,"refused_cooldown":2,"refused_day":0}]`; string(tools) != want {
		t.Errorf("tools %s", tools)
	}
	if got["complete"] != true || got["players_refused"] != 1.0 || got["rev"] != 1.0 || got["live"] != 1.0 || len(got["not_covered"].([]any)) != 0 {
		t.Errorf("%v", got)
	}
}

func TestWhatThePreviewAsks(t *testing.T) {
	var asked struct {
		Days  int
		Tools []map[string]any
	}
	calls := 0
	echo := func(w http.ResponseWriter, q *http.Request) {
		calls++
		body, _ := io.ReadAll(q.Body)
		asked.Tools = nil
		if q.Method+" "+q.URL.Path != "POST /v1/studio/admin/limits/preview" || json.Unmarshal(body, &asked) != nil {
			t.Errorf("%s %s %s", q.Method, q.URL.Path, body)
		}
		var tools []string
		for _, one := range asked.Tools {
			tools = append(tools, fmt.Sprintf(`{"name":%q}`, one["name"]))
		}
		_, _ = io.WriteString(w, `{"from":"2026-01-01T00:00:00Z","to":"2026-01-02T00:00:00Z","complete":true,"stopped":"","first_call":null,"tools":[`+strings.Join(tools, ",")+`]}`)
	}
	amount := func(max, param string) string { return `"per_day_amount":` + max + `,"amount_param":"` + param + `"` }
	variants := func(name, caps, more string) string {
		return strings.Replace(toolWith(name, caps), `"http":`, more+`,"http":`, 1)
	}
	withGroup := func(doc string) string {
		return strings.Replace(doc, `"version":1`, `"version":1,"groups":["fresh"]`, 1)
	}
	const byGroup, season = `"caps_by_group":{"fresh":{"per_day_calls":1}}`, `"seasons":[{"name":"s","from":"2027-01-10T00:00:00Z","to":"2027-01-20T00:00:00Z","caps":{"per_day_calls":9}}]`
	var many []string
	for i := range 22 {
		many = append(many, toolWith(fmt.Sprintf("many_%02d", 21-i), `"per_day_calls":1`))
	}
	for _, tc := range []struct {
		name, live, draft string
		want, not         string
	}{
		{"calls, cooldown, lost and unchanged", manifestOf(toolWith("a_calls", `"per_day_calls":5`), toolWith("b_cool", ""), toolWith("c_lost", `"per_day_calls":5,"cooldown_seconds":9`), toolWith("d_same", `"per_day_calls":5`), toolWith("e_gone", `"per_day_calls":5`)),
			manifestOf(toolWith("d_same", `"per_day_calls":5`), toolWith("c_lost", ""), toolWith("b_cool", `"cooldown_seconds":60`), toolWith("a_calls", `"per_day_calls":4`)),
			"a_calls 4 0, b_cool 0 60, c_lost 0 0", "[]"},
		{"a new tool", manifestOf(toolWith("a_old", "")), manifestOf(toolWith("a_old", ""), toolWith("b_new", `"per_day_calls":3`)), "b_new 3 0", "[]"},
		{"an amount and calls", manifestOf(toolWith("a_sell", amount("300", "n"))), manifestOf(toolWith("a_sell", `"per_day_calls":2,`+amount("200", "n"))), "a_sell 2 0", "[map[tool:a_sell why:amount]]"},
		{"another input for the amount", manifestOf(toolWith("a_sell", amount("300", "n"))), manifestOf(toolWith("a_sell", amount("300", "m"))), "", "[map[tool:a_sell why:amount]]"},
		{"limits for the game", manifestOf(toolWith("a_sell", `"per_day_calls":5`)), manifestOf(toolWith("a_sell", `"per_day_calls":5,"game_per_day_calls":900`)), "", "[map[tool:a_sell why:game]]"},
		{"limits for a group are new", manifestOf(toolWith("a_sell", `"per_day_calls":5`)), withGroup(manifestOf(variants("a_sell", `"per_day_calls":5`, byGroup))), "", "[map[tool:a_sell why:variants]]"},
		{"a season is gone", manifestOf(variants("a_sell", `"per_day_calls":5`, season)), manifestOf(toolWith("a_sell", `"per_day_calls":5`)), "", "[map[tool:a_sell why:variants]]"},
		{"judged without its groups", withGroup(manifestOf(variants("a_sell", `"per_day_calls":5`, byGroup))), withGroup(manifestOf(variants("a_sell", `"per_day_calls":4`, byGroup))), "a_sell 4 0", "[map[tool:a_sell why:variants]]"},
		{"the same groups and seasons", withGroup(manifestOf(variants("a_sell", `"per_day_calls":5`, byGroup+","+season))), withGroup(manifestOf(variants("a_sell", `"per_day_calls":5`, byGroup+","+season))), "", "[]"},
		{"nothing about limits", manifestOf(toolWith("a_sell", "")), manifestOf(toolWith("a_sell", ""), toolWith("b_free", "")), "", "[]"},
		{"larger than a gateway takes", manifestOf(toolWith("a_sell", "")), manifestOf(toolWith("a_sell", `"per_day_calls":4000000000`)), "a_sell 1e+09 0", "[]"},
		{"too many", manifestOf(toolWith("a_old", "")), manifestOf(append(many, toolWith("a_old", ""))...), "20 tools, many_00 to many_19", "[map[tool:many_20 why:too_many] map[tool:many_21 why:too_many]]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, asked.Tools = 0, nil
			r, admin := previewRig(t, tc.live, echo)
			got := r.do(admin, "GET", r.draftOf(admin, tc.draft)+"/preview?days=3", "", 200)
			var list []string
			for _, one := range asked.Tools {
				list = append(list, fmt.Sprint(one["name"], " ", one["per_day_calls"], " ", one["cooldown_seconds"]))
			}
			s := strings.Join(list, ", ")
			if n := len(list); n == 20 {
				s = fmt.Sprintf("20 tools, %s to %s", asked.Tools[0]["name"], asked.Tools[19]["name"])
			}
			if s != tc.want || fmt.Sprint(got["not_covered"]) != tc.not || len(got["tools"].([]any)) != len(list) {
				t.Errorf("asked for %q, answer %v", s, got)
			}
			if tc.want == "" && (calls != 0 || got["from"] != nil || got["complete"] != true) {
				t.Errorf("%d calls to the gateway, %v", calls, got)
			}
			if tc.want != "" && (calls != 1 || asked.Days != 3) {
				t.Errorf("%d calls, %d days", calls, asked.Days)
			}
		})
	}
}

func TestPreviewFailures(t *testing.T) {
	const good = `{"from":"2026-01-01T00:00:00Z","to":"2026-01-02T00:00:00Z","complete":true,"stopped":"","first_call":"2026-01-01T01:00:00Z","players_refused":1,
		"tools":[{"name":"sell","calls":9,"players":3,"refused_cooldown":1,"refused_day":2,"players_refused":1,"refused_before":4}]}`
	status, answer := 200, good
	r, admin := previewRig(t, manifestOf(toolWith("sell", "")), func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	})
	at := r.draftOf(admin, manifestOf(toolWith("sell", `"per_day_calls":2`)))
	asked := 0
	ask := func(want int) any { // each time as somebody else, because one person may ask 20 times
		t.Helper()
		asked++
		viewer := r.join(admin, fmt.Sprint("vic", asked), `{"city":"viewer"}`)
		return r.do(viewer, "GET", at+"/preview?days=1", "", want)["error"]
	}
	ask(200)
	for from, to := range map[string]string{
		`"name":"sell"`: `"name":"build"`, `"calls":9`: `"calls":2`, `"players":3`: `"players":10`, `"refused_cooldown":1`: `"refused_cooldown":-1`,
		`"refused_day":2`: `"refused_day":9`, `"players_refused":1,"refused_before"`: `"players_refused":0,"refused_before"`,
		`"players_refused":1,` + "\n": `"players_refused":2,` + "\n", `"complete":true`: `"complete":false`, `"stopped":""`: `"stopped":"time"`,
		`"from":"2026-01-01T00:00:00Z",`: ``, `"to":"2026-01-02`: `"to":"2025-01-02`, `"refused_before":4`: `"refused_before":"4"`,
		`"first_call":"2026-01-01T01:00:00Z"`: `"first_call":null`, `"tools":[`: `"tools":[{},`, `{"from"`: `<p>{"from"`,
	} {
		if answer = strings.Replace(good, from, to, 1); answer == good {
			t.Fatalf("%s is not in the answer", from)
		}
		if got := ask(502); got != "gateway_error" {
			t.Errorf("%s: %v", to, got)
		}
	}
	answer = `{"error":"x"}`
	for in, want := range map[int]struct {
		status int
		code   string
	}{404: {404, "not_available"}, 503: {502, "gateway_busy"}, 401: {502, "gateway_key_refused"}, 400: {400, "invalid_request"}} {
		status = in
		if got := ask(want.status); got != want.code {
			t.Errorf("%d became %v", in, got)
		}
	}
	// The gateway is too old, and the draft can still be published.
	status, answer = 404, "404 page not found\n"
	if got := ask(404); got != "not_available" {
		t.Errorf("an old gateway: %v", got)
	}
	if p := r.do(admin, "POST", at+"/publish", `{"rev":1}`, 200); p["version"] != 2.0 {
		t.Errorf("published %v", p)
	}
	if got := ask(409); got != "changed_meanwhile" {
		t.Errorf("a published draft: %v", got)
	}
}

func TestWhoMayPreview(t *testing.T) {
	r, admin := previewRig(t, manifestOf(toolWith("sell", "")), nil)
	at := r.draftOf(admin, manifestOf(toolWith("sell", "")))
	viewer := r.join(admin, "vic", `{"city":"viewer"}`)
	r.do(admin, "POST", "/api/games", game("arena", "https://arena.example"), 201)
	other := r.join(admin, "eve", `{"arena":"admin"}`)
	was := r.newest()
	r.do(nil, "GET", at+"/preview", "", 401)
	r.do(other, "GET", at+"/preview", "", 404)
	r.do(other, "GET", strings.Replace(at, "city", "arena", 1)+"/preview", "", 404)
	r.do(viewer, "GET", at[:len(at)-3]+"nix/preview", "", 404)
	for _, days := range []string{"0", "8", "-1", "x", "1.5"} {
		r.do(viewer, "GET", at+"/preview?days="+days, "", 400)
	}
	for range 19 { // one was for the draft that does not exist
		r.do(viewer, "GET", at+"/preview", "", 200)
	}
	if e := r.do(viewer, "GET", at+"/preview", "", 429)["error"]; e != "slow_down" {
		t.Error(e)
	}
	r.do(admin, "GET", at+"/preview", "", 200) // counted for each person
	r.do(viewer, "GET", at, "", 200)
	if r.newest() != was {
		t.Errorf("in the staff log: %s", r.newest())
	}
}
