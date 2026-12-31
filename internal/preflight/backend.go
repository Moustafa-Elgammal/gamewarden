package preflight

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
	"github.com/Moustafa-Elgammal/gamewarden/pkg/agentsig"
)

// Backend is a game backend and what the gateway would sign its calls with.
type Backend struct {
	URL, KeyID, Player, ReadPath string // ReadPath is a GET path that needs no arguments
	Secret                       []byte
	Client                       *http.Client // nil: NewClient(false)
}

// BackendCheck is one named, independent assertion. Run returns nil when it holds.
type BackendCheck struct {
	Name string
	Run  func(context.Context) error
}

// send makes one GET of ReadPath. edit changes the request after signing, to model tampering.
func (b Backend) send(ctx context.Context, idem string, at time.Time, secret []byte, edit func(*http.Request)) (int, []byte, error) {
	req, err := request(ctx, http.MethodGet, strings.TrimRight(b.URL, "/")+b.ReadPath, "")
	if err != nil {
		return 0, nil, err
	}
	agentsig.Sign(req, b.KeyID, secret, b.Player, idem, nil, at)
	if edit != nil {
		edit(req)
	}
	hc := b.Client
	if hc == nil {
		hc = NewClient(false)
	}
	return do(hc, req)
}

func newIdem() string { return "preflight-" + rand.Text() }

// BackendChecks is shared with test/conformance. Every request is a GET of b.ReadPath.
func BackendChecks(b Backend) []BackendCheck {
	refusal := func(name string, at func() time.Time, secret []byte, edit func(*http.Request)) BackendCheck {
		return BackendCheck{name, func(ctx context.Context) error {
			code, _, err := b.send(ctx, newIdem(), at(), secret, edit)
			if err != nil {
				return err
			}
			if code != http.StatusBadRequest && code != http.StatusUnauthorized && code != http.StatusForbidden {
				return fmt.Errorf("the backend answered %d, want 400, 401 or 403", code)
			}
			return nil
		}}
	}
	shifted := func(d time.Duration) func() time.Time { return func() time.Time { return time.Now().Add(d) } }
	return []BackendCheck{
		{"a correctly signed request is accepted", func(ctx context.Context) error {
			code, _, err := b.send(ctx, newIdem(), time.Now(), b.Secret, nil)
			if err != nil {
				return err
			}
			if code < 200 || code > 299 {
				return fmt.Errorf("the backend answered %d to a valid request, want 2xx (wrong key, secret or path?)", code)
			}
			return nil
		}},
		refusal("a request with no signature is refused", time.Now, b.Secret, func(r *http.Request) {
			for _, h := range []string{agentsig.HeaderKeyID, agentsig.HeaderTimestamp, agentsig.HeaderPlayer, agentsig.HeaderIdempotency, agentsig.HeaderSignature} {
				r.Header.Del(h)
			}
		}),
		refusal("a request signed with the wrong secret is refused", time.Now, []byte("not-the-secret"), nil),
		refusal("a request with an old timestamp is refused", shifted(-time.Hour), b.Secret, nil),
		refusal("a request with a timestamp far in the future is refused", shifted(time.Hour), b.Secret, nil),
		// The path stays a real route, so a 404 cannot hide a backend that skips the check.
		refusal("a request whose signed query was changed in transit is refused", time.Now, b.Secret, func(r *http.Request) {
			r.URL.RawQuery = "tampered=1"
		}),
		refusal("a request for a different player than the one signed is refused", time.Now, b.Secret, func(r *http.Request) {
			r.Header.Set(agentsig.HeaderPlayer, b.Player+"-other")
		}),
		refusal("a request with no player header is refused", time.Now, b.Secret, func(r *http.Request) {
			r.Header.Del(agentsig.HeaderPlayer)
		}),
	}
}

const checkRepeat = "a repeated idempotency key gives the same answer"

// repeat sends the same read twice with one idempotency key.
func (b Backend) repeat(ctx context.Context) error {
	idem := newIdem()
	code1, body1, err := b.send(ctx, idem, time.Now(), b.Secret, nil)
	if err != nil {
		return err
	}
	code2, body2, err := b.send(ctx, idem, time.Now(), b.Secret, nil)
	switch {
	case err != nil:
		return err
	case code1 != code2:
		return fmt.Errorf("the backend answered %d, then %d to the repeated request", code1, code2)
	case len(body1) > maxBody || len(body2) > maxBody:
		return errors.New("the answer is larger than 1 MiB, so it was not compared")
	case !bytes.Equal(body1, body2):
		return errors.New("the two answers differ. The player's state may have changed between them")
	}
	return nil
}

