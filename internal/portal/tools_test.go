package portal_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifeststore"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
	"github.com/Moustafa-Elgammal/gamewarden/internal/studiosig"
	"github.com/Moustafa-Elgammal/gamewarden/internal/switchapi"
)

type served struct{ m *manifest.Manifest }

func (s *served) SetManifest(m *manifest.Manifest) { s.m = m }

func manifestWith(description string) string {
	return `{"version":1,"tools":[{"name":"get_state","description":"` + description + `","tier":"read","http":{"method":"GET","url":"/s"}}]}`
}

// toolRig is a portal with the gateway's real manifest and switch handlers behind it. Version 1 is
// live. before runs ahead of each gateway call.
func toolRig(t *testing.T) (r *rig, admin *http.Cookie, now *served, sb *policy.Memory, before *func(*http.Request) bool) {
	t.Helper()
	v := studiosig.New(studiosig.Config{KeyID: "admin-1", Secret: []byte("key-of-city"), MaxBody: manifeststore.MaxUpload})
	now, sb, before = &served{}, policy.NewMemory(policy.Limits{}, nil), new(func(*http.Request) bool)
	m := manifeststore.NewManager(manifeststore.NewMemory(nil), "city", now)
	if _, _, err := m.Bootstrap(t.Context(), "file", []byte(manifestWith("one")), manifeststore.JSON); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/v1/studio/manifest", manifeststore.Handler(m, v, nil))
	mux.Handle("/v1/studio/manifest/", manifeststore.Handler(m, v, nil))
	mux.Handle("/v1/studio/switches", switchapi.Handler(sb, v, "city", nil))
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if *before != nil && !(*before)(q) {
			mux.ServeHTTP(httptest.NewRecorder(), q) // it happens, but the answer gets lost
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		mux.ServeHTTP(w, q)
	}))
	t.Cleanup(gw.Close)
	r = newRig(t)
	admin, _ = r.signIn("ada", setupCode)
	r.do(admin, "POST", "/api/games", game("city", gw.URL), 201)
	return r, admin, now, sb, before
}

func draft(doc string, base, rev int) string {
	b, _ := json.Marshal(map[string]any{"title": "New text", "document": doc, "base": base, "rev": rev})
	return string(b)
}

func TestAToolIsChangedAndRolledBack(t *testing.T) {
	r, admin, now, _, _ := toolRig(t)
	lead := r.join(admin, "lee", `{"city":"team_lead"}`)
	viewer := r.join(admin, "vic", `{"city":"viewer"}`)
	r.do(viewer, "POST", "/api/games/city/changes", draft(manifestWith("two"), 1, 0), 403)
	c := r.do(lead, "POST", "/api/games/city/changes", draft(manifestWith("two"), 1, 0), 201)
	at := "/api/games/city/changes/" + c["id"].(string)
	if c["publish"] != "forbidden" || c["state"] != "draft" || c["tools"] != 1.0 {
		t.Fatalf("%v", c)
	}
	r.do(lead, "PUT", at, draft(manifestWith("three"), 1, 1), 200)
	if e := r.do(lead, "PUT", at, draft(manifestWith("four"), 1, 1), 409)["error"]; e != "changed_meanwhile" {
		t.Error(e)
	}
	r.do(lead, "POST", at+"/publish", `{"rev":2}`, 403)
	// The admin looked at revision 1, which is not what would go live.
	r.do(admin, "POST", at+"/publish", `{"rev":1}`, 409)
	if now.m.Tools[0].Description != "one" {
		t.Fatal("something was published")
	}
	if p := r.do(admin, "POST", at+"/publish", `{"rev":2}`, 200); p["version"] != 2.0 || p["state"] != "published" {
		t.Fatalf("%v", p)
	}
	if now.m.Tools[0].Description != "three" {
		t.Fatalf("live: %+v", now.m.Tools)
	}
	r.do(admin, "POST", at+"/publish", `{"rev":3}`, 409)
	r.do(lead, "PUT", at, draft(manifestWith("five"), 2, 3), 409)
	r.do(lead, "DELETE", at, "", 409)

	r.do(lead, "POST", "/api/games/city/versions/1/activate", "", 403)
	r.do(admin, "POST", "/api/games/city/versions/99/activate", "", 404)
	r.do(admin, "POST", "/api/games/city/versions/1/activate", "", 204)
	if now.m.Tools[0].Description != "one" {
		t.Fatalf("live after the rollback: %+v", now.m.Tools)
	}
	if v := r.do(viewer, "GET", "/api/games/city/versions/2", "", 200)["version"].(map[string]any); v["actor"] != "ada@example.com" {
		t.Errorf("version 2: %v", v)
	}
	r.do(viewer, "GET", "/api/games/city/versions/x%2F..", "", 404)
	if f := r.do(viewer, "GET", "/api/games/city/versions/2/file", "", 200); f["version"] != 1.0 || len(f["tools"].([]any)) != 1 {
		t.Errorf("file: %v", f)
	}
	if n := len(r.do(viewer, "GET", "/api/games/city/read/versions", "", 200)["versions"].([]any)); n != 2 {
		t.Errorf("%d versions", n)
	}
	var got []string
	for _, e := range r.do(admin, "GET", "/api/log", "", 200)["entries"].([]any) {
		if e := e.(map[string]any); e["game"] == "city" {
			got = append(got, e["action"].(string)+" "+e["detail"].(string))
		}
	}
	if s := strings.Join(got[:4], "; "); s != "tools.rollback version 1; tools.publish New text, version 2, by lee@example.com; draft.update New text; draft.create New text" {
		t.Errorf("log: %s", s)
	}
}

