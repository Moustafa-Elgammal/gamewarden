package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestServerRefusesHugeHeaders(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	srv.Config = newServer("", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.Start()
	defer srv.Close()
	for size, want := range map[int]int{8 << 10: http.StatusOK, 100 << 10: http.StatusRequestHeaderFieldsTooLarge} {
		r, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
		r.Header.Set("Authorization", "Bearer "+strings.Repeat("a", size))
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("a header of %d bytes: %d, want %d", size, res.StatusCode, want)
		}
	}
}
