// Command portal serves the studio portal: staff sign in and manage their games' gateways.
// It keeps its own Postgres database and holds every game's admin key, so run it on a private
// network.
package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Moustafa-Elgammal/gamewarden/internal/auth/oidc"
	"github.com/Moustafa-Elgammal/gamewarden/internal/bodylimit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/obs"
	"github.com/Moustafa-Elgammal/gamewarden/internal/portal"
	"github.com/Moustafa-Elgammal/gamewarden/internal/portal/pgstore"
)

var version = "dev"

// minSetupCode is long enough that the code cannot be guessed over the network.
const minSetupCode = 24

type options struct {
	addr, opsAddr, publicURL          string
	issuer, clientID, loginClaim      string
	scopes, algs                      string
	insecureHTTP, publicClient        bool
	allowHTTPGateways, local          bool
	resetFor                          string
	startupWait                       time.Duration
	reseal                            bool
	acceptUnreadable                  int
	postgresURL, secret, clientSecret string
	secondSecret                      string
	setupCode, webDir                 string
}

// problems lists everything wrong with the settings, so one start shows them all.
func (o options) problems() error {
	var out []error
	need := func(ok bool, msg string) {
		if !ok {
			out = append(out, errors.New(msg))
		}
	}
	need(o.postgresURL != "", "GAMEWARDEN_PORTAL_POSTGRES_URL is required")
	need(len(o.secret) >= portal.MinSecret, "GAMEWARDEN_PORTAL_SECRET is required, at least 32 random bytes (for example: openssl rand -base64 48)")
	need(o.secondSecret == "" || len(o.secondSecret) >= portal.MinSecret, "GAMEWARDEN_PORTAL_SECOND_SECRET must have at least 32 random bytes, or leave it out")
	need(o.secondSecret == "" || o.secondSecret != o.secret, "GAMEWARDEN_PORTAL_SECOND_SECRET must differ from GAMEWARDEN_PORTAL_SECRET")
	need(o.acceptUnreadable == 0 || (o.reseal && o.acceptUnreadable > 0), "--accept-unreadable needs --reseal, and the number of values that --reseal listed")
	if o.reseal { // it serves nothing, so the rest does not matter
		return errors.Join(out...)
	}
	need(o.opsAddr == "" || o.opsAddr != o.addr, "--ops-addr must differ from --addr, because everybody who reaches the pages would read the metrics")
	need(o.publicURL != "", "--public-url is required, the address staff open")
	need(o.publicURL == "" || safeURL(o.publicURL), "--public-url must be an https address, or http on a loopback address for development")
	need(o.issuer != "" || o.local, "set --oidc-issuer, or --local-accounts for a studio without an identity provider")
	need(o.issuer != "" || o.clientID == "", "--oidc-client-id needs --oidc-issuer")
	need(o.issuer == "" || o.clientID != "", "--oidc-client-id is required with --oidc-issuer")
	need(o.issuer == "" || o.publicClient == (o.clientSecret == ""), "set GAMEWARDEN_PORTAL_OIDC_CLIENT_SECRET, or --oidc-public-client for a client without a secret, not both")
	need(o.setupCode == "" || len(o.setupCode) >= minSetupCode, fmt.Sprintf("GAMEWARDEN_PORTAL_SETUP_CODE must have at least %d characters", minSetupCode))
	return errors.Join(out...)
}

// safeURL refuses to send passwords and session cookies in clear text over a network.
func safeURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return u.Scheme == "https" || (u.Scheme == "http" && (u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())))
}

