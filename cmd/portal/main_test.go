package main

import (
	"strings"
	"testing"
)

func TestProblems(t *testing.T) {
	good := options{postgresURL: "postgres://x", secret: strings.Repeat("s", 32), publicURL: "https://p", issuer: "https://i", clientID: "c", clientSecret: "cs"}
	for _, tc := range []struct {
		name string
		edit func(*options)
		want string // empty means accepted
	}{
		{"complete", func(*options) {}, ""},
		{"public client", func(o *options) { o.clientSecret, o.publicClient = "", true }, ""},
		{"public client with a secret", func(o *options) { o.publicClient = true }, "CLIENT_SECRET"},
		{"no client secret", func(o *options) { o.clientSecret = "" }, "CLIENT_SECRET"},
		{"local accounts only", func(o *options) { o.issuer, o.clientID, o.clientSecret, o.local = "", "", "", true }, ""},
		{"both ways", func(o *options) { o.local = true }, ""},
		{"no way to sign in", func(o *options) { o.issuer, o.clientID, o.clientSecret = "", "", "" }, "--local-accounts"},
		{"client without an issuer", func(o *options) { o.issuer, o.local = "", true }, "--oidc-client-id needs"},
		{"http on this machine", func(o *options) { o.publicURL = "http://127.0.0.1:8090" }, ""},
		{"http on a network", func(o *options) { o.publicURL = "http://portal.lan:8090" }, "https"},
		{"no scheme", func(o *options) { o.publicURL = "portal.example.com" }, "https"},
		{"no database", func(o *options) { o.postgresURL = "" }, "POSTGRES_URL"},
		{"short secret", func(o *options) { o.secret = "short" }, "GAMEWARDEN_PORTAL_SECRET"},
		{"short setup code", func(o *options) { o.setupCode = "1234" }, "SETUP_CODE"},
		{"long setup code", func(o *options) { o.setupCode = strings.Repeat("c", 24) }, ""},
	} {
		o := good
		tc.edit(&o)
		err := o.problems()
		if (err == nil) != (tc.want == "") || (err != nil && !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}
