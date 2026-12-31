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
		{"replacing the secret", func(o *options) { o.secondSecret = strings.Repeat("t", 32) }, ""},
		{"short second secret", func(o *options) { o.secondSecret = "short" }, "SECOND_SECRET"},
		{"the same secret twice", func(o *options) { o.secondSecret = o.secret }, "must differ"},
		{"reseal needs little", func(o *options) {
			*o = options{reseal: true, postgresURL: "postgres://x", secret: strings.Repeat("s", 32)}
		}, ""},
		{"reseal needs the secret", func(o *options) { *o = options{reseal: true, postgresURL: "postgres://x"} }, "GAMEWARDEN_PORTAL_SECRET"},
		{"reseal needs the database", func(o *options) { *o = options{reseal: true, secret: strings.Repeat("s", 32)} }, "POSTGRES_URL"},
		{"accepting without --reseal", func(o *options) { o.acceptUnreadable = 2 }, "--accept-unreadable needs --reseal"},
		{"accepting less than nothing", func(o *options) { o.reseal, o.acceptUnreadable = true, -1 }, "--accept-unreadable"},
		{"accepting", func(o *options) { o.reseal, o.acceptUnreadable = true, 2 }, ""},
		{"metrics on their own address", func(o *options) { o.addr, o.opsAddr = ":8090", ":9091" }, ""},
		{"metrics turned off", func(o *options) { o.addr = ":8090" }, ""},
		{"metrics on the public address", func(o *options) { o.addr, o.opsAddr = ":8090", ":8090" }, "--ops-addr"},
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
