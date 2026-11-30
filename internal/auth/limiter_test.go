package auth_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/auth"
	"github.com/Moustafa-Elgammal/gamewarden/internal/auth/limittest"
)

func TestMemoryLimiterContract(t *testing.T) {
	limittest.Run(t, func(t *testing.T, max int, window time.Duration) auth.RateLimiter {
		return auth.NewMemoryLimiter(max, window, nil)
	})
}

type downLimiter struct{}

func (downLimiter) Allow(context.Context, string) (bool, time.Duration, error) {
	return false, 0, errors.New("redis down")
}

// A limiter that cannot answer fails closed: registration and the link form answer 503, they
// never let the attempt through unchecked.
func TestLimiterErrorsFailClosed(t *testing.T) {
	st := auth.NewMemory(nil)
	h := auth.NewServer(auth.ServerConfig{
		Store: st, Issuer: testIssuer, Resource: testResource, Tenant: "t1",
		StudioKeyID: studioKey, StudioSecret: studioSecret,
		AttemptLimiter: downLimiter{}, RegisterLimiter: downLimiter{},
	}).Handler()

	r := httptest.NewRequest("POST", "/register", strings.NewReader(`{"client_name":"x","redirect_uris":["https://app.example/cb"]}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "temporarily_unavailable") {
		t.Fatalf("register with the limiter down = %d %s, want 503 temporarily_unavailable", w.Code, w.Body)
	}
}
