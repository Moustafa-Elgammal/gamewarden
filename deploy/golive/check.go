package main

import (
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"
)

type finding struct {
	fix     bool // false means review: legitimate in some setups
	key     string
	message string
}

func (f finding) String() string {
	level := "review"
	if f.fix {
		level = "fix"
	}
	return fmt.Sprintf("%-6s  %s: %s", level, f.key, f.message)
}

// values holds the chart values the checklist has an opinion on.
type values struct {
	Image struct {
		Tag string `yaml:"tag"`
	} `yaml:"image"`
	ReplicaCount   int    `yaml:"replicaCount"`
	ExistingSecret string `yaml:"existingSecret"`
	KeyFilesSecret string `yaml:"keyFilesSecret"`
	Manifest       string `yaml:"manifest"`
	ManifestMap    string `yaml:"existingManifestConfigMap"`
	Config         struct {
		Tenant         string   `yaml:"tenant"`
		PublicURL      string   `yaml:"publicURL"`
		BackendURL     string   `yaml:"backendURL"`
		MaxScope       string   `yaml:"maxScope"`
		RedisAddr      string   `yaml:"redisAddr"`
		RedisTLS       bool     `yaml:"redisTLS"`
		AuditRetention string   `yaml:"auditRetention"`
		ClientIPHeader string   `yaml:"clientIPHeader"`
		ExtraArgs      []string `yaml:"extraArgs"`
	} `yaml:"config"`
	OIDC struct {
		Issuer            string `yaml:"issuer"`
		BackchannelLogout bool   `yaml:"backchannelLogout"`
	} `yaml:"oidc"`
	OTel struct {
		Endpoint         string `yaml:"endpoint"`
		Sampler          string `yaml:"sampler"`
		SamplerArg       string `yaml:"samplerArg"`
		TrustTraceparent bool   `yaml:"trustTraceparent"`
	} `yaml:"otel"`
	Ingress struct {
		Enabled bool `yaml:"enabled"`
		Hosts   []struct {
			Host string `yaml:"host"`
		} `yaml:"hosts"`
		TLS []any `yaml:"tls"`
	} `yaml:"ingress"`
	Autoscaling struct {
		Enabled     bool `yaml:"enabled"`
		MinReplicas int  `yaml:"minReplicas"`
	} `yaml:"autoscaling"`
	ServiceMonitor struct {
		Enabled bool `yaml:"enabled"`
	} `yaml:"serviceMonitor"`
	NetworkPolicy struct {
		Enabled     bool  `yaml:"enabled"`
		IngressFrom []any `yaml:"ingressFrom"`
		EgressTo    []any `yaml:"egressTo"`
	} `yaml:"networkPolicy"`
}

// optional lists keys the templates read that values.yaml leaves out.
var optional = []string{"nameOverride", "fullnameOverride"}

func check(defaults, own []byte) ([]finding, error) {
	var base, over map[string]any
	if err := yaml.Unmarshal(defaults, &base); err != nil {
		return nil, fmt.Errorf("chart defaults: %w", err)
	}
	if err := yaml.Unmarshal(own, &over); err != nil {
		return nil, fmt.Errorf("your values: %w", err)
	}
	var found []finding
	for _, k := range unknown(base, over, "") {
		found = append(found, finding{true, k, "the chart has no such key, so Helm ignores it silently. Check the spelling"})
	}
	merged, err := yaml.Marshal(merge(base, over))
	if err != nil {
		return nil, err
	}
	var v values
	if err := yaml.Unmarshal(merged, &v); err != nil {
		return nil, fmt.Errorf("your values: %w", err)
	}
	return append(found, rules(v)...), nil
}

// merge lays over on base like Helm: maps merge, everything else replaces.
func merge(base, over map[string]any) map[string]any {
	out := make(map[string]any, len(base))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range over {
		b, okB := out[k].(map[string]any)
		o, okO := v.(map[string]any)
		if okB && okO {
			v = merge(b, o)
		}
		out[k] = v
	}
	return out
}

// unknown lists keys that are not in the chart's defaults. An empty default map ({}), such as
// podLabels, takes any key.
func unknown(base, over map[string]any, prefix string) []string {
	var out []string
	for k, v := range over {
		b, ok := base[k]
		if !ok {
			if prefix != "" || !slices.Contains(optional, k) {
				out = append(out, prefix+k)
			}
			continue
		}
		bm, okB := b.(map[string]any)
		om, okO := v.(map[string]any)
		if okB && okO && len(bm) > 0 {
			out = append(out, unknown(bm, om, prefix+k+".")...)
		}
	}
	sort.Strings(out)
	return out
}

