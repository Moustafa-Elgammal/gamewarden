package main

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/connector"
	"github.com/Moustafa-Elgammal/gamewarden/internal/gateway"
	"github.com/Moustafa-Elgammal/gamewarden/internal/httpapi"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
	"github.com/Moustafa-Elgammal/gamewarden/internal/mcpserver"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
)

// The agent leaves, then the gateway is told to stop, then the game answers. A call with a limit for the whole game
// is still inside its handler, so the stop waits until it is settled and audited with that answer.
func TestShutdownWaitsForACallWhoseAgentLeft(t *testing.T) {
	m, err := manifest.Parse(strings.NewReader(`{"version":1,"tools":[{"name":"sell","description":"d","tier":"medium",
		"caps":{"per_day_calls":1,"game_per_day_calls":10},"http":{"method":"POST","url":"/sell"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, door := range []struct{ name, path, body string }{
		{"MCP", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"sell","arguments":{}}}`},
		{"dev API", "/v1/tools/sell/call", `{"arguments":{}}`},
	} {
		for _, tc := range []struct {
			name          string
			status        int
			outcome, code string
			used          int64
		}{
			{"the game accepts", 200, "ok", "", 1},
			{"the game refuses", 409, "denied", "backend_rejected", 0},
		} {
			t.Run(door.name+", "+tc.name, func(t *testing.T) {
				working, answer := make(chan struct{}), make(chan struct{})
				game := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					close(working)
					<-answer
					w.WriteHeader(tc.status)
				}))
				defer game.Close()
				pol, events := policy.NewMemory(policy.DefaultLimits, nil), &audit.Memory{}
				svc := gateway.New(m, pol, connector.NewHTTP(game.URL, "k", []byte("s"), connector.AllowPrivate()), events)
				mux := http.NewServeMux()
				mux.Handle("/mcp", mcpserver.Handler(svc, mcpserver.DevAuth("t")))
				mux.Handle("/", httpapi.New(svc, httpapi.Config{Tenant: "t"}))
				left := make(chan struct{})
				srv := newServer("", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					context.AfterFunc(r.Context(), func() { close(left) })
					mux.ServeHTTP(w, r)
				}))
				l, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				go func() { _ = srv.Serve(l) }()

				ctx, leave := context.WithCancel(t.Context())
				defer leave()
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+l.Addr().String()+door.path, strings.NewReader(door.body))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("X-Dev-Player", "p1")
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Accept", "application/json, text/event-stream")
				go func() {
					res, err := http.DefaultClient.Do(req)
					if err == nil {
						_ = res.Body.Close()
					}
				}()
				wait := func(c chan struct{}, what string) {
					t.Helper()
					select {
					case <-c:
					case <-time.After(10 * time.Second):
						t.Fatal(what)
					}
				}
				wait(working, "the game was not called")
				leave()
				wait(left, "the gateway did not see that the agent left")
				time.AfterFunc(200*time.Millisecond, func() { close(answer) })
				var out bytes.Buffer
				shutdown(srv, 10*time.Second, slog.New(slog.NewTextHandler(&out, nil)))

				if got := events.Events(); len(got) != 1 || got[0].Outcome != tc.outcome || got[0].Code != tc.code {
					t.Errorf("audit = %+v, want %s %s. Log: %s", got, tc.outcome, tc.code, out.String())
				}
				if got, err := pol.GameUsage(t.Context(), "t", []string{"sell"}); err != nil || got["sell"] != (policy.GameUsage{Calls: tc.used}) {
					t.Errorf("used %+v, %v, want %d", got, err, tc.used)
				}
			})
		}
	}
}