func main() {
	addr := flag.String("addr", "127.0.0.1:8090", "listen address")
	opsAddr := flag.String("ops-addr", "127.0.0.1:9091", "listen address for /healthz, /readyz and /metrics. Keep it off public networks (empty disables)")
	publicURL := flag.String("public-url", "", "address staff open in the browser, https in production")
	issuer := flag.String("oidc-issuer", "", "issuer URL of the studio's identity provider")
	clientID := flag.String("oidc-client-id", "", "client id registered at the identity provider")
	publicClient := flag.Bool("oidc-public-client", false, "the client is registered without a secret")
	loginClaim := flag.String("oidc-login-claim", "email", "ID token claim shown as the person's name; accounts are matched by issuer and subject, never by this")
	scopes := flag.String("oidc-scopes", "openid email", "scopes to request")
	algs := flag.String("oidc-algs", "RS256,ES256", "accepted ID token signature algorithms")
	insecureHTTP := flag.Bool("oidc-allow-insecure-http", false, "allow http for a loopback identity provider and callback; dev only")
	local := flag.Bool("local-accounts", false, "allow accounts with a password and an authenticator app, next to the identity provider or without one")
	resetFor := flag.String("reset-link", "", "print a link that resets the password and second factor of the local account with this email, and exit; for when no admin can sign in")
	reseal := flag.Bool("reseal", false, "encrypt every stored key and authenticator secret with GAMEWARDEN_PORTAL_SECRET, let no other secret write from then on, and exit; it reads what GAMEWARDEN_PORTAL_SECOND_SECRET wrote. See the runbook")
	acceptUnreadable := flag.Int("accept-unreadable", 0, "with --reseal: go on although this many stored values open with neither secret, when their secret is lost for good; they stay as they are. --reseal alone says how many there are. See the runbook")
	allowHTTPGateways := flag.Bool("allow-http-gateways", false, "allow http addresses for gateways on a private network")
	startupWait := flag.Duration("startup-wait", 30*time.Second, "how long to retry Postgres at startup")
	webDir := flag.String("web-dir", "", "directory with the built web pages (web/portal/dist); the image sets it, empty serves the API only")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	o := options{acceptUnreadable: *acceptUnreadable, opsAddr: *opsAddr, reseal: *reseal, local: *local, resetFor: *resetFor, webDir: *webDir, addr: *addr, publicURL: *publicURL, issuer: *issuer, clientID: *clientID, publicClient: *publicClient, loginClaim: *loginClaim, scopes: *scopes, algs: *algs, insecureHTTP: *insecureHTTP, allowHTTPGateways: *allowHTTPGateways, startupWait: *startupWait}
	o.postgresURL = os.Getenv("GAMEWARDEN_PORTAL_POSTGRES_URL")
	o.secret = os.Getenv("GAMEWARDEN_PORTAL_SECRET")
	o.secondSecret = os.Getenv("GAMEWARDEN_PORTAL_SECOND_SECRET")
	o.clientSecret = os.Getenv("GAMEWARDEN_PORTAL_OIDC_CLIENT_SECRET")
	o.setupCode = os.Getenv("GAMEWARDEN_PORTAL_SETUP_CODE")

	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, o, log); err != nil {
		log.Error("portal", "err", err)
		os.Exit(1) //nolint:gocritic // nothing is left to clean up
	}
}

