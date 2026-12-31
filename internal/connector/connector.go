// Package connector calls a studio's backend for a tool. Level 0 maps a tool onto
// an existing REST endpoint; every request is signed with pkg/agentsig.
package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/tracing"
	"github.com/Moustafa-Elgammal/gamewarden/pkg/agentsig"
)

// ErrNotSent marks an error from before anything went to the game: the action certainly did not
// happen. Every other error of a Connector means that the outcome is unknown, because the game may
// have acted. When a connector cannot tell, it must not use ErrNotSent.
var ErrNotSent = errors.New("nothing was sent to the game")

// Connector performs the backend call for a validated tool invocation. An error wraps ErrNotSent
// only when it is certain that nothing was sent.
type Connector interface {
	Call(ctx context.Context, p core.Principal, t core.Tool, args map[string]any, idem string) (core.Result, error)
}

// HTTP is the level 0 connector.
type HTTP struct {
	BaseURL string
	KeyID   string
	Secret  []byte
	Client  *http.Client
	Now     func() time.Time

	key atomic.Pointer[signKey] // set by SetKey; nil means KeyID and Secret
}

type signKey struct {
	id     string
	secret []byte
}

// SetKey replaces the key that signs backend calls. It is safe to call while calls are in
// flight: a call reads the key once, so it finishes with the key it started with. The id must be
// a safe header value and the secret must not be empty; otherwise the current key stays.
func (c *HTTP) SetKey(id string, secret []byte) error {
	if id == "" || !headerSafe(id) || len(id) > 128 {
		return errors.New("connector: signing key id is empty or not a safe header value")
	}
	if len(secret) == 0 {
		return errors.New("connector: signing key secret is empty")
	}
	c.key.Store(&signKey{id: id, secret: append([]byte(nil), secret...)})
	return nil
}

// CurrentKeyID returns the id of the key signing backend calls right now.
func (c *HTTP) CurrentKeyID() string {
	id, _ := c.signing()
	return id
}

func (c *HTTP) signing() (string, []byte) {
	if k := c.key.Load(); k != nil {
		return k.id, k.secret
	}
	return c.KeyID, c.Secret
}

const maxBody = 1 << 20 // 1 MiB

var placeholder = regexp.MustCompile(`\{([a-z][a-z0-9_]*)\}`)

// NewHTTP builds a connector with a 10 second timeout.
//
// By default the connector refuses to connect to loopback, private, link-local and other
// special-purpose addresses and never follows redirects (see ssrf.go). Pass AllowPrivate for a
// backend on a private network.
func NewHTTP(baseURL, keyID string, secret []byte, opts ...Option) *HTTP {
	c := &HTTP{
		BaseURL: strings.TrimRight(baseURL, "/"), KeyID: keyID, Secret: secret,
		Client: newClient(true), Now: time.Now,
	}
	for _, o := range opts {
		o(c)
	}
	return c
}

// Call sends the request. A backend 4xx is a refusal: a normal denied Result. Anything else that is
// not a complete 2xx answer is a Go error. It wraps ErrNotSent when no connection was made, so that
// the caller may release its reservation. Otherwise the game may have acted.
//
// When ctx carries a span, the request gets a client span and a W3C traceparent header. The
// header is not signed and does not change the signed bytes (method, path with query, player,
// idempotency key, timestamp, key id, body hash). The span records the method, the manifest URL
// template (never the filled path or query, which hold arguments) and the status code.
func (c *HTTP) Call(ctx context.Context, p core.Principal, t core.Tool, args map[string]any, idem string) (core.Result, error) {
	method := tracing.Method(t.HTTP.Method)
	ctx, span := tracing.Tracer(ctx).Start(ctx, method, trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String("http.request.method", method), attribute.String("url.template", t.HTTP.URL)))
	defer span.End()
	res, status, err := c.call(ctx, p, t, args, idem)
	if status != 0 {
		span.SetAttributes(attribute.Int("http.response.status_code", status))
	}
	switch {
	case err != nil:
		span.SetStatus(codes.Error, "backend call failed") // never err itself: it can quote the URL
	case !res.OK:
		span.SetAttributes(tracing.AttrDenied.Bool(true), tracing.AttrCode.String(res.Code))
	}
	return res, err
}

