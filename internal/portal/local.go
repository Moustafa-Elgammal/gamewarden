package portal

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// ResetTTL is how long a reset link works.
const ResetTTL = 24 * time.Hour

// setupTTL is how long a person has to add a new secret to their authenticator app.
const setupTTL = 30 * time.Minute

// Names under which secrets are sealed. Game ids have no colon, so a sealed value never opens as
// something else.
const (
	sealSetup  = "totp-setup:"
	sealSecret = "totp:"
)

var errWrong = errors.New("portal: wrong login")

// signInWays tells the start page what to offer.
func (s *server) signInWays(w http.ResponseWriter, _ *http.Request) {
	reply(w, http.StatusOK, map[string]bool{"sso": s.SignIn != nil, "local": s.Local})
}

func (s *server) onLocal(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.Local {
			fail(w, http.StatusNotFound, "not_found")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxForm)
		next(w, r)
	}
}

func (s *server) isSetupCode(code string) bool {
	return s.SetupCode != "" && subtle.ConstantTimeCompare([]byte(Hash(code)), []byte(Hash(s.SetupCode))) == 1
}

// localSetup starts a new account or a reset: it checks the link and makes a secret for the
// authenticator app. The secret comes back sealed, so nothing is stored until the person has proven
// that the app works.
func (s *server) localSetup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string `json:"code"`
	}
	if !decode(w, r, &in) {
		return
	}
	login := ""
	if !s.isSetupCode(in.Code) {
		var err error
		if login, err = s.Store.CheckCode(r.Context(), Hash(in.Code), s.Now()); errors.Is(err, ErrNotFound) {
			// Not counted as a used link: nobody can tell what kind it was.
			fail(w, http.StatusForbidden, "link_invalid")
			return
		} else if err != nil {
			s.storeErr(w, err)
			return
		}
	}
	secret := make([]byte, 20)
	_, _ = rand.Read(secret)
	sealed, err := s.Vault.Seal(sealSetup, binary.BigEndian.AppendUint64(slices.Clone(secret), uint64(s.Now().Add(setupTTL).Unix()))) //nolint:gosec // a time after 1970
	if err != nil {
		s.storeErr(w, err)
		return
	}
	host := "portal"
	if u, err := url.Parse(s.PublicURL); err == nil && u.Hostname() != "" {
		host = u.Hostname()
	}
	reply(w, http.StatusOK, map[string]any{"email": login, "secret": secretEncoding.EncodeToString(secret), "setup": sealed, "issuer": "Studio portal " + host})
}

type localInput struct {
	Code     string `json:"code"`
	Email    string `json:"email"`
	Password string `json:"password"`
	Setup    []byte `json:"setup"`
	TOTP     string `json:"totp"`
}

// credential builds what to store from a checked form. It answers for every failure.
func (s *server) credential(w http.ResponseWriter, r *http.Request, in localInput, email string) (Credential, []string, bool) {
	if problem := passwordProblem(in.Password, email); problem != "" {
		invalid(w, problem)
		return Credential{}, nil, false
	}
	plain, err := s.Vault.Open(sealSetup, in.Setup)
	if err != nil || len(plain) != 28 || s.Now().Unix() >= int64(binary.BigEndian.Uint64(plain[20:])) { //nolint:gosec // sealed here
		fail(w, http.StatusForbidden, "setup_expired")
		return Credential{}, nil, false
	}
	secret := plain[:20]
	step := totpStep(secret, plainCode(in.TOTP), s.Now())
	if step == 0 {
		fail(w, http.StatusForbidden, "wrong_code")
		return Credential{}, nil, false
	}
	password, err := s.hash.hash(r.Context(), in.Password)
	if err != nil {
		s.storeErr(w, err)
		return Credential{}, nil, false
	}
	sealed, err := s.seal(r.Context(), SecretName(email), secret)
	if err != nil {
		s.storeErr(w, err)
		return Credential{}, nil, false
	}
	codes, hashes := newRecovery()
	return Credential{Password: password, Secret: sealed, Step: step, Recovery: hashes}, codes, true
}

func validEmail(e string) bool {
	name, host, ok := strings.Cut(e, "@")
	return ok && name != "" && strings.Contains(host, ".") && !strings.Contains(host, "@") && len(e) <= 254 &&
		!strings.ContainsFunc(e, func(r rune) bool { return r <= ' ' || r >= 0x7f }) // no look-alike letters
}

