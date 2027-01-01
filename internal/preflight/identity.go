package preflight

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"slices"
	"strings"

	"github.com/go-jose/go-jose/v4"

	"github.com/Moustafa-Elgammal/gamewarden/internal/auth/oidc"
)

const (
	checkDiscovery = "the identity provider's discovery document loads"
	checkIssuer    = "the document names the same issuer"
	checkPKCE      = "the provider offers PKCE with S256"
	checkAlgs      = "the provider offers an accepted signature algorithm"
	checkKeys      = "the provider's key set loads and has a key"
)

// secureAddress accepts https, or http on loopback when insecure is set.
func secureAddress(raw string, insecure bool) bool {
	u, problem := parseAddress(raw)
	return problem == "" && u.User == nil && (u.Scheme == "https" || insecure && onLoopback(u))
}

// SecureAddress accepts a base address with https, or with http on loopback.
func SecureAddress(raw string) bool { return secureAddress(raw, true) }

func onLoopback(u *url.URL) bool {
	ip := net.ParseIP(u.Hostname())
	return u.Hostname() == "localhost" || ip != nil && ip.IsLoopback()
}

func (r *runner) identity() {
	const area = "identity"
	rest := []string{checkIssuer, checkPKCE, checkAlgs, checkKeys}
	all := append([]string{checkDiscovery}, rest...)
	if r.o.OIDCIssuer == "" {
		r.skip(area, all, "--oidc-issuer is missing", "give it if players sign in with an identity provider. Without one there is nothing to check")
		return
	}
	if !secureAddress(r.o.OIDCIssuer, true) {
		r.blocked(area, all, "--oidc-issuer cannot be used: it must be https (http only on loopback), with no user, query or fragment", "give the issuer as the provider names it")
		return
	}
	if r.late(area, all...) {
		return
	}
	hc := newClient(true, r.roots)
	var doc struct {
		Issuer  string   `json:"issuer"`
		Auth    string   `json:"authorization_endpoint"`
		Token   string   `json:"token_endpoint"`
		KeysURL string   `json:"jwks_uri"`
		PKCE    []string `json:"code_challenge_methods_supported"`
		Algs    []string `json:"id_token_signing_alg_values_supported"`
	}
	if _, err := getJSON(r.ctx, hc, strings.TrimRight(r.o.OIDCIssuer, "/")+"/.well-known/openid-configuration", &doc); err != nil {
		r.add(area, checkDiscovery, Fix, err.Error(), "check --oidc-issuer, and that the provider can be reached from here")
		r.skip(area, rest, "there is no discovery document", "repair the discovery first")
		return
	}
	// An http address in the document is only for a provider that is itself on http, so on loopback.
	insecure := strings.HasPrefix(strings.ToLower(r.o.OIDCIssuer), "http:")
	const unusable = " is missing or not https"
	switch {
	case !secureEndpoint(doc.Auth, insecure):
		r.add(area, checkDiscovery, Fix, "the authorization endpoint"+unusable, "repair the provider's configuration")
	case !secureEndpoint(doc.Token, insecure):
		r.add(area, checkDiscovery, Fix, "the token endpoint"+unusable, "repair the provider's configuration")
	default:
		r.pass(area, checkDiscovery, "")
	}

	if doc.Issuer == r.o.OIDCIssuer {
		r.pass(area, checkIssuer, "")
	} else {
		r.add(area, checkIssuer, Fix, "the document names another issuer", "give the issuer exactly as the document names it. A slash at the end counts")
	}

	switch {
	case slices.Contains(doc.PKCE, "S256"):
		r.pass(area, checkPKCE, "")
	case len(doc.PKCE) == 0:
		r.add(area, checkPKCE, Review, "the document does not say", "look it up in the provider's documentation. Some providers support it and do not announce it")
	default:
		r.add(area, checkPKCE, Fix, "it offers PKCE without S256", "turn on S256 at the provider: the gateway uses nothing else")
	}

	algs, err := oidc.ParseAlgs(r.o.OIDCAlgs)
	switch {
	case err != nil:
		r.add(area, checkAlgs, Fix, "--oidc-algs has an algorithm that is not allowed", "use asymmetric ones, such as RS256,ES256")
	case len(doc.Algs) == 0:
		r.add(area, checkAlgs, Review, "the document does not say", "look it up in the provider's documentation")
	case slices.ContainsFunc(doc.Algs, func(a string) bool { return slices.Contains(algs, a) }):
		r.pass(area, checkAlgs, "")
	default:
		r.add(area, checkAlgs, Fix, "it offers none of --oidc-algs", "set --oidc-algs, here and on the gateway, to one that the provider signs with")
	}

	if !secureEndpoint(doc.KeysURL, insecure) {
		r.add(area, checkKeys, Fix, "the key set's address"+unusable, "repair the provider's configuration")
		return
	}
	if r.late(area, checkKeys) {
		return
	}
	var set struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if _, err := getJSON(r.ctx, hc, doc.KeysURL, &set); err != nil {
		r.add(area, checkKeys, Fix, err.Error(), "check that the provider's key set can be reached from here")
		return
	}
	found := false
	for _, raw := range set.Keys {
		ok, err := usableKey(raw, algs)
		if err != nil {
			r.add(area, checkKeys, Fix, "a key in it is malformed, so the gateway cannot load the set", "repair the key set at the provider")
			return
		}
		found = found || ok
	}
	if !found {
		r.add(area, checkKeys, Fix, "it has no public key for an algorithm in --oidc-algs", "make a signing key at the provider, or set --oidc-algs, here and on the gateway, to what it signs with")
		return
	}
	r.pass(area, checkKeys, "")
}

// usableKey reports whether an ID token signed with one of algs can be verified with the key. It
// reads the set as the gateway's verifier does (go-oidc): keys of an unknown kind are passed over,
// and a malformed one makes the whole set unusable.
func usableKey(raw json.RawMessage, algs []string) (bool, error) {
	var head struct {
		Alg string `json:"alg"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return false, err
	}
	if _, err := oidc.ParseAlgs(head.Alg); err != nil {
		return false, nil //nolint:nilerr // a key for something else, such as encryption
	}
	var k jose.JSONWebKey
	if err := json.Unmarshal(raw, &k); err != nil {
		if errors.Is(err, jose.ErrUnsupportedKeyType) {
			return false, nil
		}
		return false, err
	}
	var fits []string
	switch key := k.Key.(type) {
	case *rsa.PublicKey:
		fits = []string{"RS256", "RS384", "RS512", "PS256", "PS384", "PS512"}
	case *ecdsa.PublicKey:
		fits = []string{map[string]string{"P-256": "ES256", "P-384": "ES384", "P-521": "ES512"}[key.Curve.Params().Name]}
	case ed25519.PublicKey:
		fits = []string{"EdDSA"}
	}
	return k.Use != "enc" && slices.ContainsFunc(fits, func(a string) bool {
		return slices.Contains(algs, a) && (k.Algorithm == "" || k.Algorithm == a)
	}), nil
}

// secureEndpoint is secureAddress for an address in the provider's document, which may have a query.
func secureEndpoint(raw string, insecure bool) bool {
	base, _, _ := strings.Cut(raw, "?")
	return secureAddress(base, insecure)
}
