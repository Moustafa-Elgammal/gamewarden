package preflight

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
)

const (
	checkPublic   = "the public address answers over https, with a valid certificate and no redirect"
	checkMetadata = "the metadata names the public address and its /mcp"
	checkNoToken  = "/mcp without a token answers 401" //nolint:gosec // a sentence, not a credential
	checkDevAuth  = "/mcp with only X-Dev-Player answers 401"
	checkScopes   = "the offered scopes are within --max-scope"
)

func (r *runner) gateway() {
	const area = "gateway"
	rest := []string{checkMetadata, checkNoToken, checkDevAuth, checkScopes}
	all := append([]string{checkPublic}, rest...)
	if r.o.PublicURL == "" {
		r.skip(area, all, "--public-url is missing", "give the gateway's public address")
		return
	}
	u, problem := parseAddress(r.o.PublicURL)
	if problem == "" && u.User != nil {
		problem = "it has a user or password in it"
	}
	if problem != "" {
		r.blocked(area, all, "--public-url cannot be used: "+problem, "give the https:// address that agents use")
		return
	}
	if r.late(area, all...) {
		return
	}
	base := strings.TrimRight(r.o.PublicURL, "/") // as the gateway does it
	hc := newClient(true, r.roots)

	var res struct {
		Resource string   `json:"resource"`
		Servers  []string `json:"authorization_servers"`
		Scopes   []string `json:"scopes_supported"`
	}
	redirect, resErr := getJSON(r.ctx, hc, base+"/.well-known/oauth-protected-resource/mcp", &res)
	var none noAnswer
	if errors.As(resErr, &none) {
		r.add(area, checkPublic, Fix, resErr.Error(), "check --public-url, the proxy and its certificate, and that it can be reached from here")
		r.skip(area, rest, "the public address gave no answer", "repair the connection first")
		return
	}
	switch {
	case u.Scheme != "https":
		r.add(area, checkPublic, Fix, "the address is http", "end TLS in front of the gateway and give it the https:// address: tokens are bound to it")
	case redirect:
		r.add(area, checkPublic, Fix, "it answers with a redirect", "use the address that it redirects to, for the gateway's --public-url too")
	default:
		r.pass(area, checkPublic, "")
	}

	var srv struct {
		Issuer string   `json:"issuer"`
		Scopes []string `json:"scopes_supported"`
	}
	srvErr := errors.New("not read")
	switch {
	case redirect:
		r.skip(area, []string{checkMetadata}, "the public address redirects", "repair the redirect first")
	case r.late(area, checkMetadata):
	default:
		_, srvErr = getJSON(r.ctx, hc, base+"/.well-known/oauth-authorization-server", &srv)
		detail := ""
		switch {
		case resErr != nil:
			detail = "protected resource metadata: " + resErr.Error()
		case srvErr != nil:
			detail = "authorization server metadata: " + srvErr.Error()
		case res.Resource != base+"/mcp":
			detail = "the protected resource is not the public address and /mcp"
		case !slices.Equal(res.Servers, []string{base}):
			detail = "the authorization server is not the public address"
		case srv.Issuer != base:
			detail = "the issuer is not the public address"
		}
		if detail != "" {
			r.add(area, checkMetadata, Fix, detail, "start the gateway with --public-url set to this address and without --dev-auth, and let the proxy pass /.well-known/")
		} else {
			r.pass(area, checkMetadata, "")
		}
	}

	r.refusesMCP(hc, base, checkNoToken, "", "let the proxy pass /mcp to the gateway, and do not add credentials on the way")
	r.refusesMCP(hc, base, checkDevAuth, r.o.Player, "remove --dev-auth from the gateway: with it, anyone can act as any player")

	if resErr != nil || srvErr != nil {
		r.skip(area, []string{checkScopes}, "the metadata could not be read", "repair the metadata first")
		return
	}
	allowed := []string{string(core.ScopeCoach)}
	if r.o.MaxScope == core.ScopeOperator {
		allowed = append(allowed, string(core.ScopeOperator))
	}
	for _, scopes := range [][]string{res.Scopes, srv.Scopes} {
		if len(scopes) == 0 {
			r.add(area, checkScopes, Fix, "a document names no scopes", "check that the address is a gamewarden gateway")
			return
		}
		for _, s := range scopes {
			if !slices.Contains(allowed, s) {
				r.add(area, checkScopes, Fix, "the gateway offers more", "start the gateway with --max-scope=coach for a first pilot, or give the --max-scope that you want here")
				return
			}
		}
	}
	r.pass(area, checkScopes, "")
}

// refusesMCP posts an empty object to /mcp. It is no MCP message, so it does nothing even where
// it is let in.
func (r *runner) refusesMCP(hc *http.Client, base, check, devPlayer, remedy string) {
	const area = "gateway"
	if r.late(area, check) {
		return
	}
	req, err := request(r.ctx, http.MethodPost, base+"/mcp", "{}")
	if err == nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if devPlayer != "" {
			req.Header.Set("X-Dev-Player", devPlayer)
		}
		var status int
		status, _, err = do(hc, req)
		if err == nil && status != http.StatusUnauthorized {
			err = fmt.Errorf("it answered %d", status)
		}
	}
	if err != nil {
		r.add(area, check, Fix, err.Error(), remedy)
		return
	}
	r.pass(area, check, "")
}
