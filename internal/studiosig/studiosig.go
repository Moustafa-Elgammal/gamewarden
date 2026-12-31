// Package studiosig is the one place the gateway verifies requests signed by the
// studio's backend (agentsig, key id plus secret). Beyond the signature it enforces
// the replay rule: a (key id, idempotency key) pair is accepted once within the
// timestamp window, on any endpoint that shares the Verifier. See docs/PROTOCOL.md.
package studiosig

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/bodylimit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/turns"
	"github.com/Moustafa-Elgammal/gamewarden/pkg/agentsig"
)

// MaxBody is the largest request body a studio call may carry.
const MaxBody = 64 << 10

// largeAtOnce is how many requests may have more than MaxBody in memory before their signature is checked.
// Only a Verifier with a larger Config.MaxBody takes them at all.
const largeAtOnce = 4

// DefaultMaxEntries bounds the replay cache.
const DefaultMaxEntries = 100_000

// Errors returned by Verify. Callers map them to their own response shape.
var (
	ErrTooLarge     = errors.New("studiosig: body too large")
	ErrUnauthorized = errors.New("studiosig: missing or invalid studio signature")
	ErrReplay       = errors.New("studiosig: signed request already used")
	ErrBusy         = errors.New("studiosig: replay cache full or too many large requests, try again later")
)

// Config configures a Verifier.
type Config struct {
	KeyID  string
	Secret []byte
	// Keys are extra accepted keys (id to secret), for rotation. KeyID and Secret, when set,
	// are one more entry. Replace the whole set at runtime with SetKeys.
	Keys map[string][]byte
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
	// MaxSkew is how far a request timestamp may be from the clock. Zero means
	// agentsig.DefaultMaxSkew.
	MaxSkew time.Duration
	// MaxEntries caps the default in-memory replay cache. Zero means DefaultMaxEntries. At
	// the cap, after expired entries are dropped, new requests fail closed with ErrBusy. Reads fail
	// earlier, so that they cannot take the room of requests that change something.
	// Existing entries are never evicted early, because that would reopen replay. Ignored
	// when Replay is set.
	MaxEntries int
	// Replay is where accepted pairs are recorded. Nil means a MemoryReplay for this process.
	// Several gateway replicas need a shared store (redisreplay), or each accepts a captured
	// request once.
	Replay ReplayStore
	// MaxBody caps the request body. Zero means MaxBody (64 KiB). Manifest uploads need more.
	MaxBody int64
}

// Verifier verifies studio-signed requests and refuses replays. It is safe for
// concurrent use. Share one instance between every handler that uses the same key.
type Verifier struct {
	keys    atomic.Pointer[map[string][]byte]
	now     func() time.Time
	skew    time.Duration
	maxBody int64
	large   turns.Turns
	replay  ReplayStore
}

// replayTimeout bounds one claim against a shared store, so a slow store fails closed quickly.
const replayTimeout = 2 * time.Second

// New builds a Verifier.
func New(cfg Config) *Verifier {
	v := &Verifier{now: cfg.Now, skew: cfg.MaxSkew, maxBody: cfg.MaxBody, large: turns.New(largeAtOnce), replay: cfg.Replay}
	keys := map[string][]byte{}
	for id, sec := range cfg.Keys {
		keys[id] = sec
	}
	if cfg.KeyID != "" {
		keys[cfg.KeyID] = cfg.Secret
	}
	v.SetKeys(keys)
	if v.now == nil {
		v.now = time.Now
	}
	if v.skew <= 0 {
		v.skew = agentsig.DefaultMaxSkew
	}
	if v.replay == nil {
		v.replay = NewMemoryReplay(cfg.MaxEntries, v.now)
	}
	if v.maxBody <= 0 {
		v.maxBody = MaxBody
	}
	return v
}

// SetKeys atomically replaces the accepted keys (id to secret). Rotation is: add the new key,
// move the studio to it, then remove the old one. Entries with an empty secret are dropped, so
// an empty set accepts nothing. The replay cache is kept: it is keyed by key id and idempotency
// key, so a rotation never reopens a replay.
func (v *Verifier) SetKeys(keys map[string][]byte) {
	m := make(map[string][]byte, len(keys))
	for id, sec := range keys {
		if id != "" && len(sec) > 0 {
			m[id] = append([]byte(nil), sec...)
		}
	}
	v.keys.Store(&m)
}

// Verify reads the body (at most MaxBody), checks the signature, requires a
// player, and refuses a (key id, idempotency key) pair already accepted. It
// returns the signed player and the body. Every method is replay checked,
// including GET: a replayed read would hand the captured response to whoever
// replays it. The pair is recorded only after the signature verified, so a caller
// who cannot sign cannot fill or poison the cache.
func (v *Verifier) Verify(w http.ResponseWriter, r *http.Request) (player string, body []byte, err error) {
	return v.verify(w, r, r.Method == http.MethodGet || r.Method == http.MethodHead)
}

// VerifyRead is Verify for a request that changes nothing although its method says otherwise.
func (v *Verifier) VerifyRead(w http.ResponseWriter, r *http.Request) (player string, body []byte, err error) {
	return v.verify(w, r, true)
}

func (v *Verifier) verify(w http.ResponseWriter, r *http.Request, read bool) (player string, body []byte, err error) {
	keys := *v.keys.Load()
	// The signature is over the body, so the body has to come in first. Without a key it does not have to.
	if len(keys[r.Header.Get(agentsig.HeaderKeyID)]) == 0 {
		return "", nil, ErrUnauthorized
	}
	r.Body = http.MaxBytesReader(w, r.Body, v.maxBody)
	body, leave, err := bodylimit.Read(r, v.maxBody, v.large)
	defer leave()
	if errors.Is(err, bodylimit.ErrBusy) {
		return "", nil, ErrBusy
	} else if err != nil {
		return "", nil, ErrTooLarge
	}
	player, err = agentsig.Verify(r, body, func(id string) []byte { return keys[id] }, v.now(), v.skew)
	if err != nil || player == "" {
		return "", nil, ErrUnauthorized
	}
	if err := v.claim(r.Context(), r.Header.Get(agentsig.HeaderKeyID)+"|"+r.Header.Get(agentsig.HeaderIdempotency), read); err != nil {
		return "", nil, err
	}
	return player, body, nil
}

// claim records the pair. A timestamp up to skew in the future is accepted, so an
// entry must outlive now+skew+skew: it is kept for twice the skew from insertion. A store
// that cannot answer fails closed with ErrBusy (503), never open.
func (v *Verifier) claim(ctx context.Context, k string, read bool) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), replayTimeout)
	defer cancel()
	claim := v.replay.Claim
	if rc, ok := v.replay.(ReadClaimer); ok && read {
		claim = rc.ClaimRead
	}
	first, err := claim(ctx, k, 2*v.skew)
	if err != nil {
		return ErrBusy
	}
	if !first {
		return ErrReplay
	}
	return nil
}