func rules(v values) []finding {
	var out []finding
	fix := func(bad bool, key, msg string) {
		if bad {
			out = append(out, finding{true, key, msg})
		}
	}
	review := func(bad bool, key, msg string) {
		if bad {
			out = append(out, finding{false, key, msg})
		}
	}
	c := v.Config

	// Address
	pub, err := url.Parse(c.PublicURL)
	ok := err == nil && pub.Scheme == "https" && pub.Hostname() != ""
	fix(!ok, "config.publicURL", "must be the https:// address agents use: tokens are bound to it")
	fix(ok && placeholder(pub.Hostname()), "config.publicURL", "is still the example address")
	fix(strings.Contains(c.BackendURL, "game-backend.default.svc"), "config.backendURL", "is still the chart's example backend")
	review(c.Tenant == "default", "config.tenant", "is \"default\". Pick the game's name now: stored grants, limits and audit events belong to it")
	if v.Ingress.Enabled {
		fix(len(v.Ingress.TLS) == 0, "ingress.tls", "is empty, so the Ingress serves plain HTTP unless something in front ends TLS")
		match := false
		for _, h := range v.Ingress.Hosts {
			match = match || (ok && h.Host == pub.Hostname())
		}
		fix(ok && !match, "ingress.hosts", "does not include the host of config.publicURL")
	}
	fix(v.Ingress.Enabled && c.ClientIPHeader == "", "config.clientIPHeader", "is empty behind an Ingress, so every player shares one address and one registration limit. Name a header the proxy overwrites")
	review(!v.Ingress.Enabled && c.ClientIPHeader == "", "config.clientIPHeader", "is empty and the chart's Ingress is off. If another proxy is in front, name a header that it overwrites, or every player shares one address and one registration limit")

	// State
	replicas := v.ReplicaCount
	if v.Autoscaling.Enabled {
		replicas = v.Autoscaling.MinReplicas
	}
	several := replicas > 1 || v.Autoscaling.Enabled
	fix(c.RedisAddr == "" && several, "config.redisAddr", "is empty with more than one replica, so each pod counts limits, caps and stops alone: a player gets every cap once per pod, and a stop reaches one pod only")
	fix(c.RedisAddr == "" && !several, "config.redisAddr", "is empty, so limits, caps, kill switches and the replay check live in each pod and are lost on restart")
	review(c.RedisAddr != "" && !c.RedisTLS, "config.redisTLS", "is off, so the Redis password and every player's limits cross the network unencrypted")
	review(replicas < 2, "replicaCount", "is below 2: a node failure or an upgrade problem takes the gateway down")

	// Secrets and identity
	fix(v.ExistingSecret == "", "existingSecret", "is empty. The chart needs a Secret with signing-secret (add admin-secret and postgres-url)")
	fix(v.Manifest == "" && v.ManifestMap == "", "existingManifestConfigMap", "is empty and so is manifest. The chart needs one of them for the first start (or --set-file manifest=...)")
	review(v.KeyFilesSecret == "", "keyFilesSecret", "is empty, so rotating the studio or admin key needs a restart")
	for _, a := range c.ExtraArgs {
		name, val, _ := strings.Cut(strings.TrimLeft(a, "-"), "=")
		on := val != "false"
		fix(name == "dev-auth" && on, "config.extraArgs", "has --dev-auth: anyone can act as any player")
		fix(name == "oidc-allow-insecure-http" && on, "config.extraArgs", "has --oidc-allow-insecure-http, which is for local testing")
	}
	if v.OIDC.Issuer != "" {
		fix(!strings.HasPrefix(v.OIDC.Issuer, "https://"), "oidc.issuer", "must be an https:// address")
		if iss, err := url.Parse(v.OIDC.Issuer); err == nil {
			fix(placeholder(iss.Hostname()), "oidc.issuer", "is still the example address")
		}
		review(!v.OIDC.BackchannelLogout, "oidc.backchannelLogout", "is off: disabling an account at the identity provider leaves its agents working")
	}

	// Exposure
	review(c.MaxScope != "coach", "config.maxScope", "is not \"coach\". Start a first pilot read only, then raise it")
	review(!v.NetworkPolicy.Enabled, "networkPolicy.enabled", "is off: any pod can reach the gateway")
	if v.NetworkPolicy.Enabled {
		review(len(v.NetworkPolicy.IngressFrom) == 0, "networkPolicy.ingressFrom", "is empty, which allows any source")
		review(len(v.NetworkPolicy.EgressTo) == 0, "networkPolicy.egressTo", "is empty, which allows all outgoing traffic")
	}

	// Watching it
	review(!v.ServiceMonitor.Enabled, "serviceMonitor.enabled", "is off. Make sure something else scrapes the ops port, or the alerts never fire")
	review(c.AuditRetention == "0" || c.AuditRetention == "0s" || c.AuditRetention == "0h", "config.auditRetention", "keeps audit events for ever, so the table never stops growing")
	review(v.Image.Tag == "latest", "image.tag", "is \"latest\", so a restarted pod may run another version. Pin a release")
	if v.OTel.Endpoint != "" {
		review(v.OTel.TrustTraceparent, "otel.trustTraceparent", "is on: any agent can force its calls to be traced unless you run every caller")
		ratio, err := strconv.ParseFloat(v.OTel.SamplerArg, 64)
		all := v.OTel.Sampler == "always_on" || (strings.HasSuffix(v.OTel.Sampler, "traceidratio") && (err != nil || ratio > 0.1))
		review(all, "otel.sampler", "keeps more than 10% of traces. Use traceidratio with 0.01 to 0.1")
	}
	return out
}

func placeholder(host string) bool {
	for _, d := range []string{"example.com", "example.org", "example.net"} {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}
