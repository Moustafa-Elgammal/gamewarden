package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/redis/go-redis/v9"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/preflight"
)

// runPreflight checks a running setup and returns the exit code: 0 when nothing is fix, 1 when
// something is, 2 for wrong usage.
func runPreflight(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("preflight", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // its messages repeat the value that they complain about
	var (
		backendURL   = fs.String("backend-url", "", "base URL of the game backend. Without it the backend checks do not run")
		allowPrivate = fs.Bool("backend-allow-private", false, "allow a loopback or private backend address")
		keyID        = fs.String("key-id", "dev-1", "key id for signed backend calls (secret: GAMEWARDEN_SIGNING_SECRET)")
		player       = fs.String("player", "preflight", "test player id sent to the backend")
		readTool     = fs.String("read-tool", "", "the tool used for backend calls. It must have tier read and method GET, and need no arguments (default: the first such tool)")
		publicURL    = fs.String("public-url", "", "the gateway's public address. Without it the gateway checks do not run")
		maxScope     = fs.String("max-scope", "coach", "the most the gateway should offer: coach or operator")
		oidcIssuer   = fs.String("oidc-issuer", "", "OIDC issuer URL of the identity provider. Without it the identity checks do not run")
		oidcAlgs     = fs.String("oidc-algs", "RS256,ES256", "ID token signature algorithms that the gateway accepts")
		redisAddr    = fs.String("redis-addr", "", "Redis address, host:port. Without it the Redis checks do not run")
		redisUser    = fs.String("redis-username", "", "Redis ACL user. The password comes from GAMEWARDEN_REDIS_PASSWORD")
		redisTLS     = fs.Bool("redis-tls", false, "connect to Redis over TLS (1.2 or later) and check its certificate")
		redisCA      = fs.String("redis-tls-ca-file", "", "PEM file with the CA that signed Redis's certificate (default: the system's CAs)")
		replicas     = fs.Int("replicas", 0, "how many gateway replicas will run (0: not told)")
		clientIPHdr  = fs.String("client-ip-header", "", "what the gateway's flag of the same name is set to")
		timeout      = fs.Duration("timeout", 60*time.Second, "for the whole run")
	)
	usage := func(why string) int {
		_, _ = fmt.Fprintln(stderr, "gwctl preflight:", why)
		return 2
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = fmt.Fprintln(stderr, "usage: gwctl preflight [flags] <manifest.yaml|manifest.json>")
			fs.SetOutput(stderr)
			fs.PrintDefaults()
			return 0
		}
		return usage(flagProblem(fs, err))
	}
	if fs.NArg() != 1 {
		return usage("give one manifest, after the flags")
	}
	if *timeout <= 0 {
		return usage("--timeout must be positive")
	}
	o := preflight.Options{
		Manifest: fs.Arg(0), BackendURL: *backendURL, BackendAllowPrivate: *allowPrivate, KeyID: *keyID, Player: *player,
		ReadTool: *readTool, PublicURL: *publicURL, MaxScope: core.Scope(*maxScope), OIDCIssuer: *oidcIssuer, OIDCAlgs: *oidcAlgs,
		RedisAddr: *redisAddr, RedisUsername: *redisUser, RedisTLS: *redisTLS, RedisTLSCAFile: *redisCA,
		Replicas: *replicas, ClientIPHeader: *clientIPHdr, Timeout: *timeout,
		SigningSecret: []byte(os.Getenv("GAMEWARDEN_SIGNING_SECRET")), RedisPassword: os.Getenv("GAMEWARDEN_REDIS_PASSWORD"),
	}
	if err := o.Validate(); err != nil {
		return usage(err.Error())
	}

	// Both libraries write to stderr by themselves. The Redis client names addresses, and net/http
	// quotes what a server sends without being asked, which it says only to the standard logger.
	log.SetOutput(io.Discard)
	redis.SetLogger(quiet{})
	count, notRun := map[preflight.Status]int{}, 0
	found := preflight.Run(context.Background(), o)
	for i, f := range found {
		count[f.Status]++
		if f.NotRun {
			notRun++
		}
		_, _ = fmt.Fprintf(stdout, "%-6s  %-8s  %s\n", f.Status, f.Area, f.Check)
		if i+1 < len(found) && found[i+1].Area == f.Area && found[i+1].Detail == f.Detail && found[i+1].Remedy == f.Remedy {
			continue // several checks in a row did not run for one reason: say it once
		}
		if f.Detail != "" {
			_, _ = fmt.Fprintf(stdout, "%18s%s\n", "", plain(f.Detail))
		}
		if f.Remedy != "" {
			_, _ = fmt.Fprintf(stdout, "%18s-> %s\n", "", f.Remedy)
		}
	}
	_, _ = fmt.Fprintf(stdout, "%d pass, %d fix, %d review. %d of %d checks did not run\n",
		count[preflight.Pass], count[preflight.Fix], count[preflight.Review], notRun, len(found))
	if count[preflight.Fix] > 0 {
		return 1
	}
	return 0
}

var (
	badValue = regexp.MustCompile(` for (?:flag )?-([a-z-]+): (?:parse error|value out of range)$`)
	badName  = regexp.MustCompile(`^flag (provided but not defined|needs an argument): -([a-z0-9-]+)$`)
)

// flagProblem says what is wrong with the flags without repeating a value: it could be a secret
// that was put in the wrong place.
func flagProblem(fs *flag.FlagSet, err error) string {
	help := ". Run gwctl " + fs.Name() + " -h for the flags"
	if m := badValue.FindStringSubmatch(err.Error()); m != nil {
		if f := fs.Lookup(m[1]); f != nil {
			return "the value of --" + f.Name + " cannot be read" + help
		}
	}
	if m := badName.FindStringSubmatch(err.Error()); m != nil {
		if m[1] == "needs an argument" {
			return "--" + m[2] + " needs a value" + help
		}
		return "unknown flag --" + m[2] + help
	}
	return "unknown flag or flag that cannot be read" + help
}

// plain replaces what could change how a terminal shows the text: control characters, C1 too, and
// characters that turn its direction.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, s)
}

type quiet struct{}

func (quiet) Printf(context.Context, string, ...any) {}
