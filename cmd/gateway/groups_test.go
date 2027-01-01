package main

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/connector"
	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/gateway"
	"github.com/Moustafa-Elgammal/gamewarden/internal/groups"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
	"github.com/Moustafa-Elgammal/gamewarden/internal/obs"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
	"github.com/Moustafa-Elgammal/gamewarden/internal/studiosig"
	"github.com/Moustafa-Elgammal/gamewarden/pkg/agentsig"
)

// Without Postgres only the tools with groups stop. The log and /readyz say why, and the gateway stays ready.
func TestGroupsWithoutPostgres(t *testing.T) {
	parse := func(extra string) *manifest.Manifest {
		m, err := manifest.Parse(strings.NewReader(`{"version":1,"groups":["new"],"tools":[{"name":"sell","description":"d","tier":"safe",
			"caps":{"per_day_calls":1}` + extra + `,"http":{"method":"POST","url":"/x"}}]}`))
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	plain, grouped := parse(""), parse(`,"caps_by_group":{"new":{"per_day_calls":2}}`)
	for _, tt := range []struct {
		name    string
		devAuth bool
		m       *manifest.Manifest
		note    bool
	}{
		{"no tool has groups", false, plain, false},
		{"a tool has groups", false, grouped, true},
		{"development", true, grouped, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var log bytes.Buffer
			store := localGroups(tt.devAuth)
			svc := gateway.New(plain, policy.NewMemory(policy.DefaultLimits, nil), nil, &audit.Memory{})
			warnGroups{svc, store, slog.New(slog.NewTextHandler(&log, nil))}.SetManifest(tt.m)
			w := httptest.NewRecorder()
			obs.Ops(nil, groupsNote(store, svc)).ServeHTTP(w, httptest.NewRequest("GET", "/readyz", nil))
			if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"ready"`) || strings.Contains(w.Body.String(), "--postgres-url") != tt.note {
				t.Errorf("%d %s", w.Code, w.Body)
			}
			if strings.Contains(log.String(), "--postgres-url") != tt.note || (tt.note && !strings.Contains(log.String(), "sell")) {
				t.Errorf("log: %s", &log)
			}
			if _, err := store.Get(t.Context(), "t", "p"); (err == nil) != (store != groups.Store(groups.Unavailable{})) {
				t.Error(err)
			}
		})
	}
}

// From the studio's request to the limit of the next call, over the parts that main puts together.
func TestTheStudioRaisesALimit(t *testing.T) {
	m, err := manifest.Parse(strings.NewReader(`{"version":1,"groups":["established"],"tools":[{"name":"sell","description":"d","tier":"safe",
		"caps":{"per_day_calls":1},"caps_by_group":{"established":{"per_day_calls":3}},"http":{"method":"POST","url":"/x"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	clock := func() time.Time { return now }
	game := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer game.Close()
	store := groups.NewMemory(clock)
	svc := gateway.New(m, policy.NewMemory(policy.DefaultLimits, nil), connector.NewHTTP(game.URL, "k", []byte("s"), connector.AllowPrivate()),
		&audit.Memory{}, gateway.WithGroups(groups.NewCache(store, groups.CacheSize, clock)))
	h := groups.Handler(groups.Config{Tenant: "t", Verifier: studiosig.New(studiosig.Config{KeyID: "k", Secret: []byte("s")}), Store: store, Known: svc.HasGroup})
	put := func(body string) int {
		r := httptest.NewRequest("PUT", groups.Path, strings.NewReader(body))
		agentsig.Sign(r, "k", []byte("s"), "shop", body, []byte(body), time.Now())
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	sell := func() string {
		r := svc.Call(t.Context(), core.Principal{TenantID: "t", PlayerID: "p1"}, "sell", nil)
		return r.Code
	}
	if a, b := sell(), sell(); a != "" || b != "daily_call_cap" {
		t.Fatalf("without a group: %q, %q", a, b)
	}
	if code := put(`{"players":["p1"],"group":"vip"}`); code != 422 {
		t.Fatalf("a group that is not in the manifest: %d", code)
	}
	if code := put(`{"players":["p1"],"group":"established","until":"` + now.Add(time.Hour).Format(time.RFC3339Nano) + `"}`); code != 200 {
		t.Fatal(code)
	}
	now = now.Add(groups.CacheFor)
	if a, b, c := sell(), sell(), sell(); a != "" || b != "" || c != "daily_call_cap" {
		t.Fatalf("in the group: %q, %q, %q", a, b, c)
	}
}