// localJoin turns an invite, or the setup code, into an account with a password.
func (s *server) localJoin(w http.ResponseWriter, r *http.Request) {
	var in localInput
	if !decode(w, r, &in) {
		return
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if !validEmail(email) {
		invalid(w, "email: enter your email address")
		return
	}
	// Before the costly hash, so only people with a link can make the portal compute one.
	first, kind := s.isSetupCode(in.Code), kindInvite
	if first {
		kind = kindSetup
	} else {
		if login, err := s.Store.CheckCode(r.Context(), Hash(in.Code), s.Now()); errors.Is(err, ErrNotFound) || (err == nil && login != "") {
			s.Metrics.link(kind, false)
			fail(w, http.StatusForbidden, "link_invalid")
			return
		} else if err != nil {
			s.storeErr(w, err)
			return
		}
	}
	cred, codes, ok := s.credential(w, r, in, email)
	if !ok {
		return
	}
	r, done := lasting(r)
	defer done()
	who := Identity{Issuer: LocalIssuer, Subject: email, Login: email}
	var p Staff
	var err error
	action := "staff.join"
	if first {
		action = "staff.setup"
		if p, err = s.Store.Bootstrap(r.Context(), who, &cred, s.Now()); errors.Is(err, ErrExists) {
			s.Metrics.link(kind, false)
			fail(w, http.StatusForbidden, "link_invalid")
			return
		}
	} else {
		p, err = s.Store.Redeem(r.Context(), Hash(in.Code), who, &cred, s.Now())
	}
	s.Metrics.link(kind, err == nil)
	switch {
	case errors.Is(err, ErrNotFound):
		fail(w, http.StatusForbidden, "link_invalid")
		return
	case errors.Is(err, ErrExists):
		fail(w, http.StatusConflict, "already_staff")
		return
	case err != nil:
		s.storeErr(w, err)
		return
	}
	s.record(r.Context(), p, action, "", "with a password")
	s.welcome(w, r, p, codes)
}

// localReset replaces the password and the second factor of the person the link was made for.
func (s *server) localReset(w http.ResponseWriter, r *http.Request) {
	var in localInput
	if !decode(w, r, &in) {
		return
	}
	email, err := s.Store.CheckCode(r.Context(), Hash(in.Code), s.Now())
	if errors.Is(err, ErrNotFound) || (err == nil && email == "") {
		s.Metrics.link(kindReset, false)
		fail(w, http.StatusForbidden, "link_invalid")
		return
	} else if err != nil {
		s.storeErr(w, err)
		return
	}
	cred, codes, ok := s.credential(w, r, in, email)
	if !ok {
		return
	}
	r, done := lasting(r)
	defer done()
	p, err := s.Store.UseReset(r.Context(), Hash(in.Code), cred, s.Now())
	s.Metrics.link(kindReset, err == nil)
	if errors.Is(err, ErrNotFound) {
		fail(w, http.StatusForbidden, "link_invalid")
		return
	} else if err != nil {
		s.storeErr(w, err)
		return
	}
	s.record(r.Context(), p, "staff.reset", "", "")
	s.welcome(w, r, p, codes)
}

func (s *server) newSession(staffID string) (string, Session) {
	token, now := NewToken(), s.Now()
	return token, Session{Hash: Hash(token), StaffID: staffID, Expires: now.Add(SessionTTL), LastSeen: now}
}

// welcome signs the person in and shows the recovery codes, once.
func (s *server) welcome(w http.ResponseWriter, r *http.Request, p Staff, codes []string) {
	token, session := s.newSession(p.ID)
	if err := s.Store.CreateSession(r.Context(), session); err != nil {
		s.Log.Error("portal store", "err", err) // the account is made: show its codes, they can sign in later
	} else {
		http.SetCookie(w, s.cookie(token, int(SessionTTL.Seconds())))
	}
	reply(w, http.StatusOK, map[string]any{"recovery": codes})
}

// prove checks a password and a second factor. Every failure looks the same from outside, so it
// does not tell whether an address has an account or which part was wrong.
func (s *server) prove(ctx context.Context, email, password, code string) (Login, Proof, error) {
	email, code = strings.ToLower(strings.TrimSpace(email)), plainCode(code)
	if len(password) > maxPassword || len(code) > 64 || !validEmail(email) {
		return Login{}, Proof{}, errWrong
	}
	// Before the try is counted: a busy portal must not lock anybody out.
	release, err := s.hash.acquire(ctx)
	if err != nil {
		return Login{}, Proof{}, err
	}
	defer release()
	l, err := s.Store.TryLogin(ctx, email, s.Now())
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrLocked) {
		_, _ = matches(password, s.hash.dummy) // takes as long as a real one
		if errors.Is(err, ErrLocked) {
			s.Log.Warn("sign-in to a locked account", "email", email)
			err = fmt.Errorf("%w: %w", errWrong, ErrLocked) // for the metrics. The answer stays the same
			return Login{}, Proof{}, err
		}
		return Login{}, Proof{}, errWrong
	}
	if err != nil {
		return Login{}, Proof{}, err
	}
	ok, err := matches(password, l.Password)
	if err != nil {
		return Login{}, Proof{}, err
	}
	p := Proof{StaffID: l.ID, Password: l.Password}
	if len(code) == 6 {
		if secret, err := s.Vault.Open(SecretName(l.Subject), l.Secret); err != nil {
			s.Log.Error("the authenticator secret does not open, this person needs a reset link", "staff", l.ID, "err", err)
		} else {
			p.Step = totpStep(secret, code, s.Now())
		}
	} else if h := Hash(code); slices.Contains(l.Recovery, h) {
		p.Recovery = h
	}
	if !ok || l.Disabled || (p.Step == 0 && p.Recovery == "") {
		s.Log.Warn("sign-in refused", "staff", l.ID)
		return Login{}, Proof{}, errWrong
	}
	return l, p, nil
}

