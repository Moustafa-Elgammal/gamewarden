package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/confirm"
	"github.com/Moustafa-Elgammal/gamewarden/internal/connector"
	"github.com/Moustafa-Elgammal/gamewarden/internal/gateway"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
	"github.com/Moustafa-Elgammal/gamewarden/internal/tracing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func server(t *testing.T) *httptest.Server {
	t.Helper()
	be := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"coins":100}`))
	}))
	t.Cleanup(be.Close)
	m, err := manifest.Parse(strings.NewReader(`{"version":1,"tools":[
	 {"name":"get_state","description":"State.","tier":"read","http":{"method":"GET","url":"/state"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	svc := gateway.New(m, policy.NewMemory(policy.DefaultLimits, nil), connector.NewHTTP(be.URL, "k", []byte("s"), connector.AllowPrivate()), &audit.Memory{})
	srv := httptest.NewServer(New(svc, Config{Tenant: "demo"}))
	t.Cleanup(srv.Close)
	return srv
}

func do(t *testing.T, method, url, player, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if player != "" {
		req.Header.Set("X-Dev-Player", player)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestEndpoints(t *testing.T) {
	s := server(t)

	if code, _ := do(t, "GET", s.URL+"/healthz", "", ""); code != 200 {
		t.Errorf("healthz = %d", code)
	}
	if code, body := do(t, "GET", s.URL+"/v1/tools", "", ""); code != 200 || !strings.Contains(body, "get_state") {
		t.Errorf("tools = %d %s", code, body)
	}
	if code, body := do(t, "POST", s.URL+"/v1/tools/get_state/call", "p1", `{"arguments":{}}`); code != 200 || !strings.Contains(body, `"ok":true`) {
		t.Errorf("call = %d %s", code, body)
	}
	if code, body := do(t, "POST", s.URL+"/v1/tools/get_state/call", "", `{}`); code != 401 || !strings.Contains(body, "no_player") {
		t.Errorf("no player = %d %s", code, body)
	}
	if code, body := do(t, "POST", s.URL+"/v1/tools/nope/call", "p1", `{}`); code != 422 || !strings.Contains(body, "unknown_tool") {
		t.Errorf("unknown = %d %s", code, body)
	}
	if code, _ := do(t, "POST", s.URL+"/v1/tools/get_state/call", "p1", `not json`); code != 400 {
		t.Errorf("bad json = %d", code)
	}
}

func TestConfirmationEndpoints(t *testing.T) {
	be := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"built":true}`)) }))
	defer be.Close()
	m, err := manifest.Parse(strings.NewReader(`{"version":1,"tools":[
	 {"name":"build","description":"Build.","tier":"medium","confirm":true,"http":{"method":"POST","url":"/build"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	store := confirm.NewMemory(nil)
	svc := gateway.New(m, policy.NewMemory(policy.DefaultLimits, nil), connector.NewHTTP(be.URL, "k", []byte("s"), connector.AllowPrivate()), &audit.Memory{}, gateway.WithConfirmations(store))
	srv := httptest.NewServer(New(svc, Config{Tenant: "demo", Confirmations: store}))
	defer srv.Close()

	// The agent asks and is told to wait for the player.
	code, body := do(t, "POST", srv.URL+"/v1/tools/build/call", "alice", `{"arguments":{}}`)
	if code != 422 || !strings.Contains(body, "confirmation_required") {
		t.Fatalf("call = %d %s", code, body)
	}
	// The player sees it, and only the player.
	code, body = do(t, "GET", srv.URL+"/v1/confirmations", "alice", "")
	if code != 200 || !strings.Contains(body, `"tool":"build"`) {
		t.Fatalf("list = %d %s", code, body)
	}
	var list struct {
		C []struct{ ID string } `json:"confirmations"`
	}
	if err := json.Unmarshal([]byte(body), &list); err != nil || len(list.C) != 1 {
		t.Fatalf("decode: %v %s", err, body)
	}
	id := list.C[0].ID
	if _, body := do(t, "GET", srv.URL+"/v1/confirmations", "bob", ""); strings.Contains(body, id) {
		t.Fatal("bob must not see alice's confirmation")
	}
	if code, _ := do(t, "POST", srv.URL+"/v1/confirmations/"+id+"/approve", "bob", ""); code != 404 {
		t.Errorf("bob approving = %d, want 404", code)
	}
	if code, _ := do(t, "POST", srv.URL+"/v1/confirmations/"+id+"/approve", "", ""); code != 401 {
		t.Errorf("no player = %d, want 401", code)
	}
	if code, body := do(t, "POST", srv.URL+"/v1/confirmations/"+id+"/approve", "alice", ""); code != 200 {
		t.Fatalf("approve = %d %s", code, body)
	}
	// The agent repeats the call and it runs.
	if code, body := do(t, "POST", srv.URL+"/v1/tools/build/call", "alice", `{"arguments":{}}`); code != 200 || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("approved call = %d %s", code, body)
	}
	if code, _ := do(t, "POST", srv.URL+"/v1/confirmations/"+id+"/deny", "alice", ""); code != 409 {
		t.Errorf("denying a consumed confirmation = %d, want 409", code)
	}
}

// TestTracedApproval runs the confirmation flow through the dev API behind the tracing front
// door: the approval gets a span under the route's server span, linked to the call that asked,
// and the confirmation JSON never shows the stored span context.
func TestTracedApproval(t *testing.T) {
	be := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"built":true}`)) }))
	defer be.Close()
	m, err := manifest.Parse(strings.NewReader(`{"version":1,"tools":[
	 {"name":"build","description":"Build.","tier":"medium","confirm":true,"http":{"method":"POST","url":"/build"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	store := confirm.NewMemory(nil)
	svc := gateway.New(m, policy.NewMemory(policy.DefaultLimits, nil), connector.NewHTTP(be.URL, "k", []byte("s"), connector.AllowPrivate()),
		&audit.Memory{}, gateway.WithConfirmations(store), gateway.WithTracerProvider(tp))
	srv := httptest.NewServer(tracing.Handler(tp, New(svc, Config{Tenant: "demo", Confirmations: store})))
	defer srv.Close()

	if code, body := do(t, "POST", srv.URL+"/v1/tools/build/call", "alice", `{"arguments":{}}`); code != 422 {
		t.Fatalf("call = %d %s", code, body)
	}
	var ask sdktrace.ReadOnlySpan
	for _, s := range rec.Ended() {
		if s.Name() == "gamewarden.call" {
			ask = s
		}
	}
	if ask == nil {
		t.Fatal("no call span")
	}
	_, body := do(t, "GET", srv.URL+"/v1/confirmations", "alice", "")
	if strings.Contains(body, ask.SpanContext().TraceID().String()) || strings.Contains(body, ask.SpanContext().SpanID().String()) ||
		strings.Contains(body, "trace") {
		t.Fatalf("the confirmation JSON shows the span context: %s", body)
	}
	var list struct {
		C []struct{ ID string } `json:"confirmations"`
	}
	if err := json.Unmarshal([]byte(body), &list); err != nil || len(list.C) != 1 {
		t.Fatalf("decode: %v %s", err, body)
	}
	if code, body := do(t, "POST", srv.URL+"/v1/confirmations/"+list.C[0].ID+"/approve", "alice", ""); code != 200 {
		t.Fatalf("approve = %d %s", code, body)
	}
	var approve, server sdktrace.ReadOnlySpan
	for _, s := range rec.Ended() {
		switch s.Name() {
		case "gamewarden.confirm.approve":
			approve = s
		case "POST /v1/confirmations/{id}/approve":
			server = s
		}
	}
	if approve == nil || server == nil || approve.Parent().SpanID() != server.SpanContext().SpanID() {
		t.Fatal("the approval span must be a child of the route's server span")
	}
	links := approve.Links()
	if len(links) != 1 || links[0].SpanContext.SpanID() != ask.SpanContext().SpanID() || links[0].SpanContext.TraceID() != ask.SpanContext().TraceID() {
		t.Fatalf("approval links = %+v, want the asking call", links)
	}
}

func TestConfirmationEndpointsOffWithoutStore(t *testing.T) {
	s := server(t)
	if code, _ := do(t, "GET", s.URL+"/v1/confirmations", "p1", ""); code != 501 {
		t.Errorf("code = %d, want 501", code)
	}
}

func TestAdminSwitches(t *testing.T) {
	be := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"ok":1}`)) }))
	defer be.Close()
	m, err := manifest.Parse(strings.NewReader(`{"version":1,"tools":[
	 {"name":"get_state","description":"State.","tier":"read","http":{"method":"GET","url":"/s"}},
	 {"name":"build","description":"Build.","tier":"medium","http":{"method":"POST","url":"/b"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	pol := policy.NewMemory(policy.DefaultLimits, nil)
	svc := gateway.New(m, pol, connector.NewHTTP(be.URL, "k", []byte("s"), connector.AllowPrivate()), &audit.Memory{})
	srv := httptest.NewServer(New(svc, Config{Tenant: "demo", Switches: pol}))
	defer srv.Close()

	admin := func(method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		req.Header.Set("X-Dev-Admin", "true")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	if code, _ := do(t, "GET", srv.URL+"/v1/admin/switches", "p1", ""); code != 403 {
		t.Errorf("a player must not reach admin, got %d", code)
	}
	if code, body := admin("POST", "/v1/admin/switches", `{"tenant":"demo","tool":"build","on":true}`); code != 200 {
		t.Fatalf("set = %d %s", code, body)
	}
	if code, body := do(t, "POST", srv.URL+"/v1/tools/build/call", "p1", `{}`); code != 422 || !strings.Contains(body, "switched_off") {
		t.Errorf("switched tool = %d %s", code, body)
	}
	if code, body := do(t, "POST", srv.URL+"/v1/tools/get_state/call", "p1", `{}`); code != 200 {
		t.Errorf("other tools keep working: %d %s", code, body)
	}
	if code, body := admin("GET", "/v1/admin/switches", ""); code != 200 || !strings.Contains(body, `"tool":"build"`) {
		t.Errorf("list = %d %s", code, body)
	}
	if code, _ := admin("POST", "/v1/admin/switches", `{"tool":"build"}`); code != 400 {
		t.Errorf("missing on must be a 400, got %d", code)
	}
	if code, _ := admin("POST", "/v1/admin/switches", `{"tenant":"demo","tool":"build","on":false}`); code != 200 {
		t.Fatal("lift failed")
	}
	if code, body := do(t, "POST", srv.URL+"/v1/tools/build/call", "p1", `{}`); code != 200 {
		t.Errorf("lifted switch = %d %s", code, body)
	}
}
