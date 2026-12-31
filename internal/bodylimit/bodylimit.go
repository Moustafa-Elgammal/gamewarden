// Package bodylimit caps request bodies at the front door, before any handler or SDK reads
// them, and answers an oversized request with a clean 413 in the project's JSON error shape.
package bodylimit

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/turns"
)

// Default is the largest body most endpoints accept.
const Default = 1 << 20

// MaxHeader is for http.Server.MaxHeaderBytes, whose own default is 1 MiB for every connection. No client
// here sends more than a token and a cookie.
const MaxHeader = 32 << 10

const (
	// largeAtOnce is how many requests may have more than Small of their body in memory.
	largeAtOnce = 8
	// largeWait is how long the next one waits.
	largeWait = 5 * time.Second
)

// Errors returned by Read.
var (
	ErrTooLarge = errors.New("bodylimit: body too large")
	ErrBusy     = errors.New("bodylimit: too many large bodies at once")
)

// Read takes a body of at most max bytes into memory. Nobody knows yet who sends it, so everything after
// the first Small bytes needs a place in large. The caller must call leave when it is done with the body.
func Read(r *http.Request, max int64, large turns.Turns) (body []byte, leave func(), err error) {
	leave = func() {}
	body, err = io.ReadAll(io.LimitReader(r.Body, min(max, Small)+1))
	switch size := int64(len(body)); {
	case err != nil:
		return nil, leave, err
	case size > max:
		return nil, leave, ErrTooLarge
	case size <= Small:
		return body, leave, nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), largeWait)
	defer cancel()
	free, err := large.Wait(ctx)
	if err != nil {
		return nil, leave, ErrBusy
	}
	all := bytes.NewBuffer(body)
	_, err = all.ReadFrom(io.LimitReader(r.Body, max+1-int64(all.Len())))
	if err == nil && int64(all.Len()) > max {
		err = ErrTooLarge
	}
	if err != nil {
		free()
		return nil, leave, err
	}
	return all.Bytes(), free, nil
}

// Rule gives requests whose path starts with Prefix their own cap. Max 0 exempts the prefix:
// its handler enforces its own limit (manifest upload does).
type Rule struct {
	Prefix string
	Max    int64
}

// Middleware refuses a request whose body is larger than its cap with
// 413 {"error":"too_large"}. The longest matching Rule decides the cap, otherwise def (Default
// when def <= 0). A declared Content-Length over the cap is refused without reading anything.
// Otherwise the body is read once, up to the cap, and handed to the next handler from memory,
// so a handler never sees a half-read oversized body and a client that lies about its length
// is still stopped. Bodies are small JSON or form documents, so buffering is cheap. The few larger than
// Small take turns, see Read, and one that waits too long gets 503 {"error":"temporarily_unavailable"}.
func Middleware(next http.Handler, def int64, rules ...Rule) http.Handler {
	if def <= 0 {
		def = Default
	}
	large := turns.New(largeAtOnce)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		max := def
		best := -1
		for _, rule := range rules {
			if strings.HasPrefix(r.URL.Path, rule.Prefix) && len(rule.Prefix) > best {
				best, max = len(rule.Prefix), rule.Max
			}
		}
		if max == 0 || r.Body == nil || r.Body == http.NoBody {
			next.ServeHTTP(w, r)
			return
		}
		if r.ContentLength > max {
			refuse(w, http.StatusRequestEntityTooLarge, "too_large")
			return
		}
		data, leave, err := Read(r, max, large)
		_ = r.Body.Close()
		switch {
		case errors.Is(err, ErrTooLarge):
			refuse(w, http.StatusRequestEntityTooLarge, "too_large")
			return
		case errors.Is(err, ErrBusy):
			refuse(w, http.StatusServiceUnavailable, "temporarily_unavailable")
			return
		case err != nil:
			http.Error(w, "could not read the request body", http.StatusBadRequest)
			return
		}
		defer leave()
		r.Body = io.NopCloser(bytes.NewReader(data))
		r.ContentLength = int64(len(data))
		next.ServeHTTP(w, r)
	})
}

func refuse(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "close")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"error":"` + code + `"}` + "\n"))
}

// Small is the cap for OAuth and studio endpoints. They carry tiny JSON or form documents and
// their handlers already enforce it, so the front door turns a breach into the same clean 413.
const Small = 64 << 10

// FrontDoor applies the gateway's body limits to its whole mux: max (Default when <= 0) for
// everything, Small or lower for the OAuth endpoints and the studio API, and no cap here for the
// manifest upload, whose handler enforces its own larger one.
func FrontDoor(next http.Handler, max int64) http.Handler {
	if max <= 0 {
		max = Default
	}
	small := min(max, Small)
	return Middleware(next, max,
		Rule{Prefix: "/v1/studio/", Max: small},
		Rule{Prefix: "/v1/studio/manifest", Max: 0},
		Rule{Prefix: "/register", Max: small},
		Rule{Prefix: "/token", Max: small},
		Rule{Prefix: "/authorize", Max: small},
	)
}
