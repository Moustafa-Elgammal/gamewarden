// Package preflight checks a studio's running setup from outside, before its first pilot: the
// manifest, the game backend, the gateway's public address, the identity provider and Redis.
//
// It only reads. The backend gets GET requests for one read tool, the gateway gets requests for
// public metadata and POST /mcp without a token, and Redis gets PING and INFO. Findings never hold
// a secret, a response body or the value of a setting.
package preflight

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"strings"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/auth/oidc"
	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
)

// Status is the outcome of one check.
type Status string

const (
	Pass   Status = "pass"
	Fix    Status = "fix"    // must be repaired before a pilot
	Review Status = "review" // a person must look, or the check could not run
)

// Finding is one check and what came of it.
type Finding struct {
	Area   string // "manifest", "backend", "gateway", "identity", "redis", "settings"
	Check  string // what was checked, one sentence
	Status Status
	Detail string // what was seen. Never a secret, a body or a full address
	Remedy string // what to do. Set unless Status is Pass
	NotRun bool   // nothing was checked. Never with Pass
}

// Options are the flags of gwctl preflight, plus the two secrets from the environment.
type Options struct {
	Manifest            string // path of the manifest file
	BackendURL          string
	BackendAllowPrivate bool
	KeyID               string // default "dev-1"
	Player              string // default "preflight"
	ReadTool            string // default: the first tool that can be read without arguments
	PublicURL           string
	MaxScope            core.Scope // default coach
	OIDCIssuer          string
	OIDCAlgs            string // default RS256,ES256
	RedisAddr           string
	RedisUsername       string
	RedisTLS            bool
	RedisTLSCAFile      string
	Replicas            int // 0: not told
	ClientIPHeader      string
	Timeout             time.Duration // for the whole run. 0: only the context's own

	SigningSecret []byte
	RedisPassword string
}

func (o Options) withDefaults() Options {
	if o.KeyID == "" {
		o.KeyID = "dev-1"
	}
	if o.Player == "" {
		o.Player = "preflight"
	}
	if o.MaxScope == "" {
		o.MaxScope = core.ScopeCoach
	}
	return o
}

// Validate reports wrong usage: values that no run could use. The error names the flag and never
// repeats its value.
func (o Options) Validate() error {
	o = o.withDefaults()
	switch {
	case !o.MaxScope.Valid():
		return errors.New("--max-scope must be coach or operator")
	case o.Replicas < 0:
		return errors.New("--replicas must not be negative")
	case o.Timeout < 0:
		return errors.New("--timeout must be positive")
	case !headerSafe(o.KeyID):
		return errors.New("--key-id must be 1 to 100 printable characters without spaces")
	case !headerSafe(o.Player):
		return errors.New("--player must be 1 to 100 printable characters without spaces")
	}
	if _, err := oidc.ParseAlgs(o.OIDCAlgs); err != nil {
		return errors.New("--oidc-algs takes asymmetric algorithms only, such as RS256,ES256")
	}
	if o.ReadTool == "" {
		return nil
	}
	m, err := manifest.LoadFile(o.Manifest)
	if err != nil {
		return nil //nolint:nilerr // Run reports the broken manifest as a finding
	}
	for _, t := range m.Tools {
		if t.Name == o.ReadTool {
			if !isGet(t) {
				return errors.New("--read-tool must name a tool with tier read and method GET")
			}
			return nil
		}
	}
	return errors.New("--read-tool names no tool of the manifest")
}

// headerSafe accepts what the gateway signs as an identifier, a little shorter: one check makes
// the player id longer.
func headerSafe(s string) bool {
	if s == "" || len(s) > 100 {
		return false
	}
	for i := range len(s) {
		if s[i] <= 0x20 || s[i] >= 0x7f {
			return false
		}
	}
	return true
}

// Run does every check that o allows, in a fixed order. It never returns early: a check that could
// not run is a finding with NotRun that says what was missing. It is Review, except the first one of
// an area whose address was given: that is Fix, so that what was asked for and did not run is never a
// good result.
func Run(ctx context.Context, o Options) []Finding { return run(ctx, o, nil) }

// run takes the certificates to trust for https, nil for the system's. Tests set them.
func run(ctx context.Context, o Options, roots *x509.CertPool) []Finding {
	if o.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, o.Timeout)
		defer cancel()
	}
	r := &runner{ctx: ctx, o: o.withDefaults(), roots: roots}
	m := r.manifest()
	r.backend(m)
	r.gateway()
	r.identity()
	r.redis()
	r.settings()
	return r.out
}

type runner struct {
	ctx   context.Context
	o     Options
	roots *x509.CertPool
	out   []Finding

	redisAnswers bool // PING passed
}

