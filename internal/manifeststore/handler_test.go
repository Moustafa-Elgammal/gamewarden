package manifeststore_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifeststore"
	"github.com/Moustafa-Elgammal/gamewarden/internal/studiosig"
	"github.com/Moustafa-Elgammal/gamewarden/pkg/agentsig"
)

var adminSecret = []byte("admin-secret")

type rig struct {
	h   http.Handler
	n   int
	st  *manifeststore.Memory
	ap  *applier
	aud *audit.Memory
}

func newRig() *rig {
	st := manifeststore.NewMemory(nil)
	ap := &applier{}
	v := studiosig.New(studiosig.Config{KeyID: "admin-1", Secret: adminSecret, MaxBody: manifeststore.MaxUpload})
	aud := &audit.Memory{}
	return &rig{h: manifeststore.Handler(manifeststore.NewManager(st, "t", ap), v, aud), st: st, ap: ap, aud: aud}
}

// do sends a request signed with a fresh idempotency key unless idem is set.
func (r *rig) do(method, path, body, ctype, keyID, secret, idem string) *httptest.ResponseRecorder {
	r.n++
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if keyID != "" {
		if idem == "" {
			idem = "k" + strconv.Itoa(r.n)
		}
		agentsig.Sign(req, keyID, []byte(secret), "ops-alice", idem, []byte(body), time.Now())
	}
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, req)
	return w
}

func (r *rig) ok(method, path, body, ctype string) *httptest.ResponseRecorder {
	return r.do(method, path, body, ctype, "admin-1", string(adminSecret), "")
}

func TestAuthAndLimits(t *testing.T) {
	tests := []struct {
		name string
		do   func(r *rig) *httptest.ResponseRecorder
		want int
	}{
		{"unsigned", func(r *rig) *httptest.ResponseRecorder {
			return r.do("PUT", "/v1/studio/manifest", jsonA, "", "", "", "")
		}, 401},
		{"unknown key", func(r *rig) *httptest.ResponseRecorder {
			return r.do("PUT", "/v1/studio/manifest", jsonA, "", "other", string(adminSecret), "")
		}, 401},
		{"wrong secret", func(r *rig) *httptest.ResponseRecorder {
			return r.do("PUT", "/v1/studio/manifest", jsonA, "", "admin-1", "nope", "")
		}, 401},
		{"replay", func(r *rig) *httptest.ResponseRecorder {
			r.do("GET", "/v1/studio/manifest/versions", "", "", "admin-1", string(adminSecret), "same")
			return r.do("GET", "/v1/studio/manifest/versions", "", "", "admin-1", string(adminSecret), "same")
		}, 401},
		{"too large", func(r *rig) *httptest.ResponseRecorder {
			return r.ok("PUT", "/v1/studio/manifest", strings.Repeat("x", manifeststore.MaxUpload+1), "")
		}, 413},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig()
			if w := tt.do(r); w.Code != tt.want {
				t.Errorf("status %d, want %d: %s", w.Code, tt.want, w.Body)
			}
			if vs, _ := r.st.List(t.Context(), "t"); len(vs) != 0 {
				t.Error("a refused request stored a version")
			}
		})
	}
}

