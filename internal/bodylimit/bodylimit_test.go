package bodylimit_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/bodylimit"
)

func TestMiddleware(t *testing.T) {
	var got int
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = len(b)
		w.WriteHeader(http.StatusOK)
	})
	h := bodylimit.Middleware(next, 100,
		bodylimit.Rule{Prefix: "/token", Max: 10},
		bodylimit.Rule{Prefix: "/v1/studio/", Max: 20},
		bodylimit.Rule{Prefix: "/v1/studio/manifest", Max: 0},
	)
	tests := []struct {
		name, path string
		size       int
		chunked    bool // hide the length so only the read cap can stop it
		want       int
	}{
		{"default ok", "/mcp", 100, false, 200},
		{"default over", "/mcp", 101, false, 413},
		{"default over, no length", "/mcp", 101, true, 413},
		{"token ok", "/token", 10, false, 200},
		{"token over", "/token", 11, false, 413},
		{"studio over", "/v1/studio/grants", 21, false, 413},
		{"manifest exempt", "/v1/studio/manifest", 5000, false, 200},
		{"empty body", "/mcp", 0, false, 200},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got = -1
			var body io.Reader = strings.NewReader(strings.Repeat("a", tt.size))
			if tt.chunked {
				body = io.MultiReader(body) // not a *strings.Reader, so ContentLength is unknown
			}
			r := httptest.NewRequest("POST", tt.path, body)
			if tt.chunked {
				r.ContentLength = -1
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tt.want {
				t.Fatalf("status %d, want %d", w.Code, tt.want)
			}
			if tt.want == 413 {
				if got != -1 {
					t.Error("handler ran for an oversized body")
				}
				if ct := w.Header().Get("Content-Type"); ct != "application/json" || !strings.Contains(w.Body.String(), `"too_large"`) {
					t.Errorf("not the JSON error shape: %q %q", ct, w.Body.String())
				}
			} else if got != tt.size {
				t.Errorf("handler read %d bytes, want %d", got, tt.size)
			}
		})
	}
}

// Some hundred senders without an account must not fill the memory, and small requests must not notice them.
func TestLargeBodiesTakeTurns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := bodylimit.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			_, _ = io.WriteString(w, strconv.Itoa(len(b)))
		}), 1<<20)
		send := func(body io.Reader, code int, answer string) {
			t.Helper()
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("POST", "/mcp", body))
			if w.Code != code || !strings.Contains(w.Body.String(), answer) {
				t.Errorf("%d %s, want %d %s", w.Code, w.Body, code, answer)
			}
		}
		text := func(size int) io.Reader { return strings.NewReader(strings.Repeat("a", size)) }
		var ends []io.Closer
		var wg sync.WaitGroup
		for range 8 { // they send a lot and then nothing
			body, end := io.Pipe()
			wg.Go(func() { send(body, 200, "100000") })
			_, _ = io.Copy(end, text(100000))
			ends = append(ends, end)
		}
		synctest.Wait()
		send(text(bodylimit.Small), 200, "65536")
		start := time.Now()
		send(text(bodylimit.Small+1), 503, "temporarily_unavailable")
		if waited := time.Since(start); waited != 5*time.Second {
			t.Errorf("waited %s", waited)
		}
		_ = ends[0].Close()
		send(text(1<<20), 200, "1048576")
		send(text(1<<20+1), 413, "too_large") // and gives its place back
		send(text(bodylimit.Small+1), 200, "65537")
		for _, end := range ends[1:] {
			_ = end.Close()
		}
		wg.Wait()
	})
}