func (r *runner) add(area, check string, s Status, detail, remedy string) {
	r.out = append(r.out, Finding{Area: area, Check: check, Status: s, Detail: detail, Remedy: remedy})
}

func (r *runner) pass(area, check, detail string) { r.add(area, check, Pass, detail, "") }

// skip reports checks that did not run because nobody asked for them, or because of something that
// another finding already reports.
func (r *runner) skip(area string, checks []string, why, remedy string) {
	for _, c := range checks {
		r.out = append(r.out, Finding{Area: area, Check: c, Status: Review, Detail: "not run: " + why, Remedy: remedy, NotRun: true})
	}
}

// blocked reports checks that were asked for and could not run. The first of them is Fix.
func (r *runner) blocked(area string, checks []string, why, remedy string) {
	first := len(r.out)
	r.skip(area, checks, why, remedy)
	r.out[first].Status = Fix
}

// late reports checks as not run when the time for the whole run is over.
func (r *runner) late(area string, checks ...string) bool {
	if r.ctx.Err() == nil {
		return false
	}
	const why, remedy = "the time for the whole run was over", "run it again with a longer --timeout"
	for _, f := range r.out {
		if f.Area == area && f.Status == Fix {
			r.skip(area, checks, why, remedy)
			return true
		}
	}
	r.blocked(area, checks, why, remedy)
	return true
}

const (
	checkManifestValid = "the manifest loads and is valid"
	checkManifestRead  = "the manifest has a read tool"
)

func (r *runner) manifest() *manifest.Manifest {
	const area = "manifest"
	m, err := manifest.LoadFile(r.o.Manifest)
	if err != nil {
		detail := "it is not valid"
		var pe *fs.PathError
		if errors.As(err, &pe) {
			detail = "the file cannot be read"
		}
		r.add(area, checkManifestValid, Fix, detail, "run gwctl validate <manifest>: it lists every problem")
		r.skip(area, []string{checkManifestRead}, "the manifest did not load", "repair the manifest")
		return nil
	}
	r.pass(area, checkManifestValid, fmt.Sprintf("tools: %d", len(m.Tools)))
	n := 0
	for _, t := range m.Tools {
		if t.Tier == core.TierRead {
			n++
		}
	}
	if n == 0 {
		r.add(area, checkManifestRead, Fix, "no tool has tier read", "add one: a first pilot is read only, so agents would see no tool at all")
	} else {
		r.pass(area, checkManifestRead, fmt.Sprintf("%d of %d tools", n, len(m.Tools)))
	}
	return m
}

const (
	checkReplicas = "several replicas share one Redis"
	checkClientIP = "the gateway knows each client's address"
)

func (r *runner) settings() {
	const area = "settings"
	switch {
	case r.o.Replicas == 0:
		r.skip(area, []string{checkReplicas}, "--replicas is missing", "give the number of gateway replicas that will run")
	case r.o.Replicas > 1 && r.o.RedisAddr == "":
		r.add(area, checkReplicas, Fix, "more than one replica and no --redis-addr",
			"set --redis-addr on every replica: without it each one counts limits, caps and stops alone")
	case r.o.Replicas == 1:
		r.pass(area, checkReplicas, "one replica, so there is nothing to share")
	case !r.redisAnswers:
		r.skip(area, []string{checkReplicas}, "Redis did not answer PING", "repair the connection to Redis first")
	default:
		r.pass(area, checkReplicas, "")
	}

	pub, problem := parseAddress(r.o.PublicURL)
	switch {
	case r.o.PublicURL == "":
		r.skip(area, []string{checkClientIP}, "--public-url is missing", "give --public-url and --client-ip-header as the gateway has them")
	case problem != "" || pub.Scheme != "https":
		r.skip(area, []string{checkClientIP}, "the public address is not a usable https address", "repair --public-url first")
	case r.o.ClientIPHeader == "":
		r.add(area, checkClientIP, Review, "--client-ip-header is not set, so all players behind one proxy share one registration limit",
			"name the header that the proxy overwrites, or make sure that no proxy is in front")
	default:
		r.add(area, checkClientIP, Review, "a header is named. Whether the proxy overwrites it cannot be seen from outside",
			"look at the proxy's configuration. The gateway takes the first address in the header. If the proxy only appends, as many do with X-Forwarded-For, a caller chooses that address and has no limit")
	}
}

// parseAddress reads an http or https base address without a query. problem says what is wrong
// with it, without quoting it.
func parseAddress(raw string) (u *url.URL, problem string) {
	u, err := url.Parse(raw)
	switch {
	case err != nil, u.Hostname() == "", u.Scheme != "https" && u.Scheme != "http":
		return nil, "it is not an http or https address with a host"
	case u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#"):
		return nil, "it has a query or a fragment"
	}
	return u, ""
}