func run(ctx context.Context, o options, log *slog.Logger) error {
	if err := o.problems(); err != nil {
		return fmt.Errorf("configuration:\n%w", err)
	}
	pool, err := pgxpool.New(ctx, o.postgresURL)
	if err != nil {
		return errors.New("GAMEWARDEN_PORTAL_POSTGRES_URL is not a usable address") // err could quote the password
	}
	defer pool.Close()
	store := pgstore.New(pool)
	if err := migrate(ctx, store, o.startupWait, log); err != nil {
		return fmt.Errorf("postgres: %w", err)
	}
	vault, err := portal.NewVault([]byte(o.secret), []byte(o.secondSecret))
	if err != nil {
		return err
	}
	if o.reseal {
		return reseal(ctx, store, vault, o.acceptUnreadable, os.Stdout)
	}
	if o.resetFor != "" {
		return printReset(ctx, store, o)
	}
	var way portal.SignIn
	if o.issuer != "" {
		if way, err = signIn(ctx, o); err != nil {
			return fmt.Errorf("sign-in: %w", err)
		}
	}
	mux := http.NewServeMux()
	reg := obs.NewRegistry()
	obs.RegisterRuntime(reg)
	obs.RegisterPgxPool(reg, func() obs.PoolStats {
		st := pool.Stat()
		return obs.PoolStats{Acquired: st.AcquiredConns(), Idle: st.IdleConns(), Total: st.TotalConns(), Max: st.MaxConns(),
			AcquireCount: st.AcquireCount(), EmptyAcquireCount: st.EmptyAcquireCount(), CanceledAcquireCount: st.CanceledAcquireCount(), AcquireDuration: st.AcquireDuration()}
	})
	metrics := portal.NewMetrics(reg)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		pctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := pool.Ping(pctx); err != nil {
			http.Error(w, "postgres", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ok\n"))
	})
	var web fs.FS
	if o.webDir != "" {
		web = os.DirFS(o.webDir)
		if _, err := fs.Stat(web, "index.html"); err != nil {
			return fmt.Errorf("--web-dir: %w", err)
		}
	}
	mux.Handle("/", portal.Handler(portal.Config{Store: store, SignIn: way, Issuer: o.issuer, Local: o.local, Vault: vault, Gateways: portal.NewGateways(vault, time.Now),
		PublicURL: o.publicURL, SetupCode: o.setupCode, Web: web, AllowHTTPGateway: o.allowHTTPGateways, Metrics: metrics, Log: log}))
	srv := &http.Server{Addr: o.addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 40 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: bodylimit.MaxHeader}

	go func() {
		tick := time.NewTicker(time.Hour)
		defer tick.Stop()
		for {
			sealed, err := portal.CheckSealed(ctx, store, vault, log)
			if sealed != nil {
				metrics.Sealed(sealed)
			}
			if err != nil && ctx.Err() == nil {
				log.Warn("sealed values", "err", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if err := store.Prune(ctx, time.Now()); err != nil {
					log.Warn("prune", "err", err)
				}
			}
		}
	}()
	served := make(chan error, 2)
	if o.opsAddr != "" {
		ops := &http.Server{Addr: o.opsAddr, Handler: obs.Ops(reg, obs.Check{Name: "postgres", Fn: func(ctx context.Context) error {
			if pool.Ping(ctx) != nil {
				return errors.New("no answer") // the reason could quote the address
			}
			return nil
		}}), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second, MaxHeaderBytes: bodylimit.MaxHeader}
		defer func() { _ = ops.Close() }()
		go func() { served <- fmt.Errorf("--ops-addr: %w", ops.ListenAndServe()) }()
	}
	go func() { served <- srv.ListenAndServe() }()
	log.Info("portal listening", "addr", o.addr, "ops_addr", o.opsAddr, "public_url", o.publicURL, "version", version, "setup_code", o.setupCode != "", "sso", o.issuer != "", "local_accounts", o.local)
	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}
	// A change on its way to a gateway takes up to 25 seconds. The chart gives 40, and 5 of them are drainSeconds.
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 28*time.Second)
	defer cancel()
	return srv.Shutdown(sctx)
}

// printReset is the way back in when the only admin lost the password or the phone. Whoever can run
// it has the database already.
func printReset(ctx context.Context, store portal.Store, o options) error {
	all, err := store.ListStaff(ctx)
	if err != nil {
		return err
	}
	for _, p := range all {
		if !p.Local() || p.Subject != strings.ToLower(strings.TrimSpace(o.resetFor)) {
			continue
		}
		if p.Disabled {
			return errors.New("--reset-link: this person is blocked")
		}
		link, expires, err := portal.NewReset(ctx, store, o.publicURL, p.ID, portal.Operator, time.Now())
		if err != nil {
			return err
		}
		if err := store.AppendLog(ctx, portal.LogEntry{Time: time.Now(), StaffID: portal.Operator, Login: portal.Operator, Action: "staff.reset_link", Detail: "for " + p.Login}); err != nil {
			return err
		}
		fmt.Printf("%s\nIt works once, until %s.\n", link, expires.UTC().Format(time.RFC3339))
		return nil
	}
	return errors.New("--reset-link: no local account has this email")
}

// migrate retries, because a database that starts together with the portal needs a moment.
func migrate(ctx context.Context, store *pgstore.Store, budget time.Duration, log *slog.Logger) error {
	deadline := time.Now().Add(budget)
	for {
		mctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := store.Migrate(mctx)
		cancel()
		if err == nil || time.Now().After(deadline) || ctx.Err() != nil {
			return err
		}
		log.Warn("postgres is not ready, trying again", "err", err)
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Second):
		}
	}
}

func signIn(ctx context.Context, o options) (portal.SignIn, error) {
	algs, err := oidc.ParseAlgs(o.algs)
	if err != nil {
		return nil, err
	}
	cfg := oidc.Config{Issuer: o.issuer, ClientID: o.clientID, ClientSecret: o.clientSecret,
		RedirectURL: strings.TrimRight(o.publicURL, "/") + portal.CallbackPath, Scopes: strings.Fields(strings.ReplaceAll(o.scopes, ",", " ")),
		PlayerClaim: o.loginClaim, SessionSecret: signInKey(o.secret), AllowInsecureHTTP: o.insecureHTTP}
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	v, err := oidc.NewGoOIDCVerifier(dctx, cfg, algs, nil, nil)
	if err != nil {
		return nil, err
	}
	return flows(cfg, v, o)
}

