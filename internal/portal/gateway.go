package portal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/pkg/agentsig"
)

// maxAnswer bounds what is read from a gateway. A manifest is at most 1 MiB.
const maxAnswer = 4 << 20

// CheckGatewayURL accepts an absolute base URL with no credentials, query or fragment. Plain
// http is refused unless allowHTTP is set, for gateways on a private network.
func CheckGatewayURL(raw string, allowHTTP bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("must be an absolute URL without credentials, query or fragment")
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
	return &Gateways{vault: v, now: now, hc: &http.Client{Timeout: 25 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// Call signs one request with the game's admin key in the name of actor and returns the answer.
func (g *Gateways) Call(ctx context.Context, game Game, actor, method, path, contentType string, body []byte) (int, []byte, error) {
	key, err := g.vault.Open(game.ID, game.SealedKey)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(game.URL, "/")+path, bytes.NewReader(body)) //nolint:gosec // the host is set by a portal admin, the path comes from this package
	if err != nil {
		return 0, nil, err
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", contentType)
	}
	agentsig.Sign(req, game.KeyID, key, actor, NewToken()[:32], body, g.now())
	res, err := g.hc.Do(req) //nolint:gosec // the address is set by a portal admin and checked by CheckGatewayURL
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	if err == nil && len(b) > maxAnswer {
		err = errors.New("portal: the gateway's answer is too large")
	}
	return res.StatusCode, b, err
}

// Status is the result of a connection check.
type Status struct {
	State    string          `json:"state"` // ok, unreachable, key_refused, unexpected
	Manifest json.RawMessage `json:"manifest_version,omitempty"`
}

// Check asks the gateway for its active manifest version, which proves the address and the key.
func (g *Gateways) Check(ctx context.Context, game Game, actor string) (Status, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	code, body, err := g.Call(ctx, game, actor, http.MethodGet, "/v1/studio/manifest", "", nil)
	var got struct {
		Version json.RawMessage `json:"version"`
	}
	switch {
	case err != nil:
		return Status{State: "unreachable"}, err
	case code == http.StatusUnauthorized:
		return Status{State: "key_refused"}, nil
	case code != http.StatusOK || json.Unmarshal(body, &got) != nil:
		return Status{State: "unexpected"}, fmt.Errorf("portal: gateway answered %d", code)
	}
	return Status{State: "ok", Manifest: got.Version}, nil
}