func TestUploadListActivate(t *testing.T) {
	r := newRig()
	w := r.ok("PUT", "/v1/studio/manifest", "version: 1\ntools: [bad]", "application/yaml")
	if w.Code != 422 || !strings.Contains(w.Body.String(), `"invalid_manifest"`) || !strings.Contains(w.Body.String(), "detail") {
		t.Fatalf("invalid: %d %s", w.Code, w.Body)
	}
	w = r.ok("PUT", "/v1/studio/manifest", yamlA, "application/yaml; charset=utf-8")
	var v1 manifeststore.Version
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &v1) != nil || v1.Actor != "ops-alice" || !v1.Active || v1.Tools != 1 {
		t.Fatalf("yaml upload: %d %s", w.Code, w.Body)
	}
	if w = r.ok("PUT", "/v1/studio/manifest", jsonB, "application/json"); w.Code != 201 || r.ap.tools() != 2 {
		t.Fatalf("json upload: %d tools=%d", w.Code, r.ap.tools())
	}

	w = r.ok("GET", "/v1/studio/manifest", "", "")
	var act struct {
		Version  manifeststore.Version
		Manifest struct{ Tools []any }
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &act) != nil || len(act.Manifest.Tools) != 2 || act.Version.ID == v1.ID {
		t.Fatalf("active: %d %s", w.Code, w.Body)
	}
	w = r.ok("GET", "/v1/studio/manifest/versions", "", "")
	var list struct{ Versions []manifeststore.Version }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Versions) != 2 ||
		list.Versions[0].ID < list.Versions[1].ID || !list.Versions[0].Active || list.Versions[1].Active {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}

	path := "/v1/studio/manifest/versions/" + strconv.FormatInt(v1.ID, 10) + "/activate"
	if w = r.ok("POST", path, "", ""); w.Code != 200 || r.ap.tools() != 1 {
		t.Fatalf("activate: %d tools=%d", w.Code, r.ap.tools())
	}
	for _, p := range []string{"/v1/studio/manifest/versions/999/activate", "/v1/studio/manifest/versions/abc/activate"} {
		if w = r.ok("POST", p, "", ""); w.Code != 404 {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
}

func TestReadOneVersion(t *testing.T) {
	r := newRig()
	r.ok("PUT", "/v1/studio/manifest", yamlA, "application/yaml")
	r.ok("PUT", "/v1/studio/manifest", jsonB, "application/json")
	vs, _ := r.st.List(t.Context(), "t")
	old := vs[1]
	w := r.ok("GET", "/v1/studio/manifest/versions/"+strconv.FormatInt(old.ID, 10), "", "")
	var got struct {
		Version  manifeststore.Version
		Manifest struct{ Tools []any }
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Version.ID != old.ID || got.Version.Active || len(got.Manifest.Tools) != 1 {
		t.Fatalf("old version: %d %s", w.Code, w.Body)
	}
	if r.ap.tools() != 2 {
		t.Error("reading a version must not apply it")
	}
	for _, id := range []string{"999", "abc"} {
		if w := r.ok("GET", "/v1/studio/manifest/versions/"+id, "", ""); w.Code != 404 {
			t.Errorf("version %s: %d", id, w.Code)
		}
	}
}

func TestValidateStoresNothing(t *testing.T) {
	r := newRig()
	for _, tc := range []struct {
		name, body, ctype string
		status, tools     int
	}{
		{"yaml", yamlA, "application/yaml", 200, 1},
		{"json", jsonB, "application/json", 200, 2},
		{"invalid", "version: 1\ntools: [bad]", "application/yaml", 422, 0},
		{"empty", "", "application/json", 422, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := r.ok("POST", "/v1/studio/manifest/validate", tc.body, tc.ctype)
			var c manifeststore.Checked
			_ = json.Unmarshal(w.Body.Bytes(), &c)
			if w.Code != tc.status || c.Tools != tc.tools {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if tc.status == 422 && !strings.Contains(w.Body.String(), `"detail"`) {
				t.Error("an invalid manifest must say why")
			}
		})
	}
	if vs, _ := r.st.List(t.Context(), "t"); len(vs) != 0 || r.ap.tools() != 0 {
		t.Error("validate stored or applied a version")
	}
	var c manifeststore.Checked
	_ = json.Unmarshal(r.ok("POST", "/v1/studio/manifest/validate", yamlA, "application/yaml").Body.Bytes(), &c)
	var v manifeststore.Version
	_ = json.Unmarshal(r.ok("PUT", "/v1/studio/manifest", yamlA, "application/yaml").Body.Bytes(), &v)
	if c.SHA256 == "" || c.SHA256 != v.SHA256 {
		t.Errorf("hash %q, the upload got %q", c.SHA256, v.SHA256)
	}
}

// A draft may start as a copy of a manifest that ran before a rule was added. Only an upload has to keep it.
func TestValidateADraft(t *testing.T) {
	const old = `{"version":1,"tools":[{"name":"sell","description":"d","tier":"safe","caps":{"per_day_amount":5,"amount_param":"n"},
		"http":{"method":"POST","url":"/s?a=1"},"params":{"n":{"type":"integer"}}}]}`
	const path = "/v1/studio/manifest/validate"
	for _, tc := range []struct {
		name, path, body string
		status, problems int
	}{
		{"an old one", path + "?draft=1", old, 200, 2},
		{"a new one", path + "?draft=1", jsonB, 200, 0},
		{"a broken one", path + "?draft=1", strings.Replace(old, `"d"`, `""`, 1), 422, 0},
		{"not a draft", path, old, 422, 0},
		{"not a draft either", path + "?draft=0", old, 422, 0},
		{"an upload", "/v1/studio/manifest?draft=1", old, 422, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig()
			method := "POST"
			if tc.name == "an upload" {
				method = "PUT"
			}
			w := r.ok(method, tc.path, tc.body, "application/json")
			var c manifeststore.Checked
			_ = json.Unmarshal(w.Body.Bytes(), &c)
			if w.Code != tc.status || len(c.Problems) != tc.problems || (tc.status == 200) != (c.SHA256 != "") {
				t.Errorf("%d %s", w.Code, w.Body)
			}
			if vs, _ := r.st.List(t.Context(), "t"); len(vs) != 0 {
				t.Error("it was stored")
			}
		})
	}
}

// The version names its uploader only, so the audit event is what tells who rolled back.
func TestChangesNameTheAdmin(t *testing.T) {
	const base = "/v1/studio/manifest"
	for _, tc := range []struct {
		name, method, path, body, ctype string
		status                          int
		tool                            string // the audit event, or "" for none
		sha                             int    // the version whose hash the event carries, from the oldest
	}{
		{"upload", "PUT", base, jsonB, "application/json", 201, manifeststore.AuditUpload, 2},
		{"roll back", "POST", base + "/versions/1/activate", "", "", 200, manifeststore.AuditActivate, 0},
		{"roll forward to the active version", "POST", base + "/versions/2/activate", "", "", 200, manifeststore.AuditActivate, 1},
		{"invalid upload", "PUT", base, "{}", "application/json", 422, "", 0},
		{"unknown version", "POST", base + "/versions/999/activate", "", "", 404, "", 0},
		{"no version", "POST", base + "/versions/abc/activate", "", "", 404, "", 0},
		{"validate", "POST", base + "/validate", jsonB, "application/json", 200, "", 0},
		{"read", "GET", base + "/versions/1", "", "", 200, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig()
			for _, doc := range []string{yamlA, jsonB} { // versions 1 and 2, by somebody else
				if _, err := manifeststore.NewManager(r.st, "t", r.ap).Upload(t.Context(), "somebody-else", []byte(doc), manifeststore.YAML); err != nil {
					t.Fatal(err)
				}
			}
			if w := r.ok(tc.method, tc.path, tc.body, tc.ctype); w.Code != tc.status {
				t.Fatalf("status %d, want %d: %s", w.Code, tc.status, w.Body)
			}
			ev := r.aud.Events()
			if tc.tool == "" {
				if len(ev) != 0 {
					t.Fatalf("nothing changed, but the audit says %+v", ev)
				}
				return
			}
			vs, _ := r.st.List(t.Context(), "t") // newest first
			if len(ev) != 1 {
				t.Fatalf("want one event, got %+v", ev)
			}
			e := ev[0]
			if e.Tool != tc.tool || e.Player != "ops-alice" || e.Tenant != "t" || e.Tier != audit.AdminTier || e.Outcome != "ok" || e.Time.IsZero() ||
				e.ArgsSHA != vs[len(vs)-1-tc.sha].SHA256 {
				t.Errorf("event %+v, versions %+v", e, vs)
			}
		})
	}
}

