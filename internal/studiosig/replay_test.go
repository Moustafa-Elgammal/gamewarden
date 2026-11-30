package studiosig_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/studiosig"
	"github.com/Moustafa-Elgammal/gamewarden/internal/studiosig/replaytest"
	"github.com/Moustafa-Elgammal/gamewarden/pkg/agentsig"
)

func TestMemoryReplayContract(t *testing.T) {
	replaytest.Run(t, func(t *testing.T) studiosig.ReplayStore { return studiosig.NewMemoryReplay(0, nil) })
}

type failingStore struct{}

func (failingStore) Claim(context.Context, string, time.Duration) (bool, error) {
	return false, errors.New("store down")
}

type countingStore struct {
	studiosig.ReplayStore
	calls int
}

func (c *countingStore) Claim(ctx context.Context, k string, ttl time.Duration) (bool, error) {
	c.calls++
	return c.ReplayStore.Claim(ctx, k, ttl)
}

func signedRequest(t *testing.T, idem string, now time.Time) *http.Request {
	t.Helper()
	body := []byte(`{}`)
	r := httptest.NewRequest(http.MethodPost, "/v1/studio/x", strings.NewReader(string(body)))
	agentsig.Sign(r, "k1", []byte("secret"), "p1", idem, body, now)
	return r
}

// A store that cannot answer fails closed (ErrBusy, a 503), and two verifiers that share one
// store refuse a pair the other accepted: the multi-replica case.
func TestVerifierUsesTheReplayStore(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	cfg := studiosig.Config{KeyID: "k1", Secret: []byte("secret"), Now: clock}

	down := cfg
	down.Replay = failingStore{}
	if _, _, err := studiosig.New(down).Verify(httptest.NewRecorder(), signedRequest(t, "i1", now)); !errors.Is(err, studiosig.ErrBusy) {
		t.Fatalf("store down: err = %v, want ErrBusy", err)
	}

	shared := &countingStore{ReplayStore: studiosig.NewMemoryReplay(0, clock)}
	cfg.Replay = shared
	replicaA, replicaB := studiosig.New(cfg), studiosig.New(cfg)
	if _, _, err := replicaA.Verify(httptest.NewRecorder(), signedRequest(t, "i2", now)); err != nil {
		t.Fatalf("replica a: %v", err)
	}
	if _, _, err := replicaB.Verify(httptest.NewRecorder(), signedRequest(t, "i2", now)); !errors.Is(err, studiosig.ErrReplay) {
		t.Fatalf("replica b: err = %v, want ErrReplay", err)
	}

	// An unsigned request never reaches the store, so it cannot fill or poison it.
	before := shared.calls
	bad := httptest.NewRequest(http.MethodPost, "/v1/studio/x", strings.NewReader(`{}`))
	if _, _, err := replicaA.Verify(httptest.NewRecorder(), bad); !errors.Is(err, studiosig.ErrUnauthorized) {
		t.Fatalf("unsigned: err = %v", err)
	}
	if shared.calls != before {
		t.Fatalf("an unsigned request reached the replay store")
	}
}
