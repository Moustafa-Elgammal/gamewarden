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
