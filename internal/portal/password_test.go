package portal

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// The vectors of RFC 6238, appendix B, cut to six digits.
func TestTOTP(t *testing.T) {
	secret := []byte("12345678901234567890")
	for at, want := range map[int64]string{59: "287082", 1111111109: "081804", 1111111111: "050471", 1234567890: "005924", 2000000000: "279037", 20000000000: "353130"} {
		if got := totp(secret, at/stepSeconds); got != want {
			t.Errorf("at %d: %s, want %s", at, got, want)
		}
	}
	now := time.Unix(1234567890, 0)
	step := now.Unix() / stepSeconds
	for off, ok := range map[int64]bool{-2: false, -1: true, 0: true, 1: true, 2: false} {
		if got := totpStep(secret, totp(secret, step+off), now); (got == step+off) != ok {
			t.Errorf("%d steps off: %d", off, got)
		}
	}
	if totpStep(secret, "", now) != 0 || totpStep(secret, "00000", now) != 0 {
		t.Error("a short code was accepted")
	}
}

func TestPasswordHash(t *testing.T) {
	h := newHasher(10)
	a, err := h.hash(t.Context(), "correct horse")
	b, _ := h.hash(t.Context(), "correct horse")
	if err != nil || a == b || strings.Contains(a, "correct") {
		t.Fatalf("%s %s %v", a, b, err)
	}
	for pw, want := range map[string]bool{"correct horse": true, "correct horsf": false, "": false} {
		if ok, err := matches(pw, a); ok != want || err != nil { // the stored rounds count
			t.Errorf("%q: %v %v", pw, ok, err)
		}
	}
	if ok, err := matches("", h.dummy); ok || err != nil {
		t.Errorf("dummy: %v %v", ok, err)
	}
	if _, err := matches("x", "plain"); err == nil {
		t.Error("an unknown format was accepted")
	}
	if newHasher(0).rounds < 600_000 {
		t.Error("the default is too weak")
	}
	for range cap(h.slots) {
		h.slots <- struct{}{}
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
	defer cancel()
	if _, err := h.hash(ctx, "x"); !errors.Is(err, errBusy) {
		t.Errorf("no free slot: %v", err)
	}
}

func TestPasswordRules(t *testing.T) {
	for pw, ok := range map[string]bool{
		"correct horse battery": true, "ünïcödé pässwörd": true, "elevenchars": false, "aaaaaaaaaaaaaaaa": false,
		"abababababababab": false, "lee.adams2026!": false, strings.Repeat("long enough ", 30): false, "bad\xff utf8 password": false,
	} {
		if got := passwordProblem(pw, "lee.adams@example.com"); (got == "") != ok {
			t.Errorf("%q: %q", pw, got)
		}
	}
}

func TestRecoveryCodes(t *testing.T) {
	codes, hashes := newRecovery()
	if len(codes) != 10 || len(hashes) != 10 || codes[0] == codes[1] || len(codes[0]) != 19 {
		t.Fatalf("%v", codes)
	}
	if Hash(plainCode(" "+strings.ToUpper(codes[3]))) != hashes[3] {
		t.Error("a code typed in upper case does not match")
	}
}

// A flood of sign-ins must not lock the people it keeps out.
func TestBusyDoesNotCountAsATry(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st := NewMemory()
	who := Identity{Issuer: LocalIssuer, Subject: "ada@example.com", Login: "ada@example.com"}
	h := newHasher(1)
	hash, _ := h.hash(t.Context(), "correct horse battery")
	if _, err := st.Bootstrap(t.Context(), who, &Credential{Password: hash, Recovery: []string{Hash("r")}}, now); err != nil {
		t.Fatal(err)
	}
	s := &server{Config: Config{Store: st, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }}, hash: h}
	for range cap(h.slots) {
		h.slots <- struct{}{}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for range MaxTries + 1 {
		if _, _, err := s.prove(ctx, who.Subject, "correct horse battery", "r"); !errors.Is(err, errBusy) {
			t.Fatal(err)
		}
	}
	for range cap(h.slots) {
		<-h.slots
	}
	if _, _, err := s.prove(t.Context(), who.Subject, "correct horse battery", "r"); err != nil {
		t.Errorf("locked out: %v", err)
	}
	for _, email := range []string{"a\x00@x.y", "ada\u200b@example.com", ""} {
		if _, _, err := s.prove(t.Context(), email, "x", "r"); !errors.Is(err, errWrong) {
			t.Errorf("%q: %v", email, err)
		}
	}
}