func TestActiveNotFoundWhenEmpty(t *testing.T) {
	if w := newRig().ok("GET", "/v1/studio/manifest", "", ""); w.Code != 404 || !bytes.Contains(w.Body.Bytes(), []byte("not_found")) {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

// leaving is a store whose caller goes away in the middle of an upload.
type leaving struct {
	manifeststore.Store
	leave func()
}

func (s leaving) Put(ctx context.Context, tenant, actor string, doc []byte, tools int) (manifeststore.Version, error) {
	v, err := s.Store.Put(ctx, tenant, actor, doc, tools)
	s.leave()
	return v, err
}

func (s leaving) Activate(ctx context.Context, tenant string, id int64) error {
	s.leave()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return s.Store.Activate(ctx, tenant, id)
}

func signed(ctx context.Context, method, path, body, idem string) *http.Request {
	req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
	agentsig.Sign(req, "admin-1", adminSecret, "ops-alice", idem, []byte(body), time.Now())
	return req
}

// A change that goes live leaves its trace also when nobody waits for the answer.
func TestTheCallerLeaves(t *testing.T) {
	ctx, leave := context.WithCancel(t.Context())
	aud := &audit.Memory{}
	v := studiosig.New(studiosig.Config{KeyID: "admin-1", Secret: adminSecret, MaxBody: manifeststore.MaxUpload})
	ap := &applier{}
	h := manifeststore.Handler(manifeststore.NewManager(leaving{manifeststore.NewMemory(nil), leave}, "t", ap), v, aud)
	h.ServeHTTP(httptest.NewRecorder(), signed(ctx, "PUT", "/v1/studio/manifest", jsonA, "one"))
	if ctx.Err() == nil || ap.tools() == 0 || len(aud.Events()) != 1 {
		t.Fatalf("%d tools live, audit %+v", ap.tools(), aud.Events())
	}
	ctx, leave = context.WithCancel(t.Context())
	defer leave()
	h.ServeHTTP(httptest.NewRecorder(), signed(ctx, "POST", "/v1/studio/manifest/versions/1/activate", "", "two"))
	if got := aud.Events(); len(got) != 2 || got[1].Tool != manifeststore.AuditActivate {
		t.Fatalf("audit %+v", got)
	}
}

// slowPut keeps an upload busy until it is let go.
type slowPut struct {
	manifeststore.Store
	started, goOn chan struct{}
}

func (s slowPut) Put(ctx context.Context, tenant, actor string, doc []byte, tools int) (manifeststore.Version, error) {
	close(s.started)
	<-s.goOn
	return s.Store.Put(ctx, tenant, actor, doc, tools)
}

func TestOneDocumentAtATime(t *testing.T) {
	st := slowPut{manifeststore.NewMemory(nil), make(chan struct{}), make(chan struct{})}
	v := studiosig.New(studiosig.Config{KeyID: "admin-1", Secret: adminSecret, MaxBody: manifeststore.MaxUpload})
	h := manifeststore.Handler(manifeststore.NewManager(st, "t", &applier{}), v, nil)
	call := func(ctx context.Context, method, path, body, idem string) int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, signed(ctx, method, path, body, idem))
		return w.Code
	}
	uploaded := make(chan int)
	go func() { uploaded <- call(t.Context(), "PUT", "/v1/studio/manifest", jsonA, "one") }()
	<-st.started
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	if got := call(ctx, "POST", "/v1/studio/manifest/validate", jsonA, "two"); got != 503 {
		t.Errorf("a second document meanwhile: %d", got)
	}
	if got := call(t.Context(), "GET", "/v1/studio/manifest/versions", "", "three"); got != 200 {
		t.Errorf("a read meanwhile: %d", got)
	}
	close(st.goOn)
	if got := <-uploaded; got != 201 {
		t.Errorf("the upload: %d", got)
	}
	if got := call(t.Context(), "POST", "/v1/studio/manifest/validate", jsonA, "four"); got != 200 {
		t.Errorf("a document after it: %d", got)
	}
}