// signInKey is a key of its own, so the sign-in cookie and the vault never share one.
func signInKey(secret string) []byte {
	key := sha256.Sum256([]byte("gamewarden-portal-sign-in\x00" + secret))
	return key[:]
}

// flows makes one flow for each secret, so that a sign-in under way outlives a step of a replacement.
func flows(cfg oidc.Config, v oidc.Verifier, o options) (portal.SignIn, error) {
	cfg.SessionSecret = signInKey(o.secret)
	first, err := oidc.NewFlow(cfg, v, nil, nil)
	if err != nil {
		return nil, err // not first: a nil *oidc.Flow in the interface would not be nil
	}
	if o.secondSecret == "" {
		return first, nil
	}
	cfg.SessionSecret = signInKey(o.secondSecret)
	second, err := oidc.NewFlow(cfg, v, nil, nil)
	if err != nil {
		return nil, err
	}
	return portal.SignInPair(first, second), nil
}

// reseal is step 3 of replacing the secret (docs/RUNBOOK.md). Its error makes the command exit with 1.
func reseal(ctx context.Context, store portal.Store, vault *portal.Vault, accept int, out io.Writer) error {
	say := func(format string, a ...any) { _, _ = fmt.Fprintf(out, format+"\n", a...) }
	list, stored, err := portal.Unreadable(ctx, store, vault)
	if err != nil {
		return fmt.Errorf("--reseal: nothing was changed: %w", err)
	}
	inUse, err := store.WriteKey(ctx)
	if err != nil {
		return fmt.Errorf("--reseal: nothing was changed: %w", err)
	}
	for _, item := range list {
		say("unreadable: %s", item)
	}
	if n := len(list); n > 0 {
		say("%d of %d stored values open with neither secret given here.", n, stored)
		if inUse != "" && !vault.Has(inUse) {
			say("WARNING: the portal uses the secret of key %s, and neither secret given here is that one. If other replicas work, this command has the wrong secret.", inUse)
		} else if n == stored {
			say("WARNING: not one value opens. If other replicas work, this command has the wrong secret.")
		}
		if n != accept {
			say("If a secret is wrong or missing here, correct it and run this again.")
			say("If single values are damaged, enter the key of each game listed again, make a reset link for each person listed, and run this again.")
			say("Only if the secret is lost for good: --reseal --accept-unreadable=%d goes on without these values. It deletes nothing. From then on nothing can be stored with another secret than GAMEWARDEN_PORTAL_SECRET of this command, key %s.", n, vault.KeyID())
			return fmt.Errorf("--reseal: %w", portal.ErrUnreadable)
		}
		say("Going on without them, as --accept-unreadable=%d says. They stay as they are. From now on nothing can be stored with another secret than the one of key %s.", accept, vault.KeyID())
	}
	r, err := portal.Reseal(ctx, store, vault, accept)
	if errors.Is(err, portal.ErrUnreadable) {
		return fmt.Errorf("--reseal: %w. The values changed meanwhile, so run it again", err)
	}
	// Also after a failure or an interruption, because some of it may have happened.
	lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if r.Set {
		err = errors.Join(err, portal.LogReseal(lctx, store, vault, r, time.Now()))
	}
	say("key %s: %d encrypted again, %d now current, %d left, %d unreadable", vault.KeyID(), r.Changed, r.Current, r.Retry, len(r.Unreadable))
	if r.Set && len(r.Unreadable) > 0 {
		say("The unreadable values were not changed. Enter the key of each game listed again, and make a reset link for each person listed. If no admin can sign in, make the first one with --reset-link=EMAIL.")
		say("If their secret is found, set it as GAMEWARDEN_PORTAL_SECOND_SECRET and run --reseal: it opens whatever was not entered again.")
		say("If this was a mistake, go back now: run --reseal with the secret that the other replicas use as GAMEWARDEN_PORTAL_SECRET, and the one of this command as GAMEWARDEN_PORTAL_SECOND_SECRET. Until then they cannot store keys or accounts.")
	}
	if err != nil {
		return fmt.Errorf("--reseal stopped, run it again: %w", err)
	}
	if r.Retry > 0 || len(r.Unreadable) > accept {
		return errors.New("--reseal: something is left, run it again")
	}
	return nil
}
