package preflight

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"syscall"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/connector"
)

// maxBody bounds every response that is read.
const maxBody = 1 << 20

// errBlocked is the dialer's refusal. Nothing was sent.
var errBlocked = errors.New("the backend's address is private, loopback or reserved")

// noAnswer is a request that got no response. Its text is one of a fixed set: the errors of the
// http package quote the address, which can hold a password.
type noAnswer string

func (e noAnswer) Error() string { return "no answer: " + string(e) }

const (
	whyRefused  noAnswer = "the connection was refused"
	whyTimeout  noAnswer = "it timed out"
	whyName     noAnswer = "the name was not found"
	whyCert     noAnswer = "the certificate is not trusted, expired or for another name"
	whyOther    noAnswer = "the connection failed"
	wsaeRefused          = syscall.Errno(10061) // Windows reports a refused connection with its own number
)

// reduce maps a transport error to errBlocked or one of the noAnswer texts.
func reduce(err error) error {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var timeout net.Error
	switch {
	case errors.Is(err, errBlocked):
		return errBlocked
	case errors.As(err, &cert):
		return whyCert
	case errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, wsaeRefused):
		return whyRefused
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return whyTimeout
	case errors.As(err, &dns):
		return whyName
	}
	return whyOther
}

// NewClient returns the client for backend checks. It uses no proxy and follows no redirect, like
// the gateway's own. Unless allowPrivate is set it refuses the addresses that the gateway refuses
// (connector.BlockedIP), judged on the address it connects to.
func NewClient(allowPrivate bool) *http.Client { return newClient(allowPrivate, nil) }

func newClient(allowPrivate bool, roots *x509.CertPool) *http.Client {
	d := &net.Dialer{Timeout: 5 * time.Second}
	if !allowPrivate {
		d.Control = func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || connector.BlockedIP(ap.Addr()) {
				return errBlocked
			}
			return nil
		}
	}
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			Proxy:               nil,
			DialContext:         d.DialContext,
			TLSHandshakeTimeout: 5 * time.Second,
			TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
			IdleConnTimeout:     10 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func do(hc *http.Client, req *http.Request) (int, []byte, error) { return Do(hc, req, maxBody) }

// Do sends req and returns the status and at most limit+1 bytes of the body, so a caller can see that
// there was more. The error is one of a few fixed texts, and quotes neither the address nor the answer.
func Do(hc *http.Client, req *http.Request, limit int64) (int, []byte, error) {
	resp, err := hc.Do(req) //nolint:gosec // the address that the user of the command gave
	if err != nil {
		return 0, nil, reduce(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return 0, nil, reduce(err)
	}
	return resp.StatusCode, body, nil
}

// request builds a request. The error does not quote the address.
func request(ctx context.Context, method, target, body string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, strings.NewReader(body))
	if err != nil {
		return nil, errors.New("the address cannot be used")
	}
	req.Header.Set("Accept", "application/json")
	return req, nil
}

// getJSON reads a public document into v. redirect reports a 3xx answer.
func getJSON(ctx context.Context, hc *http.Client, target string, v any) (redirect bool, err error) {
	req, err := request(ctx, http.MethodGet, target, "")
	if err != nil {
		return false, err
	}
	status, body, err := do(hc, req)
	switch {
	case err != nil:
		return false, err
	case status != http.StatusOK:
		return status >= 300 && status <= 399, fmt.Errorf("it answered %d", status)
	case len(body) > maxBody:
		return false, errors.New("the answer is larger than 1 MiB")
	case json.Unmarshal(body, v) != nil:
		return false, errors.New("the answer is not the JSON document that belongs there")
	}
	return false, nil
}