// proveErr answers for an error of prove or of using its proof up.
func (s *server) proveErr(w http.ResponseWriter, err error) {
	var known bool
	for _, e := range []error{errBusy, context.Canceled, context.DeadlineExceeded} {
		known = known || errors.Is(err, e)
	}
	switch {
	case known:
		if errors.Is(err, errBusy) {
			s.Metrics.refused(refusedBusy)
		}
		fail(w, http.StatusServiceUnavailable, "busy")
	case errors.Is(err, errWrong) || errors.Is(err, ErrStale):
		fail(w, http.StatusForbidden, "wrong_login")
	default:
		s.storeErr(w, err)
	}
}

func (s *server) localLogin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		TOTP     string `json:"totp"`
	}
	if !decode(w, r, &in) {
		return
	}
	l, proof, err := s.prove(r.Context(), in.Email, in.Password, in.TOTP)
	if err != nil {
		s.Metrics.passwordFailed(r.Context(), err)
		s.proveErr(w, err)
		return
	}
	r, done := lasting(r)
	defer done()
	token, session := s.newSession(l.ID)
	if err := s.Store.FinishLogin(r.Context(), proof, session); err != nil {
		s.Metrics.passwordFailed(r.Context(), err)
		s.proveErr(w, err)
		return
	}
	s.Metrics.signIn(wayPassword, resOK)
	detail := ""
	if proof.Recovery != "" {
		detail = "with a recovery code"
	}
	s.record(r.Context(), l.Staff, "sign_in", "", detail)
	http.SetCookie(w, s.cookie(token, int(SessionTTL.Seconds())))
	w.WriteHeader(http.StatusNoContent)
}

// changePassword asks for the old password and a code again, so an open browser is not enough.
func (s *server) changePassword(w http.ResponseWriter, r *http.Request, who Staff) {
	var in struct {
		Password string `json:"password"`
		TOTP     string `json:"totp"`
		New      string `json:"new"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !who.Local() {
		fail(w, http.StatusNotFound, "not_found")
		return
	}
	if problem := passwordProblem(in.New, who.Subject); problem != "" {
		invalid(w, problem)
		return
	}
	hash, err := s.hash.hash(r.Context(), in.New)
	if err != nil {
		s.proveErr(w, err)
		return
	}
	_, proof, err := s.prove(r.Context(), who.Subject, in.Password, in.TOTP)
	if err != nil {
		s.proveErr(w, err)
		return
	}
	r, done := lasting(r)
	defer done()
	keep := ""
	if c, err := r.Cookie(s.cookie("", 0).Name); err == nil {
		keep = Hash(c.Value)
	}
	if err := s.Store.ChangePassword(r.Context(), proof, hash, keep); err != nil {
		s.proveErr(w, err)
		return
	}
	s.record(r.Context(), who, "password.change", "", "")
	w.WriteHeader(http.StatusNoContent)
}

// NewReset makes a reset link for a local account. maker is a staff id, or Operator.
func NewReset(ctx context.Context, st Store, publicURL, staffID, maker string, now time.Time) (string, time.Time, error) {
	code, expires := NewToken(), now.Add(ResetTTL)
	err := st.CreateReset(ctx, staffID, maker, Hash(code), expires)
	// The code is in the fragment, which a browser never sends, so it stays out of access logs.
	return strings.TrimRight(publicURL, "/") + "/#/reset/" + code, expires, err
}

func (s *server) createReset(w http.ResponseWriter, r *http.Request, who Staff) {
	target, ok := s.target(w, r, who)
	if !ok {
		return
	}
	link, expires, err := NewReset(r.Context(), s.Store, s.PublicURL, target.ID, who.ID, s.Now())
	if err != nil {
		s.storeErr(w, err)
		return
	}
	s.record(r.Context(), who, "staff.reset_link", "", "for "+target.Login)
	reply(w, http.StatusCreated, map[string]any{"link": link, "expires": expires})
}