const remedyRepeat = "test one action by hand: send it twice with one idempotency key, and see that it happened once. A read cannot prove that"

func (r *runner) backend(m *manifest.Manifest) {
	const area = "backend"
	b := Backend{
		URL: r.o.BackendURL, KeyID: r.o.KeyID, Player: r.o.Player, Secret: r.o.SigningSecret,
		Client: newClient(r.o.BackendAllowPrivate, r.roots),
	}
	names := []string{}
	for _, c := range BackendChecks(b) {
		names = append(names, c.Name)
	}
	names = append(names, checkRepeat)

	var missing []string
	if r.o.BackendURL == "" {
		missing = append(missing, "--backend-url is missing")
	}
	if len(r.o.SigningSecret) == 0 {
		missing = append(missing, "GAMEWARDEN_SIGNING_SECRET is missing")
	}
	if m == nil {
		missing = append(missing, "the manifest did not load")
	} else if path, why := readPath(m, r.o.ReadTool); why != "" {
		missing = append(missing, why)
	} else {
		b.ReadPath = path
	}
	_, problem := parseAddress(r.o.BackendURL)
	switch why := strings.Join(missing, ", "); {
	case r.o.BackendURL == "":
		r.skip(area, names, why, "give what is missing, or run test/conformance against the backend")
		return
	case why != "":
		r.blocked(area, names, why, "give what is missing. A secret must be in the environment of this command, also inside a container")
		return
	case problem != "":
		r.blocked(area, names, "--backend-url cannot be used: "+problem, "give the address as the gateway has it")
		return
	case r.late(area, names...):
		return
	}

	checks := BackendChecks(b)
	first := checks[0].Run(r.ctx)
	var none noAnswer
	switch {
	case errors.Is(first, errBlocked):
		r.blocked(area, names, first.Error()+", and --backend-allow-private is not set",
			"add --backend-allow-private if the backend is meant to be there. The gateway then needs the flag too")
		return
	case errors.As(first, &none):
		r.add(area, names[0], Fix, first.Error(), "check --backend-url, and that the backend runs and can be reached from here")
		r.skip(area, names[1:], "the backend gave no answer", "repair the connection first")
		return
	case first != nil:
		r.add(area, names[0], Fix, first.Error(), "check --key-id, GAMEWARDEN_SIGNING_SECRET, the read tool's path and the backend's clock")
	default:
		r.pass(area, names[0], "")
	}
	for _, c := range checks[1:] {
		if r.late(area, c.Name) {
			continue
		}
		switch err := c.Run(r.ctx); {
		case err != nil:
			r.add(area, c.Name, Fix, err.Error(), "verify the signature as docs/PROTOCOL.md describes, before anything else in the request is used")
		case first != nil:
			// A backend that refuses everything looks safe.
			r.add(area, c.Name, Review, "it was refused, but so was a valid request, so this proves nothing", "repair the valid request first")
		default:
			r.pass(area, c.Name, "")
		}
	}
	if first != nil {
		r.skip(area, []string{checkRepeat}, "a valid request is not accepted", "repair the valid request first")
		return
	}
	if r.late(area, checkRepeat) {
		return
	}
	if err := b.repeat(r.ctx); err != nil {
		status := Review
		if errors.As(err, &none) {
			status = Fix // it ran and got no answer
		}
		r.add(area, checkRepeat, status, err.Error(), "a repeated key must return the stored result. Also "+remedyRepeat)
		return
	}
	r.pass(area, checkRepeat, remedyRepeat)
}

// isGet reports whether t is a tool that preflight may call: it reads, with GET, over HTTP.
func isGet(t core.Tool) bool {
	return t.Tier == core.TierRead && t.HTTP.Method == http.MethodGet && t.Backend != core.BackendRelay
}

// readPath picks the path for the backend checks. why says what is missing when there is none.
func readPath(m *manifest.Manifest, name string) (path, why string) {
	for _, t := range m.Tools {
		if (name != "" && t.Name != name) || !isGet(t) {
			continue
		}
		free := !strings.Contains(t.HTTP.URL, "{")
		for _, p := range t.Params {
			free = free && p.Optional
		}
		if free {
			return t.HTTP.URL, ""
		}
	}
	if name != "" {
		return "", "--read-tool does not name a read tool with method GET that needs no arguments"
	}
	return "", "the manifest has no read tool with method GET that needs no arguments"
}