func (c *HTTP) call(ctx context.Context, p core.Principal, t core.Tool, args map[string]any, idem string) (core.Result, int, error) {
	// These values end up in signed headers. A bad one is refused before anything is signed.
	if !headerSafe(p.PlayerID) || !headerSafe(idem) {
		return core.Denied("invalid_principal", "the player or call identifier is not a safe header value"), 0, nil
	}
	rest := map[string]any{}
	for k, v := range args {
		rest[k] = v
	}
	var badSegment string
	fill := func(m string, escape func(string) string) string {
		name := m[1 : len(m)-1]
		v := ""
		if a, ok := rest[name]; ok { // an optional param may be missing
			v = fmt.Sprint(a)
		}
		// PathEscape leaves "." and ".." alone, and an empty value makes an empty segment.
		// Either would let an argument move the request to another path.
		if v == "" || v == "." || v == ".." {
			badSegment = name
		}
		return escape(v)
	}
	// The manifest rules refuse a query in the URL, but a manifest from 0.5.1 or earlier may still be in use. There
	// an argument is one value: PathEscape would let it add parameters with & and =.
	path, query, hasQuery := strings.Cut(t.HTTP.URL, "?")
	path = placeholder.ReplaceAllStringFunc(path, func(m string) string { return fill(m, url.PathEscape) })
	query = placeholder.ReplaceAllStringFunc(query, func(m string) string { return fill(m, url.QueryEscape) })
	for _, m := range placeholder.FindAllStringSubmatch(t.HTTP.URL, -1) {
		delete(rest, m[1])
	}
	if hasQuery {
		path += "?" + query
	}
	if badSegment != "" {
		return core.Denied("invalid_arguments", fmt.Sprintf("argument %q cannot be used in a path (missing, empty, \".\" or \"..\")", badSegment)), 0, nil
	}

	var body []byte
	target := c.BaseURL + path
	switch t.HTTP.Method {
	case "GET", "DELETE":
		q := url.Values{}
		for k, v := range rest {
			q.Set(k, fmt.Sprint(v))
		}
		if len(q) > 0 {
			sep := "?"
			if hasQuery {
				sep = "&"
			}
			target += sep + q.Encode() // Encode sorts keys, so the signed path is stable
		}
	default:
		b, err := json.Marshal(rest)
		if err != nil {
			return core.Result{}, 0, fmt.Errorf("%w: %w", ErrNotSent, err)
		}
		body = b
	}

	// Until the transport hands out a connection (dialed, and TLS agreed) no byte of the request can
	// have left. From then on it may have, whatever the error says.
	var connected atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	})
	req, err := http.NewRequestWithContext(ctx, t.HTTP.Method, target, bytes.NewReader(body))
	if err != nil {
		return core.Result{}, 0, fmt.Errorf("%w: %w", ErrNotSent, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	keyID, secret := c.signing()
	agentsig.Sign(req, keyID, secret, p.PlayerID, idem, body, c.Now())
	tracing.Inject(ctx, req.Header) // traceparent only; not part of the signature

	resp, err := c.Client.Do(req)
	if err != nil {
		if !connected.Load() {
			return core.Result{}, 0, fmt.Errorf("backend unreachable: %w: %w", ErrNotSent, err)
		}
		return core.Result{}, 0, fmt.Errorf("backend did not answer: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	refused := resp.StatusCode >= 400 && resp.StatusCode < 500
	if err != nil && !refused { // the status alone says that the game refused
		return core.Result{}, resp.StatusCode, fmt.Errorf("reading backend response: %w", err)
	}

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		res := core.Result{OK: true}
		if json.Valid(data) {
			res.Data = data
		} else if len(data) > 0 {
			res.Data, _ = json.Marshal(string(data))
		}
		return res, resp.StatusCode, nil
	case refused:
		return core.Denied("backend_rejected", truncate(string(data), 500)), resp.StatusCode, nil
	default:
		return core.Result{}, resp.StatusCode, fmt.Errorf("backend error: status %d", resp.StatusCode)
	}
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

// headerSafe accepts printable ASCII only, at most 128 bytes, and not empty. That excludes CR,
// LF, NUL and every other control character, so a value cannot add or split a header.
func headerSafe(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}
