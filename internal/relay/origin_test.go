package relay

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

// A browser (Unity WebGL) sends an Origin and cannot set headers, so it puts the ticket in the
// query. Only listed origins may connect; native clients send no Origin.
func TestHandlerOrigins(t *testing.T) {
	tix := NewTickets(secret, 0, nil)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	h := NewHub(NewMemory(nil), quiet())
	if err := h.Start(ctx); err != nil {
		t.Fatal(err)
	}
	patterns, err := ParseOriginPatterns("https://game.example, *.cdn.example, 127.0.0.1:8000")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(Handler(h, tix, WithOriginPatterns(patterns...)))
	t.Cleanup(srv.Close)
	tests := []struct {
		name, origin string
		want         int
	}{
		{"native client, no origin", "", http.StatusSwitchingProtocols},
		{"listed origin with scheme", "https://game.example", http.StatusSwitchingProtocols},
		{"listed host, other scheme", "http://game.example", http.StatusForbidden},
		{"wildcard host", "https://eu.cdn.example", http.StatusSwitchingProtocols},
		{"host and port", "http://127.0.0.1:8000", http.StatusSwitchingProtocols},
		{"other port", "http://127.0.0.1:8001", http.StatusForbidden},
		{"lookalike host", "https://game.example.evil.test", http.StatusForbidden},
		{"unlisted origin", "https://evil.test", http.StatusForbidden},
		{"same origin as the gateway", srv.URL, http.StatusSwitchingProtocols},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tk, _ := tix.Mint("t1", "alice")
			hdr := http.Header{}
			if tt.origin != "" {
				hdr.Set("Origin", tt.origin)
			}
			url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/relay/connect?ticket=" + tk
			ws, resp, err := websocket.Dial(context.Background(), url, &websocket.DialOptions{HTTPHeader: hdr})
			if ws != nil {
				_ = ws.CloseNow()
			}
			if resp == nil {
				t.Fatalf("no response: %v", err)
			}
			closeBody(resp)
			if resp.StatusCode != tt.want {
				t.Fatalf("status %d, want %d (err %v)", resp.StatusCode, tt.want, err)
			}
		})
	}
	// A bad ticket is refused before the origin is looked at.
	req, _ := http.NewRequest("GET", srv.URL+"/v1/relay/connect?ticket=nope", nil)
	req.Header.Set("Origin", "https://game.example")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	closeBody(resp)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad ticket from a listed origin: %d", resp.StatusCode)
	}
}

func TestParseOriginPatterns(t *testing.T) {
	tests := []struct {
		in      string
		want    []string
		wantErr bool
	}{
		{"", nil, false},
		{" , ", nil, false},
		{"game.example", []string{"game.example"}, false},
		{"https://game.example, *.game.example ,127.0.0.1:8000", []string{"https://game.example", "*.game.example", "127.0.0.1:8000"}, false},
		{"*", nil, true},
		{"game.example,*", nil, true},
		{"*://*", nil, true},
		{"*.*", nil, true},
		{"*:*", nil, true},
		{"https://*.*", nil, true},
		{"*.*.*", nil, true},
		{"?*", nil, true},
		{"https://game.example/", nil, true},
		{"https://game.example/play", nil, true},
		{"game.example/play", nil, true},
		{"[game.example", nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := ParseOriginPatterns(tt.in)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if strings.Join(got, "|") != strings.Join(tt.want, "|") {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}
