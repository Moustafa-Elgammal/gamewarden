package portal

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/Moustafa-Elgammal/gamewarden/internal/auth/oidc"
	"github.com/Moustafa-Elgammal/gamewarden/internal/obs"
)

// Label values. All of them are here, or are routes and status codes, so no name, address, game or player
// can end up in a metric.
const (
	waySSO      = "sso"
	wayPassword = "password"

	kindSetup  = "setup"
	kindInvite = "invite"
	kindReset  = "reset"

	resOK          = "ok"
	resFailed      = "failed"
	resLocked      = "locked"
	resBusy        = "busy"
	resUnavailable = "unavailable"
	resRefused     = "refused"
	resKeyRefused  = "key_refused"
	resUnreachable = "unreachable"
	resError       = "error"

	refusedSlowDown = "slow_down"
	refusedBusy     = "busy"
	refusedDrafts   = "too_many_drafts"

	unmatched = "unmatched"
)

// Metrics counts what an operator has to know about a portal. A nil *Metrics counts nothing.
type Metrics struct {
	requests, signIns, links, gateway, refusals, logFailures *obs.Counter
	sealed                                                   *obs.Gauge
}

// NewMetrics registers the portal's metrics on r. All but the requests start at 0, so that an alert sees
// the first failure as an increase.
func NewMetrics(r *obs.Registry) *Metrics {
	m := &Metrics{
		requests:    r.NewCounter("portal_http_requests_total", "Requests by route pattern and status code.", "route", "code"),
		signIns:     r.NewCounter("portal_sign_ins_total", "Sign-ins by way (sso, password) and result (ok, failed, locked, busy, unavailable).", "way", "result"),
		links:       r.NewCounter("portal_links_used_total", "Uses of the setup code, invites and reset links by result (ok, failed).", "kind", "result"),
		gateway:     r.NewCounter("portal_gateway_requests_total", "Calls to the games' gateways by result (ok, refused, key_refused, busy, unreachable, error).", "result"),
		refusals:    r.NewCounter("portal_refusals_total", "Requests refused to protect the portal, by reason (slow_down, busy, too_many_drafts).", "reason"),
		logFailures: r.NewCounter("portal_staff_log_failures_total", "Staff actions that could not be written to the staff log."),
		sealed:      r.NewGauge("portal_sealed_values", "Encrypted values in the database by state (current, old, unreadable), counted once an hour.", "state"),
	}
	for _, result := range []string{resOK, resFailed, resLocked, resBusy, resUnavailable} {
		for _, way := range []string{waySSO, wayPassword} {
			m.signIns.Add(0, way, result)
		}
	}
	for _, kind := range []string{kindSetup, kindInvite, kindReset} {
		m.links.Add(0, kind, resOK)
		m.links.Add(0, kind, resFailed)
	}
	for _, result := range []string{resOK, resRefused, resKeyRefused, resBusy, resUnreachable, resError} {
		m.gateway.Add(0, result)
	}
	for _, reason := range []string{refusedSlowDown, refusedBusy, refusedDrafts} {
		m.refusals.Add(0, reason)
	}
	m.logFailures.Add(0)
	m.Sealed(nil)
	return m
}

// Sealed sets the numbers that CheckSealed found.
func (m *Metrics) Sealed(n map[SealState]int) {
	if m == nil {
		return
	}
	for _, state := range []SealState{SealCurrent, SealOld, SealUnreadable} {
		m.sealed.Set(float64(n[state]), string(state))
	}
}

func (m *Metrics) signIn(way, result string) {
	if m != nil {
		m.signIns.Inc(way, result)
	}
}

func (m *Metrics) link(kind string, ok bool) {
	if m == nil {
		return
	}
	if ok {
		m.links.Inc(kind, resOK)
	} else {
		m.links.Inc(kind, resFailed)
	}
}

func (m *Metrics) refused(reason string) {
	if m != nil {
		m.refusals.Inc(reason)
	}
}

func (m *Metrics) logFailed() {
	if m != nil {
		m.logFailures.Inc()
	}
}

// gatewayCall counts one call by the status it got, or by its error when there is no status.
func (m *Metrics) gatewayCall(ctx context.Context, code int, err error) {
	if m == nil || errors.Is(ctx.Err(), context.Canceled) { // the browser left, which says nothing about the gateway
		return
	}
	switch {
	case errors.Is(err, errSealed) || errors.Is(err, errTooLarge):
		m.gateway.Inc(resError)
	case code == 0:
		m.gateway.Inc(resUnreachable)
	case err != nil && !errors.Is(err, errBusy): // the answer broke off
		m.gateway.Inc(resError)
	case done(code):
		m.gateway.Inc(resOK)
	case code == http.StatusUnauthorized:
		m.gateway.Inc(resKeyRefused)
	case code == http.StatusServiceUnavailable:
		m.gateway.Inc(resBusy)
	case code >= 400 && code < 500:
		m.gateway.Inc(resRefused)
	default:
		m.gateway.Inc(resError)
	}
}

// ssoFailed counts a callback that did not prove who the person is.
func (m *Metrics) ssoFailed(r *http.Request, err error) {
	switch {
	case errors.Is(r.Context().Err(), context.Canceled):
	case errors.Is(err, oidc.ErrCode): // somebody made the code up, or used it twice
		m.signIn(waySSO, resFailed)
	case errors.Is(err, oidc.ErrDiscovery) || (errors.Is(err, oidc.ErrExchange) && r.URL.Query().Has("code")):
		// Also a wrong client secret. It keeps everybody out like a provider that is down.
		m.signIn(waySSO, resUnavailable)
	default:
		m.signIn(waySSO, resFailed)
	}
}

// passwordFailed counts a password sign-in that prove or the store refused.
func (m *Metrics) passwordFailed(ctx context.Context, err error) {
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
	case errors.Is(err, ErrLocked):
		m.signIn(wayPassword, resLocked)
	case errors.Is(err, errWrong) || errors.Is(err, ErrStale):
		m.signIn(wayPassword, resFailed)
	case errors.Is(err, errBusy):
		m.signIn(wayPassword, resBusy)
	default:
		m.signIn(wayPassword, resUnavailable)
	}
}

type codeWriter struct {
	http.ResponseWriter
	code int
}

func (w *codeWriter) WriteHeader(code int) {
	if w.code == 0 {
		w.code = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *codeWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// count counts requests by the pattern that the mux inside next found, never by the address.
func (m *Metrics) count(next http.Handler) http.Handler {
	if m == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(r.Context())
		r.Pattern = "" // a mux outside may have set its own
		cw := &codeWriter{ResponseWriter: w}
		next.ServeHTTP(cw, r)
		route, code := r.Pattern, cw.code
		if route == "" {
			route = unmatched
		}
		if code == 0 {
			code = http.StatusOK
		}
		m.requests.Inc(route, strconv.Itoa(code))
	})
}