// The YAML library panics on this document. The next one must still get its turn.
func TestABrokenDocumentHoldsNobodyUp(t *testing.T) {
	r := newRig()
	for _, path := range []string{"POST /v1/studio/manifest/validate", "PUT /v1/studio/manifest"} {
		method, url, _ := strings.Cut(path, " ")
		if w := r.ok(method, url, "version: 1\ntools: !t }", "application/yaml"); w.Code != 422 || !strings.Contains(w.Body.String(), "cannot be read") {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	if w := r.ok("PUT", "/v1/studio/manifest", jsonA, ""); w.Code != 201 {
		t.Fatalf("the document after them: %d %s", w.Code, w.Body)
	}
}

func TestSizes(t *testing.T) {
	pad := func(n int) string { return strings.Repeat(" ", n) }
	comment := "\n#" + strings.Repeat("x", manifeststore.MaxYAML)
	for name, tc := range map[string]struct {
		body, ctype string
		want        int
		detail      string
	}{
		"large JSON":     {jsonA + pad(manifeststore.MaxUpload-len(jsonA)), "", 200, ""},
		"large YAML":     {yamlA + comment, "application/yaml", 422, "at most 256 KiB"},
		"YAML":           {yamlA, "application/yaml", 200, ""},
		"a long mistake": {`{"version":1,"` + strings.Repeat("é", 100_000) + `":1}`, "", 422, "unknown field"},
	} {
		for _, path := range []string{"POST /v1/studio/manifest/validate", "PUT /v1/studio/manifest"} {
			method, url, _ := strings.Cut(path, " ")
			w := newRig().ok(method, url, tc.body, tc.ctype)
			want := tc.want
			if want == 200 && method == "PUT" {
				want = 201
			}
			if w.Code != want || !strings.Contains(w.Body.String(), tc.detail) || (want == 422 && w.Body.Len() > 20_000) {
				t.Errorf("%s, %s: %d %.300s (%d bytes)", name, path, w.Code, w.Body, w.Body.Len())
			}
		}
	}
}