func TestPublishingNeverOverwritesAnotherChange(t *testing.T) {
	r, admin, now, _, _ := toolRig(t)
	a := r.do(admin, "POST", "/api/games/city/changes", draft(manifestWith("a"), 1, 0), 201)["id"].(string)
	b := r.do(admin, "POST", "/api/games/city/changes", draft(manifestWith("b"), 1, 0), 201)["id"].(string)
	r.do(admin, "POST", "/api/games/city/changes/"+a+"/publish", `{"rev":1}`, 200)
	if e := r.do(admin, "POST", "/api/games/city/changes/"+b+"/publish", `{"rev":1}`, 409); e["error"] != "live_changed" || e["live"] != 2.0 {
		t.Fatalf("%v", e)
	}
	if now.m.Tools[0].Description != "a" {
		t.Fatal("the first change was overwritten")
	}
	// Compared again with what is live now, it can go out.
	r.do(admin, "PUT", "/api/games/city/changes/"+b, draft(manifestWith("b"), 2, 1), 200)
	r.do(admin, "POST", "/api/games/city/changes/"+b+"/publish", `{"rev":2}`, 200)
}

func TestSecondPerson(t *testing.T) {
	r, admin, now, sb, _ := toolRig(t)
	r.do(admin, "PUT", "/api/games/city", `{"name":"City","url":"`+r.do(admin, "GET", "/api/games", "", 200)["games"].([]any)[0].(map[string]any)["url"].(string)+`","key_id":"admin-1","approval":true}`, 200)
	tess, tom := r.join(admin, "tess", `{"city":"tech_manager"}`), r.join(admin, "tom", `{"city":"tech_manager"}`)
	c := r.do(tess, "POST", "/api/games/city/changes", draft(manifestWith("two"), 1, 0), 201)
	at := "/api/games/city/changes/" + c["id"].(string)
	if c["publish"] != "second_person" {
		t.Errorf("%v", c["publish"])
	}
	if e := r.do(tess, "POST", at+"/publish", `{"rev":1}`, 403)["error"]; e != "second_person" {
		t.Error(e)
	}
	// Whoever edits becomes an author too, and the first author stays one.
	r.do(tom, "PUT", at, draft(manifestWith("three"), 1, 1), 200)
	r.do(tom, "POST", at+"/publish", `{"rev":2}`, 403)
	r.do(tess, "POST", at+"/publish", `{"rev":2}`, 403)
	if now.m.Tools[0].Description != "one" {
		t.Fatal("published without a second person")
	}
	r.do(admin, "POST", at+"/publish", `{"rev":2}`, 200)
	// Stopping and rolling back do not wait.
	r.do(tess, "PUT", "/api/games/city/switches", `{"stop":true}`, 204)
	if list, _ := sb.Switches(t.Context()); len(list) != 1 {
		t.Fatalf("%v", list)
	}
	r.do(tess, "POST", "/api/games/city/versions/1/activate", "", 204)
	// An edit of the game that does not mention approval keeps it.
	g := r.do(admin, "GET", "/api/games", "", 200)["games"].([]any)[0].(map[string]any)
	if out := r.do(admin, "PUT", "/api/games/city", `{"name":"City 2","url":"`+g["url"].(string)+`","key_id":"admin-1"}`, 200); out["approval"] != true {
		t.Error("approval was switched off by an unrelated edit")
	}
}

