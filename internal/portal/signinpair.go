package portal

import (
	"context"
	"errors"
	"net/http"

	"github.com/Moustafa-Elgammal/gamewarden/internal/auth/oidc"
)

type signInPair struct{ first, second SignIn }

// SignInPair is for the time in which the portal's secret is replaced. Sign-ins begin with first. One that
// began on a portal with the other secret is finished by second.
func SignInPair(first, second SignIn) SignIn { return signInPair{first, second} }

func (p signInPair) Begin(ctx context.Context, w http.ResponseWriter, payload map[string]string) (string, error) {
	return p.first.Begin(ctx, w, payload)
}

// Complete asks second only when the cookie does not open with the first secret. At that point the first
// has not asked the identity provider for anything.
func (p signInPair) Complete(ctx context.Context, w http.ResponseWriter, r *http.Request) (oidc.Result, error) {
	res, err := p.first.Complete(ctx, w, r)
	if errors.Is(err, oidc.ErrSession) {
		return p.second.Complete(ctx, w, r)
	}
	return res, err
}
