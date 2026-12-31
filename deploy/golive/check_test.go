package main

import (
	"os"
	"slices"
	"strings"
	"testing"
)

const chart = "../helm/gamewarden/"

func read(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(name) //nolint:gosec // fixed test paths
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func keys(t *testing.T, own string) (fix, review []string) {
	t.Helper()
	found, err := check(read(t, chart+"values.yaml"), []byte(own))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range found {
		if f.fix {
			fix = append(fix, f.key)
		} else {
			review = append(review, f.key)
		}
	}
	return fix, review
}

// The sample the checklist links to must be clean once the example addresses are replaced.
func TestSampleIsClean(t *testing.T) {
	sample := string(read(t, chart+"ci/golive-values.yaml"))
	fix, review := keys(t, sample)
	if !slices.Equal(fix, []string{"config.publicURL", "oidc.issuer"}) || len(review) != 0 {
		t.Errorf("sample as shipped: fix %v, review %v, want only the two example addresses", fix, review)
	}
	fix, review = keys(t, strings.ReplaceAll(sample, "example.com", "studio.test"))
	if len(fix)+len(review) != 0 {
		t.Errorf("sample with a real address: fix %v, review %v, want none", fix, review)
	}
}

func TestDefaultsAreNotReady(t *testing.T) {
	fix, _ := keys(t, "")
	want := []string{"config.publicURL", "config.backendURL", "config.redisAddr", "existingSecret", "existingManifestConfigMap"}
	if !slices.Equal(fix, want) {
		t.Errorf("fix = %v, want %v", fix, want)
	}
}

func TestRules(t *testing.T) {
	sample := strings.ReplaceAll(string(read(t, chart+"ci/golive-values.yaml")), "example.com", "studio.test")
	for _, tc := range []struct {
		name, from, to string
		key            string
		fix            bool
	}{
		{"plain http", "publicURL: https://", "publicURL: http://", "config.publicURL", true},
		{"host mismatch", "- host: gamewarden.", "- host: other.", "ingress.hosts", true},
		{"no tls", "  tls:\n", "  annotations:\n", "ingress.tls", true},
		{"no client ip header", "clientIPHeader: X-Real-IP", "clientIPHeader: \"\"", "config.clientIPHeader", true},
		{"no redis", "redisAddr: redis", "redisAddr: \"\" #", "config.redisAddr", true},
		{"redis without tls", "redisTLS: true", "redisTLS: false", "config.redisTLS", false},
		{"no secret", "existingSecret: gamewarden", "existingSecret: \"\" #", "existingSecret", true},
		{"no manifest", "existingManifestConfigMap: my", "existingManifestConfigMap: \"\" #", "existingManifestConfigMap", true},
		{"typo", "maxScope:", "maxScpoe:", "config.maxScpoe", true},
		{"dev auth", "maxScope: coach", "maxScope: coach\n  extraArgs: [--dev-auth]", "config.extraArgs", true},
		{"dev auth, one dash", "maxScope: coach", "maxScope: coach\n  extraArgs: [-dev-auth=true]", "config.extraArgs", true},
		{"issuer over http", "issuer: https://", "issuer: http://", "oidc.issuer", true},
		{"no back-channel logout", "backchannelLogout: true", "backchannelLogout: false", "oidc.backchannelLogout", false},
		{"one replica", "replicaCount: 2", "replicaCount: 1", "replicaCount", false},
		{"autoscaling from one", "replicaCount: 2", "autoscaling: {enabled: true, minReplicas: 1}", "replicaCount", false},
		{"operator", "maxScope: coach", "maxScope: operator", "config.maxScope", false},
		{"keep audit for ever", "maxScope: coach", "maxScope: coach\n  auditRetention: 0", "config.auditRetention", false},
		{"floating tag", "replicaCount: 2", "replicaCount: 2\nimage: {tag: latest}", "image.tag", false},
		{"trace everything", "samplerArg: \"0.05\"", "samplerArg: \"1\"", "otel.sampler", false},
		{"open egress", "egressTo:", "egressTo: []\npodLabels:", "networkPolicy.egressTo", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			own := strings.Replace(sample, tc.from, tc.to, 1)
			if own == sample {
				t.Fatalf("%q is not in the sample", tc.from)
			}
			fix, review := keys(t, own)
			got := review
			if tc.fix {
				got = fix
			}
			if !slices.Contains(got, tc.key) {
				t.Errorf("no finding for %s: fix %v, review %v", tc.key, fix, review)
			}
		})
	}
}

// Without Redis the message says what several replicas do to the caps, and only one message shows.
func TestReplicasWithoutRedis(t *testing.T) {
	for own, alone := range map[string]bool{
		"replicaCount: 2": true,
		"replicaCount: 1": false,
		"{replicaCount: 1, autoscaling: {enabled: true, minReplicas: 1}}": true,
	} {
		found, err := check(read(t, chart+"values.yaml"), []byte(own))
		if err != nil {
			t.Fatal(err)
		}
		var got []finding
		for _, f := range found {
			if f.key == "config.redisAddr" {
				got = append(got, f)
			}
		}
		if len(got) != 1 || !got[0].fix || strings.Contains(got[0].message, "alone") != alone {
			t.Errorf("%s: %v, want one fix that says \"alone\": %v", own, got, alone)
		}
	}
}

func TestClientIPHeaderWithoutTheIngress(t *testing.T) {
	const key = "config.clientIPHeader"
	if fix, review := keys(t, "ingress: {enabled: false}"); !slices.Contains(review, key) || slices.Contains(fix, key) {
		t.Errorf("no Ingress and no header: fix %v, review %v, want it under review", fix, review)
	}
	if fix, review := keys(t, "config: {clientIPHeader: X-Real-IP}"); slices.Contains(append(fix, review...), key) {
		t.Error("a named header must not be reported")
	}
}

func TestDevAuthOffIsFine(t *testing.T) {
	if fix, _ := keys(t, "config: {extraArgs: [--dev-auth=false]}"); slices.Contains(fix, "config.extraArgs") {
		t.Error("--dev-auth=false must not be reported")
	}
}

func TestBadYAML(t *testing.T) {
	if _, err := check(read(t, chart+"values.yaml"), []byte("config: [")); err == nil {
		t.Error("want an error")
	}
}