// The gateway published, but its answer never arrived. A second try finishes the draft and does
// not publish twice.
func TestPublishAgainAfterALostAnswer(t *testing.T) {
	r, admin, now, _, before := toolRig(t)
	at := "/api/games/city/changes/" + r.do(admin, "POST", "/api/games/city/changes", draft(manifestWith("two"), 1, 0), 201)["id"].(string)
	*before = func(q *http.Request) bool { return q.Method != http.MethodPut }
	if e := r.do(admin, "POST", at+"/publish", `{"rev":1}`, 502)["error"]; e != "unclear" {
		t.Error(e)
	}
	*before = nil
	if now.m.Tools[0].Description != "two" {
		t.Fatal("the test needs the gateway to have published")
	}
	if p := r.do(admin, "POST", at+"/publish", `{"rev":1}`, 200); p["version"] != 2.0 {
		t.Errorf("%v", p)
	}
	if n := len(r.do(admin, "GET", "/api/games/city/read/versions", "", 200)["versions"].([]any)); n != 2 {
		t.Errorf("%d versions, want 2", n)
	}
}

func TestStopAndStart(t *testing.T) {
	r, admin, _, sb, _ := toolRig(t)
	lead, viewer := r.join(admin, "lee", `{"city":"team_lead"}`), r.join(admin, "vic", `{"city":"viewer"}`)
	r.do(viewer, "PUT", "/api/games/city/switches", `{"tool":"get_state","stop":true}`, 403)
	for _, bad := range []string{`{}`, `{"tool":"get_state"}`, `{"tool":"Not A Tool","stop":true}`, `{"stop":true,"reason":"` + strings.Repeat("x", 201) + `"}`} {
		r.do(lead, "PUT", "/api/games/city/switches", bad, 400)
	}
	if list, _ := sb.Switches(t.Context()); len(list) != 0 {
		t.Fatalf("a refused request stopped something: %v", list)
	}
	r.do(lead, "PUT", "/api/games/city/switches", `{"tool":"get_state","player":"bob","reason":"cheating","stop":true}`, 204)
	list, _ := sb.Switches(t.Context())
	if len(list) != 1 || list[0].Tool != "get_state" || list[0].Player != "bob" {
		t.Fatalf("%v", list)
	}
	if e := r.do(admin, "GET", "/api/log", "", 200)["entries"].([]any)[0].(map[string]any); e["action"] != "tool.stop" || e["detail"] != "tool get_state for player bob: cheating" {
		t.Errorf("%v", e)
	}
	r.do(lead, "PUT", "/api/games/city/switches", `{"tool":"get_state","player":"bob","stop":false}`, 204)
	if list, _ := sb.Switches(t.Context()); len(list) != 0 {
		t.Fatalf("%v", list)
	}
}

