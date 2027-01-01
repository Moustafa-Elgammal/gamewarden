package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/compare"
	"github.com/Moustafa-Elgammal/gamewarden/internal/preflight"
)

// headerSafe is what can be signed as a key id or a name.
var headerSafe = regexp.MustCompile(`^[!-~]{1,100}$`)

// runAgentPlayers asks a gateway who used an agent and writes the answer to a new file. Exit codes: 0, 1 when it did
// not work, 2 for wrong usage.
func runAgentPlayers(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("agent-players", flag.ContinueOnError)
	var (
		gatewayURL = fs.String("gateway-url", "", "the gateway's address: https, or http on loopback")
		from       = fs.String("from", "", "first day of the range, UTC, such as 2027-01-01")
		to         = fs.String("to", "", "last day of the range, UTC, included. At most 92 days in all")
		out        = fs.String("out", "", "the new file to write. A file that exists is never overwritten")
		keyID      = fs.String("key-id", "admin-1", "id of the admin key (secret: GAMEWARDEN_ADMIN_SECRET, or --admin-secret-file)")
		secretFile = fs.String("admin-secret-file", "", "file with the secret of the admin key. It counts before GAMEWARDEN_ADMIN_SECRET")
		actor      = fs.String("actor", "gwctl", "who asks. It is signed like the name of a member of staff")
		timeout    = fs.Duration("timeout", 2*time.Hour, "for the whole run. 20,000 players a day for 30 days took 3 minutes")
	)
	usage, code, done := parseFlags(fs, args, "gwctl agent-players --gateway-url URL --from DAY --to DAY --out FILE", stderr)
	if done {
		return code
	}
	now := time.Now().UTC()
	_, last, err := compare.ParseRange(*from, *to)
	switch {
	case !preflight.SecureAddress(*gatewayURL):
		return usage("--gateway-url must be an https address, or http on loopback, without a user, a query or a fragment")
	case err != nil:
		return usage("--from and --to: " + err.Error())
	case last.After(now):
		return usage("--to is in the future")
	case *out == "":
		return usage("--out is missing")
	case !headerSafe.MatchString(*keyID) || !headerSafe.MatchString(*actor):
		return usage("--key-id and --actor must be 1 to 100 printable characters without spaces")
	case *timeout <= 0:
		return usage("--timeout must be positive")
	}
	secret := os.Getenv("GAMEWARDEN_ADMIN_SECRET")
	if *secretFile != "" {
		raw, err := os.ReadFile(*secretFile)
		if err != nil {
			return usage("--admin-secret-file cannot be read")
		}
		secret = strings.TrimRight(string(raw), "\r\n")
	}
	if secret == "" {
		return usage("the secret of the admin key is missing. Set GAMEWARDEN_ADMIN_SECRET or give --admin-secret-file")
	}
	// Asked here too, so that nobody waits for a list that cannot be written.
	if dir, err := os.Stat(filepath.Dir(*out)); err != nil || !dir.IsDir() {
		return usage("--out is in a folder that does not exist")
	}
	if _, err := os.Lstat(*out); !errors.Is(err, os.ErrNotExist) {
		return usage("--out names a file that exists, or a place that cannot be used. Give a new name")
	}

	log.SetOutput(io.Discard) // net/http quotes there what a server sends without being asked
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	failed := func(err error) int {
		_, _ = fmt.Fprintln(stderr, "gwctl agent-players:", err)
		return 1
	}
	client := preflight.NewClient(true) // no proxy, no redirect
	client.Timeout = 30 * time.Second   // the gateway gives a query 20 seconds
	agents, err := compare.Source{URL: *gatewayURL, KeyID: *keyID, Actor: *actor, Secret: []byte(secret), Client: client,
		Now: time.Now, RetryWait: 2 * time.Second}.Fetch(ctx, *from, *to)
	if err != nil {
		return failed(err)
	}
	if err := agents.WriteFile(*out); err != nil {
		return failed(err)
	}
	_, _ = fmt.Fprintf(stdout, "%d players used an agent from %s to %s. The file holds their ids: delete it after use.\n",
		len(agents.Players), agents.Searched, agents.To)
	return 0
}

// parseFlags reads args. usage prints why something is wrong and returns 2. done: return code, there is
// nothing else to do.
func parseFlags(fs *flag.FlagSet, args []string, synopsis string, stderr io.Writer) (usage func(string) int, code int, done bool) {
	usage = func(why string) int {
		_, _ = fmt.Fprintf(stderr, "gwctl %s: %s\n", fs.Name(), why)
		return 2
	}
	fs.SetOutput(io.Discard) // its messages repeat the value that they complain about
	err := fs.Parse(args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		_, _ = fmt.Fprintln(stderr, "usage:", synopsis)
		fs.SetOutput(stderr)
		fs.PrintDefaults()
		return usage, 0, true
	case err != nil:
		return usage, usage(flagProblem(fs, err)), true
	case fs.NArg() != 0:
		return usage, usage("everything is given with flags. Run gwctl " + fs.Name() + " -h for them"), true
	}
	return usage, 0, false
}
