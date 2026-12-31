package portal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/pkg/agentsig"
)

const (
	// maxAnswer bounds what is read from a gateway. A manifest is at most 1 MiB.
	maxAnswer = 4 << 20
	// smallAnswer has room for every answer but manifests and long lists.
	smallAnswer = 64 << 10
)

var (
	// errNotSent goes with an error from before anything reached the gateway, so nothing happened there.
	errNotSent  = errors.New("portal: the gateway was not asked")
	errSealed   = errors.New("portal: the game's admin key does not open")
	errTooLarge = errors.New("portal: the gateway's answer is too large")
)

// CheckGatewayURL accepts a scheme, a host and a port. The portal adds the paths, and it signs them, so
// a path in front of them would never work and a query or fragment would swallow them. Plain http is
// refused unless allowHTTP is set, for gateways on a private network.
func CheckGatewayURL(raw string, allowHTTP bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Path != "" && u.Path != "/") || strings.ContainsAny(raw, "?#") || len(raw) > 300 {
		return errors.New("must be only the gateway's address, like https://gateway.example.com")
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !allowHTTP) {
		return errors.New("must be https (start the portal with --allow-http-gateways for http on a private network)")
	}
	return nil
}

// Gateways signs calls to the games' gateways.
type Gateways struct {
	vault *Vault
	hc    *http.Client
	now   func() time.Time
}

// NewGateways returns a client that never follows a redirect: a signature is for one address.
func NewGateways(v *Vault, now func() time.Time) *Gateways {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxResponseHeaderBytes = 64 << 10
	return &Gateways{vault: v, now: now, hc: &http.Client{Transport: tr, Timeout: 25 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// Request is one call to a gateway.
type Request struct {
	Method, Path string
	Body         []byte
	Type         string // of Body
	// Large is asked once, before more than the first 64 KiB of an answer are read. Nil refuses them.
	Large func(context.Context) error
}

// Call signs q with the game's admin key in the name of actor and returns the answer. The error is
// errNotSent when the gateway cannot have seen any of it.
func (g *Gateways) Call(ctx context.Context, game Game, actor string, q Request) (int, []byte, error) {
	key, err := g.vault.Open(game.ID, game.SealedKey)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %w: %w", errNotSent, errSealed, err)
	}
	var sent atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteHeaders: func() { sent.Store(true) }})
	req, err := http.NewRequestWithContext(ctx, q.Method, strings.TrimRight(game.URL, "/")+q.Path, bytes.NewReader(q.Body)) //nolint:gosec // the host is set by a portal admin, the path comes from this package
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %w", errNotSent, err)
	}
	if len(q.Body) > 0 {
		req.Header.Set("Content-Type", q.Type)
	}
	agentsig.Sign(req, game.KeyID, key, actor, NewToken()[:32], q.Body, g.now())
	res, err := g.hc.Do(req) //nolint:gosec // the address is set by a portal admin and checked by CheckGatewayURL
	if err != nil {
		if !sent.Load() {
			err = fmt.Errorf("%w: %w", errNotSent, err)
		}
		return 0, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	body, err := readAnswer(ctx, res, q.Large)
	return res.StatusCode, body, err
}

func readAnswer(ctx context.Context, res *http.Response, large func(context.Context) error) ([]byte, error) {
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(io.LimitReader(res.Body, smallAnswer+1)); err != nil || buf.Len() <= smallAnswer {
		return buf.Bytes(), err
	}
	if large == nil || res.ContentLength > maxAnswer {
		return nil, errTooLarge
	}
	if err := large(ctx); err != nil {
		return nil, err
	}
	if left := int(res.ContentLength) - buf.Len(); left > 0 {
		buf.Grow(left + bytes.MinRead) // once, instead of many times on the way
	}
	if _, err := buf.ReadFrom(io.LimitReader(res.Body, int64(maxAnswer+1-buf.Len()))); err != nil {
		return nil, err
	}
	if buf.Len() > maxAnswer {
		return nil, errTooLarge
	}
	return buf.Bytes(), nil
}
