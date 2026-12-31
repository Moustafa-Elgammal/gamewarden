package portal

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // what authenticator apps use (RFC 6238), as an HMAC
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// passwordRounds follows OWASP's advice for PBKDF2-HMAC-SHA256.
const passwordRounds = 600_000

const (
	minPassword = 12  // characters
	maxPassword = 256 // bytes
)

var errBusy = errors.New("portal: too many sign-ins at once")

// hasher hashes passwords. Each hash costs a good part of a second of CPU, so at most half of
// the processors (and at least one) do it at a time and a flood of sign-ins cannot stop the rest of the portal.
type hasher struct {
	rounds int
	slots  chan struct{}
	dummy  string // for addresses without an account, so they take as long
}

func newHasher(rounds int) *hasher {
	if rounds == 0 {
		rounds = passwordRounds
	}
	h := &hasher{rounds: rounds, slots: make(chan struct{}, max(1, runtime.GOMAXPROCS(0)/2))}
	h.dummy = fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", rounds, base64.RawStdEncoding.EncodeToString(make([]byte, 16)), base64.RawStdEncoding.EncodeToString(make([]byte, 32)))
	return h
}

// acquire waits for a turn to hash. The caller must call release.
func (h *hasher) acquire(ctx context.Context) (release func(), err error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	select {
	case h.slots <- struct{}{}:
		return func() { <-h.slots }, nil
	case <-ctx.Done():
		return nil, errBusy
	}
}

func (h *hasher) hash(ctx context.Context, password string) (string, error) {
	release, err := h.acquire(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	salt := make([]byte, 16)
	_, _ = rand.Read(salt) // never fails since Go 1.24
	key, err := pbkdf2.Key(sha256.New, password, salt, h.rounds, 32)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", h.rounds, base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

// matches compares a password with a stored hash. Call it between acquire and release.
func matches(password, stored string) (bool, error) {
	part := strings.Split(stored, "$")
	if len(part) != 4 || part[0] != "pbkdf2-sha256" {
		return false, errors.New("portal: unknown password hash")
	}
	rounds, e1 := strconv.Atoi(part[1])
	salt, e2 := base64.RawStdEncoding.DecodeString(part[2])
	want, e3 := base64.RawStdEncoding.DecodeString(part[3])
	if err := errors.Join(e1, e2, e3); err != nil {
		return false, err
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, rounds, 32)
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1, err
}

// passwordProblem says what is wrong with a new password. Length matters more than symbols, and
// everybody has a second factor.
func passwordProblem(password, email string) string {
	distinct := map[rune]bool{}
	for _, r := range password {
		distinct[r] = true
	}
	name, _, _ := strings.Cut(email, "@")
	switch {
	case !utf8.ValidString(password) || len(password) > maxPassword:
		return "password: at most 256 characters"
	case utf8.RuneCountInString(password) < minPassword:
		return "password: at least 12 characters"
	case len(distinct) < 5:
		return "password: too few different characters"
	case len(name) > 3 && len(password) < len(name)+minPassword && strings.Contains(strings.ToLower(password), name):
		return "password: must not contain your email address"
	}
	return ""
}

// ---- authenticator codes (RFC 6238: SHA-1, 6 digits, 30 seconds, what every app supports)

const stepSeconds = 30

var secretEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

func totp(secret []byte, step int64) string {
	mac := hmac.New(sha1.New, secret)
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step)) //nolint:gosec // a time after 1970
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	at := sum[len(sum)-1] & 0x0f
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[at:])&0x7fffffff)%1_000_000)
}

// totpStep returns the time step a code belongs to, or 0. A clock may be one step off.
func totpStep(secret []byte, code string, now time.Time) int64 {
	step, found := now.Unix()/stepSeconds, int64(0)
	for s := step - 1; s <= step+1; s++ {
		if subtle.ConstantTimeCompare([]byte(totp(secret, s)), []byte(code)) == 1 {
			found = s
		}
	}
	return found
}

// newRecovery returns ten codes to show once, and their hashes. Each has 80 random bits, so a
// plain hash is enough.
func newRecovery() (codes, hashes []string) {
	for range 10 {
		b := make([]byte, 10)
		_, _ = rand.Read(b)
		c := strings.ToLower(secretEncoding.EncodeToString(b))
		codes = append(codes, c[:4]+"-"+c[4:8]+"-"+c[8:12]+"-"+c[12:])
		hashes = append(hashes, Hash(c))
	}
	return codes, hashes
}

// plainCode removes what people type between the characters of a code.
func plainCode(code string) string {
	return strings.ToLower(strings.NewReplacer(" ", "", "-", "").Replace(code))
}