func TestDraftInput(t *testing.T) {
	r, admin, now, _, _ := toolRig(t)
	post := func(body string, want int) map[string]any {
		t.Helper()
		return r.do(admin, "POST", "/api/games/city/changes", body, want)
	}
	e := post(draft(`{"version":1,"tools":[{"name":"x y","tier":"read"}]}`, 1, 0), 422)
	if d, _ := e["detail"].(string); e["error"] != "invalid_manifest" || !strings.Contains(d, "description is required") {
		t.Errorf("%v", e)
	}
	yaml, _ := json.Marshal(map[string]any{"title": "From a file", "format": "yaml", "base": 1,
		"document": "version: 1\ntools:\n  - name: get_state\n    description: from yaml\n    tier: read\n    http: {method: GET, url: /s}\n"})
	c := post(string(yaml), 201)
	r.do(admin, "POST", "/api/games/city/changes/"+c["id"].(string)+"/publish", `{"rev":1}`, 200)
	if now.m.Tools[0].Description != "from yaml" {
		t.Errorf("%+v", now.m.Tools)
	}
	for _, bad := range []string{
		`{"title":" ","document":"{}","base":1}`, `{"title":"a\nb","document":"{}","base":1}`, `{"title":"a","document":"{}"}`,
		`{"title":"a","document":"","base":1}`, `{"title":"a","document":"{}","base":1,"format":"xml"}`,
		draft(strings.Repeat(" ", 1<<20)+"x", 1, 0),
	} {
		post(bad, 400)
	}
	// A manifest close to the limit passes the portal's own limits.
	big := manifestWith(strings.Repeat("d", 900_000))
	post(draft(big, 2, 0), 201)
	r.now = r.now.Add(time.Second)
	id := post(draft(manifestWith("x"), 2, 0), 201)["id"].(string)
	r.do(admin, "DELETE", "/api/games/city/changes/"+id, "", 204)
	list := r.do(admin, "GET", "/api/games/city/changes", "", 200)["changes"].([]any)
	if first := list[0].(map[string]any); len(list) != 3 || first["state"] != "discarded" || first["manifest"] != nil {
		t.Errorf("%d changes, first %v", len(list), first)
	}
	r.do(admin, "GET", "/api/games/city/changes/nope", "", 404)
}

// Tools that ran before the gateway had a rule can be opened in a draft and corrected one by one.
func TestADraftOfOldTools(t *testing.T) {
	r, admin, now, _, _ := toolRig(t)
	const changes = "/api/games/city/changes"
	doc := func(a, b string) string {
		return `{"version":1,"tools":[{"name":"tool_a","description":"d","tier":"read","http":{"method":"GET","url":"/a` + a + `"}},
			{"name":"tool_b","description":"d","tier":"read","http":{"method":"GET","url":"/b` + b + `"}}]}`
	}
	id := r.do(admin, "POST", changes, draft(doc("?x=1", "?x=1"), 1, 0), 201)["id"].(string)
	r.do(admin, "PUT", changes+"/"+id, draft(doc("", "?x=1"), 1, 1), 200)
	e := r.do(admin, "POST", changes+"/"+id+"/publish", `{"rev":2}`, 422)
	if d, _ := e["detail"].(string); e["error"] != "invalid_manifest" || !strings.Contains(d, `"tool_b"`) || strings.Contains(d, `"tool_a"`) {
		t.Errorf("%v", e)
	}
	r.do(admin, "PUT", changes+"/"+id, draft(doc("", ""), 1, 2), 200)
	r.do(admin, "POST", changes+"/"+id+"/publish", `{"rev":3}`, 200)
	if len(now.m.Tools) != 2 {
		t.Errorf("%+v", now.m.Tools)
	}
}

// Each draft is a whole document, so one person cannot fill the database with them in no time.
func TestTooManyDrafts(t *testing.T) {
	r, admin := gatewayRig(t, func(w http.ResponseWriter, q *http.Request) {
		if q.Method != http.MethodPost {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = w.Write([]byte(`{"tools":1,"sha256":"new","manifest":{"version":1}}`))
	})
	eve := r.join(admin, "eve", `{"city":"team_lead"}`)
	const changes = "/api/games/city/changes"
	id := r.do(eve, "POST", changes, draft("{}", 1, 0), 201)["id"].(string)
	for rev := range 119 {
		r.do(eve, "PUT", changes+"/"+id, draft("{}", 1, rev+1), 200)
	}
	for _, method := range []string{"PUT", "DELETE"} {
		if e := r.do(eve, method, changes+"/"+id, draft("{}", 1, 120), 429)["error"]; e != "too_many_drafts" {
			t.Error(e)
		}
	}
	r.do(eve, "POST", changes, draft("{}", 1, 0), 429)
	r.do(eve, "PUT", "/api/games/city/switches", `{"stop":true}`, 204)
	r.do(admin, "POST", changes, draft("{}", 1, 0), 201)
	r.now = r.now.Add(time.Hour)
	eve, _ = r.signIn("eve", "")
	r.do(eve, "POST", changes, draft("{}", 1, 0), 201)
}
