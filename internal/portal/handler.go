package portal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Moustafa-Elgammal/gamewarden/internal/auth/oidc"
)

// CallbackPath is where the identity provider sends people back. Register it there.
const CallbackPath = "/login/callback"

// Lifetimes.
const (
	SessionTTL  = 12 * time.Hour
	SessionIdle = time.Hour
	InviteTTL   = 72 * time.Hour
)

const (
	maxBody = 64 << 10
	// maxForm is for people who are not signed in yet.
	maxForm = 8 << 10
	// storeTime bounds what the portal still has to write down when the browser is gone.
	storeTime = 10 * time.Second
)

// SignIn is the identity provider's side of a login. *oidc.Flow implements it.
type SignIn interface {
	Begin(ctx context.Context, w http.ResponseWriter, payload map[string]string) (string, error)
	Complete(ctx context.Context, w http.ResponseWriter, r *http.Request) (oidc.Result, error)
}

// Config configures the portal.
type Config struct {
	Store  Store
	SignIn SignIn // nil when the studio has no identity provider. Then Local must be set
	// Issuer is the identity provider's. A session of an account from another one, used here before,
	// does not count.
	Issuer   string
	Vault    *Vault
	Gateways *Gateways
	// PublicURL is the address people open. Invite links start with it, and cookies are Secure
	// when it is https.
	PublicURL string
	// Web holds the built pages (index.html, assets/). Nil serves the API only.
	Web fs.FS
	// SetupCode makes the first person who signs in with it an admin. It stops working as soon as
	// there is any staff. Empty turns it off.
	SetupCode        string
	AllowHTTPGateway bool
	// Local allows accounts with a password and an authenticator app.
	Local bool
	// PasswordRounds is for tests. 0 means the safe default.
	PasswordRounds int
	// Metrics counts requests and failures. Nil counts nothing.
	Metrics *Metrics
	Log     *slog.Logger
	Now     func() time.Time // nil means time.Now
}

type server struct {
	Config
	secure bool
	hash   *hasher
	limits *limits
}

// Handler serves sign-in under /login and the JSON API under /api.
func Handler(c Config) http.Handler {
	if c.Now == nil {
		c.Now = time.Now
	}
	c.PublicURL = strings.TrimRight(c.PublicURL, "/")
	s := &server{Config: c, secure: strings.HasPrefix(c.PublicURL, "https://"), hash: newHasher(c.PasswordRounds), limits: newLimits(c.Now)}
	s.limits.metrics = c.Metrics
	mux := http.NewServeMux()
	mux.HandleFunc("GET /login", s.login)
	mux.HandleFunc("GET "+CallbackPath, s.callback)
	mux.HandleFunc("POST /api/logout", s.logout)

	mux.HandleFunc("GET /api/signin", s.signInWays)
	mux.HandleFunc("POST /api/signin", s.startSignIn)
	mux.HandleFunc("POST /api/local/setup", s.onLocal(s.localSetup))
	mux.HandleFunc("POST /api/local/join", s.onLocal(s.localJoin))
	mux.HandleFunc("POST /api/local/reset", s.onLocal(s.localReset))
	mux.HandleFunc("POST /api/local/login", s.onLocal(s.localLogin))
	mux.HandleFunc("PUT /api/local/password", s.onLocal(s.signedIn(s.changePassword)))

	mux.HandleFunc("GET /api/session", s.signedIn(s.session))
	mux.HandleFunc("GET /api/games", s.signedIn(s.listGames))
	mux.HandleFunc("GET /api/games/{id}/status", s.onGame(PermView, s.gameStatus))
	mux.HandleFunc("GET /api/games/{id}/read/{view}", s.onGame(PermView, s.read))
	mux.HandleFunc("GET /api/games/{id}/activity.csv", s.onGame(PermView, s.export))
	mux.HandleFunc("DELETE /api/games/{id}/agents/{grant}", s.onGame(PermRevoke, s.revokeAgent))
	mux.HandleFunc("PUT /api/games/{id}/switches", s.onGame(PermStop, s.setSwitch))
	mux.HandleFunc("GET /api/games/{id}/versions/{version}", s.onGame(PermView, s.readVersion))
	mux.HandleFunc("GET /api/games/{id}/versions/{version}/file", s.onGame(PermView, s.versionFile))
	mux.HandleFunc("POST /api/games/{id}/versions/{version}/activate", s.onGame(PermPublish, s.rollBack))
	mux.HandleFunc("GET /api/games/{id}/changes", s.onGame(PermView, s.listChanges))
	mux.HandleFunc("POST /api/games/{id}/changes", s.onGame(PermDraft, s.createChange))
	mux.HandleFunc("GET /api/games/{id}/changes/{change}", s.onGame(PermView, s.readChange))
	mux.HandleFunc("PUT /api/games/{id}/changes/{change}", s.onGame(PermDraft, s.updateChange))
	mux.HandleFunc("DELETE /api/games/{id}/changes/{change}", s.onGame(PermDraft, s.discardChange))
	mux.HandleFunc("POST /api/games/{id}/changes/{change}/publish", s.onGame(PermPublish, s.publishChange))
	mux.HandleFunc("GET /api/games/{id}/changes/{change}/preview", s.onGame(PermView, s.previewChange))
	mux.HandleFunc("POST /api/games", s.onPortal(PermManageGames, s.createGame))
	mux.HandleFunc("PUT /api/games/{id}", s.onPortal(PermManageGames, s.updateGame))
	mux.HandleFunc("DELETE /api/games/{id}", s.onPortal(PermManageGames, s.deleteGame))
	mux.HandleFunc("GET /api/staff", s.onPortal(PermManageStaff, s.listStaff))
	mux.HandleFunc("PUT /api/staff/{id}", s.onPortal(PermManageStaff, s.updateStaff))
	mux.HandleFunc("POST /api/staff/{id}/reset", s.onPortal(PermManageStaff, s.createReset))
	mux.HandleFunc("GET /api/roles", s.onPortal(PermManageStaff, s.listRoles))
	mux.HandleFunc("POST /api/roles", s.onPortal(PermManageStaff, s.createRole))
	mux.HandleFunc("PUT /api/roles/{id}", s.onPortal(PermManageStaff, s.updateRole))
	mux.HandleFunc("DELETE /api/roles/{id}", s.onPortal(PermManageStaff, s.deleteRole))
	mux.HandleFunc("POST /api/invites", s.onPortal(PermManageStaff, s.createInvite))
	mux.HandleFunc("GET /api/invites", s.onPortal(PermManageStaff, s.listLinks))
	mux.HandleFunc("DELETE /api/invites/{id}", s.onPortal(PermManageStaff, s.cancelInvite))
	mux.HandleFunc("DELETE /api/staff/{id}/reset", s.onPortal(PermManageStaff, s.cancelReset))
	mux.HandleFunc("GET /api/log", s.onPortal(PermLog, s.readLog))

	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) { fail(w, http.StatusNotFound, "not_found") })
	if c.Web != nil {
		mux.Handle("/", pages(c.Web))
	}

	// A browser says where a request comes from. One that another site started is refused, which
	// together with the SameSite cookie stops cross-site request forgery.
	csrf := http.NewCrossOriginProtection()
	csrf.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fail(w, http.StatusForbidden, "cross_origin") }))
	return c.Metrics.count(headers(s.secure, csrf.Handler(plain(mux))))
}

// plain refuses addresses with control characters or broken text. No id or name here has them, and the
// database would answer with an error. What the identity provider adds to the callback is not looked at:
// some send line breaks in their messages.
func plain(next http.Handler) http.Handler {
	bad := func(s string) bool { return !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl) }
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if bad(r.URL.Path) {
			fail(w, http.StatusNotFound, "not_found")
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			q, err := url.ParseQuery(r.URL.RawQuery)
			for name, values := range q {
				if bad(name) || slices.ContainsFunc(values, bad) {
					err = errors.New("control characters")
				}
			}
			if err != nil {
				invalid(w, "the query has characters that are not allowed")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// pages serves the built files. Names under assets/ contain a hash of the content, so browsers may
// keep them.
func pages(web fs.FS) http.Handler {
	files := http.FileServerFS(web)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/assets/") && !strings.HasSuffix(r.URL.Path, "/") {
			if _, err := fs.Stat(web, strings.TrimPrefix(r.URL.Path, "/")); err == nil {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
		} else if strings.HasSuffix(r.URL.Path, "/") && r.URL.Path != "/" {
			http.NotFound(w, r) // no directory listings
			return
		}
		files.ServeHTTP(w, r)
	})
}

func headers(secure bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'; object-src 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), geolocation=(), microphone=(), payment=(), usb=()")
		if secure {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	e := json.NewEncoder(w)
	e.SetEscapeHTML(false) // it is never read as HTML, and a manifest full of < would grow to six times its size
	_ = e.Encode(v)
}

func fail(w http.ResponseWriter, status int, code string) {
	reply(w, status, map[string]string{"error": code})
}

func invalid(w http.ResponseWriter, detail string) {
	reply(w, http.StatusBadRequest, map[string]string{"error": "invalid_request", "detail": detail})
}

// storeErr answers for a store error. Anything unknown is logged and answered as unavailable.
func (s *server) storeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		fail(w, http.StatusNotFound, "not_found")
	case errors.Is(err, ErrExists):
		fail(w, http.StatusConflict, "exists")
	case errors.Is(err, ErrLastAdmin):
		fail(w, http.StatusConflict, "last_admin")
	case errors.Is(err, ErrAbove):
		fail(w, http.StatusForbidden, "above_you")
	case errors.Is(err, errBusy):
		s.Metrics.refused(refusedBusy)
		fail(w, http.StatusServiceUnavailable, "busy")
	case errors.Is(err, ErrInUse):
		fail(w, http.StatusConflict, "in_use")
	case errors.Is(err, ErrStale):
		fail(w, http.StatusConflict, "changed_meanwhile")
	case errors.Is(err, ErrOldKey):
		s.Log.Error("not stored: the database takes only what another secret encrypted, see the runbook", "key", s.Vault.KeyID())
		fail(w, http.StatusServiceUnavailable, "portal_key_replaced")
	case errors.Is(err, context.Canceled): // the browser is gone, which is no problem of the store
		fail(w, http.StatusServiceUnavailable, "temporarily_unavailable")
	default:
		s.Log.Error("portal store", "err", err)
		fail(w, http.StatusServiceUnavailable, "temporarily_unavailable")
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool { return decodeUpTo(w, r, v, maxBody) }

func decodeUpTo(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		invalid(w, "the body is not the expected JSON")
		return false
	}
	return true
}

// cut keeps a text from outside at a size and in characters that the log and the pages can take. Marks
// that turn the direction of the text around them could make an entry read like another one.
func cut(text string) string {
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(text, ""))
	if len(text) > 8000 {
		text = strings.ToValidUTF8(text[:8000], "") + "..."
	}
	return text
}

// lasting is for a request about to change what the portal stores: from here on it is not stopped when the
// browser leaves. A change that was done while its answer got lost would be missing in the staff log.
func lasting(r *http.Request) (*http.Request, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), storeTime)
	return r.WithContext(ctx), cancel
}

// record writes one staff action to the log. The action has happened by then, so a failure is
// reported in the process log and does not undo it.
func (s *server) record(ctx context.Context, who Staff, action, game, detail string) {
	s.Log.Info("staff action", "staff", who.ID, "action", action, "game", game)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTime)
	defer cancel()
	err := s.Store.AppendLog(ctx, LogEntry{Time: s.Now(), StaffID: who.ID, Login: who.Login, Action: action, Game: game, Detail: cut(detail)})
	if err != nil {
		s.Metrics.logFailed()
		s.Log.Error("staff action not stored in the log", "err", err, "staff", who.ID, "action", action, "game", game)
	}
}

// ---- sign-in and sessions

func (s *server) cookie(value string, maxAge int) *http.Cookie {
	name := "gwportal"
	if s.secure {
		name = "__Host-gwportal"
	}
	// Lax, not Strict: the first page after sign-in is reached from the identity provider's site.
	return &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteLaxMode} //nolint:gosec // Secure follows PublicURL
}

// login starts a sign-in for somebody who has access already. See startSignIn for an invite.
func (s *server) login(w http.ResponseWriter, r *http.Request) {
	if s.SignIn == nil {
		s.home(w, r, "")
		return
	}
	to, err := s.SignIn.Begin(r.Context(), w, map[string]string{"portal": "1"})
	if err != nil {
		s.Metrics.ssoFailed(r, err)
		s.Log.Error("sign-in start", "err", err)
		s.home(w, r, "sign_in_unavailable")
		return
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// startSignIn starts a sign-in with an invite and says where to go. The code comes in the body and
// travels on in the sealed cookie. In an address it would end up in the access logs of every proxy, and
// whoever has it can join.
func (s *server) startSignIn(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Invite string `json:"invite"`
	}
	if !decodeUpTo(w, r, &in, maxForm) {
		return
	}
	switch {
	case s.SignIn == nil:
		fail(w, http.StatusNotFound, "not_found")
		return
	case in.Invite == "" || len(in.Invite) > 256:
		fail(w, http.StatusForbidden, "link_invalid")
		return
	}
	to, err := s.SignIn.Begin(r.Context(), w, map[string]string{"portal": "1", "invite": in.Invite})
	if err != nil {
		s.Metrics.ssoFailed(r, err)
		s.Log.Error("sign-in start", "err", err)
		fail(w, http.StatusServiceUnavailable, "sign_in_unavailable")
		return
	}
	reply(w, http.StatusOK, map[string]string{"url": to})
}

// home sends the browser to the start page, with an error code for it to explain.
func (s *server) home(w http.ResponseWriter, r *http.Request, code string) {
	to := "/"
	if code != "" {
		to += "?error=" + code
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

func (s *server) callback(w http.ResponseWriter, r *http.Request) {
	if s.SignIn == nil {
		s.home(w, r, "")
		return
	}
	res, err := s.SignIn.Complete(r.Context(), w, r)
	if err != nil {
		s.Metrics.ssoFailed(r, err)
		s.Log.Warn("sign-in refused", "err", err)
		s.home(w, r, "sign_in_failed")
		return
	}
	r, done := lasting(r)
	defer done()
	who := Identity{Issuer: res.Issuer, Subject: res.Subject, Login: res.Player}
	staff, code, err := s.admit(r.Context(), who, res.Payload["invite"])
	if err != nil {
		s.Metrics.signIn(waySSO, resUnavailable)
		s.Log.Error("portal store", "err", err)
		s.home(w, r, "temporarily_unavailable")
		return
	}
	if code != "" {
		s.Metrics.signIn(waySSO, resFailed)
		s.Log.Warn("sign-in without access", "reason", code)
		s.home(w, r, code)
		return
	}
	token, session := s.newSession(staff.ID)
	if err := s.Store.CreateSession(r.Context(), session); err != nil {
		s.Metrics.signIn(waySSO, resUnavailable)
		s.Log.Error("portal store", "err", err)
		s.home(w, r, "temporarily_unavailable")
		return
	}
	s.Metrics.signIn(waySSO, resOK)
	http.SetCookie(w, s.cookie(token, int(SessionTTL.Seconds())))
	s.record(r.Context(), staff, "sign_in", "", "")
	s.home(w, r, "")
}

// admit turns a proven identity into a staff member. The code says why it was refused.
func (s *server) admit(ctx context.Context, who Identity, invite string) (Staff, string, error) {
	if invite == "" {
		p, err := s.Store.StaffByIdentity(ctx, who)
		if errors.Is(err, ErrNotFound) || (err == nil && p.Disabled) {
			return Staff{}, "no_access", nil
		}
		return p, "", err
	}
	var p Staff
	var err error
	hash, joined, kind := Hash(invite), "staff.join", kindInvite
	if s.isSetupCode(invite) {
		joined, kind = "staff.setup", kindSetup
		if p, err = s.Store.Bootstrap(ctx, who, nil, s.Now()); errors.Is(err, ErrExists) {
			s.Metrics.link(kind, false)
			return Staff{}, "invite_invalid", nil
		}
	} else {
		p, err = s.Store.Redeem(ctx, hash, who, nil, s.Now())
	}
	s.Metrics.link(kind, err == nil)
	switch {
	case errors.Is(err, ErrNotFound):
		return Staff{}, "invite_invalid", nil
	case errors.Is(err, ErrExists):
		return Staff{}, "already_staff", nil
	case err != nil:
		return Staff{}, "", err
	}
	s.record(ctx, p, joined, "", "")
	return p, "", nil
}

func (s *server) logout(w http.ResponseWriter, r *http.Request) {
	r, done := lasting(r)
	defer done()
	if c, err := r.Cookie(s.cookie("", 0).Name); err == nil {
		if err := s.Store.DeleteSession(r.Context(), Hash(c.Value)); err != nil {
			s.storeErr(w, err) // the session still lives, so do not claim otherwise
			return
		}
	}
	http.SetCookie(w, s.cookie("", -1))
	w.WriteHeader(http.StatusNoContent)
}

type staffHandler func(w http.ResponseWriter, r *http.Request, who Staff)

// known reports whether the portal still takes the way this person signed in.
func (s *server) known(who Staff) bool {
	if who.Local() {
		return s.Local
	}
	return s.SignIn != nil && who.Issuer == s.Issuer
}

// person finds who sent the request, as they are now. It answers when nobody is signed in.
func (s *server) person(w http.ResponseWriter, r *http.Request) (Staff, bool) {
	c, err := r.Cookie(s.cookie("", 0).Name)
	if err != nil {
		fail(w, http.StatusUnauthorized, "signed_out")
		return Staff{}, false
	}
	who, err := s.Store.UseSession(r.Context(), Hash(c.Value), SessionIdle, s.Now())
	if errors.Is(err, ErrNotFound) || (err == nil && !s.known(who)) {
		fail(w, http.StatusUnauthorized, "signed_out")
		return Staff{}, false
	}
	if err != nil {
		s.storeErr(w, err)
		return Staff{}, false
	}
	own, err := s.Store.Roles(r.Context())
	if err != nil {
		s.storeErr(w, err)
		return Staff{}, false
	}
	who.Roles = Roles{}
	for _, o := range own {
		who.Roles[o.ID] = o.Permissions
	}
	return who, true
}

// allowed answers when the person may not do p on game. A game they cannot see answers like one that does
// not exist, so ids cannot be probed.
func allowed(w http.ResponseWriter, who Staff, p Permission, game string) bool {
	switch {
	case !who.Can(PermView, game):
		fail(w, http.StatusNotFound, "not_found")
	case !who.Can(p, game):
		fail(w, http.StatusForbidden, "forbidden")
	default:
		return true
	}
	return false
}

// again looks at the person once more, for a request that had to wait: for its body, for another request
// or for a gateway. They may have been blocked meanwhile.
func (s *server) again(w http.ResponseWriter, r *http.Request, p Permission, game string) (Staff, bool) {
	who, ok := s.person(w, r)
	return who, ok && allowed(w, who, p, game)
}

// arrived reads the first 64 KiB of the body, which is all of it for everything but drafts.
func arrived(w http.ResponseWriter, r *http.Request) bool {
	var start bytes.Buffer
	if _, err := io.CopyN(&start, r.Body, maxBody+1); err != nil && !errors.Is(err, io.EOF) {
		invalid(w, "the body did not arrive")
		return false
	}
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(&start, r.Body), r.Body}
	return true
}

func (s *server) signedIn(next staffHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		who, ok := s.person(w, r)
		if ok && r.ContentLength != 0 { // a sender can make a body last, so look at them again after it
			if ok = arrived(w, r); ok {
				who, ok = s.person(w, r)
			}
		}
		if ok {
			next(w, r, who)
		}
	}
}

func (s *server) onPortal(p Permission, next staffHandler) http.HandlerFunc {
	return s.signedIn(func(w http.ResponseWriter, r *http.Request, who Staff) {
		if !who.CanPortal(p) {
			fail(w, http.StatusForbidden, "forbidden")
			return
		}
		r, done := lasting(r)
		defer done()
		next(w, r, who)
	})
}

// onGame loads the game in the path.
func (s *server) onGame(p Permission, next func(http.ResponseWriter, *http.Request, Staff, Game)) http.HandlerFunc {
	return s.signedIn(func(w http.ResponseWriter, r *http.Request, who Staff) {
		id := r.PathValue("id")
		if !allowed(w, who, p, id) {
			return
		}
		if p == PermDraft { // each of them stores a whole document
			if !s.limits.allow(r.Context(), s.limits.drafts, who, refusedDrafts) {
				fail(w, http.StatusTooManyRequests, "too_many_drafts")
				return
			}
		}
		g, err := s.Store.Game(r.Context(), id)
		if err != nil {
			s.storeErr(w, err)
			return
		}
		r, leave := withPlace(r)
		defer leave()
		next(w, r, who, g)
	})
}

func (s *server) session(w http.ResponseWriter, _ *http.Request, who Staff) {
	reply(w, http.StatusOK, map[string]any{"id": who.ID, "login": who.Login, "local": who.Local(), "permissions": who.Permissions(AllGames)})
}

// ---- games

type gameView struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Permissions []Permission `json:"permissions"`
	Approval    bool         `json:"approval"`
	// Only for people who manage games. The key itself is never sent.
	URL   string `json:"url,omitempty"`
	KeyID string `json:"key_id,omitempty"`
}

func view(g Game, who Staff) gameView {
	v := gameView{ID: g.ID, Name: g.Name, Permissions: who.Permissions(g.ID), Approval: g.Approval}
	if who.CanPortal(PermManageGames) {
		v.URL, v.KeyID = g.URL, g.KeyID
	}
	return v
}

func (s *server) listGames(w http.ResponseWriter, r *http.Request, who Staff) {
	all, err := s.Store.ListGames(r.Context())
	if err != nil {
		s.storeErr(w, err)
		return
	}
	out := []gameView{}
	for _, g := range all {
		if who.Can(PermView, g.ID) {
			out = append(out, view(g, who))
		}
	}
	reply(w, http.StatusOK, map[string]any{"games": out})
}

// Status is the result of a connection check.
type Status struct {
	State   string       `json:"state"` // ok, unreachable, key_refused, unexpected
	Version *liveVersion `json:"manifest_version,omitempty"`
}

// gameStatus asks the gateway for its active manifest version, which proves the address and the key.
func (s *server) gameStatus(w http.ResponseWriter, r *http.Request, who Staff, g Game) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	code, body, err := s.call(ctx, who, g, s.limits.reads, Request{Method: http.MethodGet, Path: manifestPath,
		Large: func(ctx context.Context) error { return s.limits.room(ctx, who, g) }})
	st := Status{State: "unexpected"}
	switch {
	case errors.Is(err, errBusy) || errors.Is(err, errSlowDown):
		s.noAnswer(w, g, err)
		return
	case errors.Is(err, errTooLarge):
	case err != nil:
		st.State = "unreachable"
	case code == http.StatusUnauthorized:
		st.State = "key_refused"
	case code == http.StatusOK:
		if v, ok := readLive(body); ok {
			st = Status{State: "ok", Version: &v}
		}
	}
	if st.State != "ok" {
		s.Log.Warn("gateway check", "game", g.ID, "state", st.State, "status", code, "err", err)
	}
	reply(w, http.StatusOK, st)
}

type gameInput struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	URL      string `json:"url"`
	KeyID    string `json:"key_id"`
	AdminKey string `json:"admin_key"`
	Approval *bool  `json:"approval"` // left out: no, or keep it
}

var gameID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

func (s *server) check(in gameInput) string {
	switch {
	case !gameID.MatchString(in.ID):
		return "id: 1 to 40 lowercase letters, digits and dashes"
	case strings.TrimSpace(in.Name) == "" || len(in.Name) > 100 || strings.ContainsFunc(in.Name, unicode.IsControl):
		return "name: 1 to 100 characters"
	case in.KeyID == "" || len(in.KeyID) > 100 || strings.ContainsFunc(in.KeyID, func(r rune) bool { return r <= ' ' || r >= 0x7f }):
		return "key_id: 1 to 100 printable characters without spaces"
	}
	if err := CheckGatewayURL(in.URL, s.AllowHTTPGateway); err != nil {
		return "url: " + err.Error()
	}
	return ""
}

func (s *server) createGame(w http.ResponseWriter, r *http.Request, who Staff) {
	var in gameInput
	if !decode(w, r, &in) {
		return
	}
	problem := s.check(in)
	if problem == "" && in.AdminKey == "" {
		problem = "admin_key: required"
	}
	if problem != "" {
		invalid(w, problem)
		return
	}
	sealed, err := s.seal(r.Context(), in.ID, []byte(in.AdminKey))
	if err != nil {
		s.storeErr(w, err)
		return
	}
	g := Game{ID: in.ID, Name: in.Name, URL: in.URL, KeyID: in.KeyID, SealedKey: sealed, Approval: in.Approval != nil && *in.Approval, CreatedAt: s.Now()}
	if err := s.Store.CreateGame(r.Context(), g); err != nil {
		s.storeErr(w, err)
		return
	}
	s.record(r.Context(), who, "game.create", g.ID, g.URL)
	reply(w, http.StatusCreated, view(g, who))
}

// seal encrypts for the database, with the key that may write there. From the second replacement of the secret
// on, that is still the second key until --reseal has run. The store checks it again.
func (s *server) seal(ctx context.Context, name string, plain []byte) ([]byte, error) {
	key, err := s.Store.WriteKey(ctx)
	if err != nil {
		return nil, err
	}
	return s.Vault.SealFor(key, name, plain)
}

func (s *server) updateGame(w http.ResponseWriter, r *http.Request, who Staff) {
	var in gameInput
	if !decode(w, r, &in) {
		return
	}
	id := r.PathValue("id")
	if in.ID != "" && in.ID != id {
		invalid(w, "id: cannot be changed")
		return
	}
	in.ID = id
	if problem := s.check(in); problem != "" {
		invalid(w, problem)
		return
	}
	g, err := s.Store.Game(r.Context(), id)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	// A signature does not name the host, so requests signed with this key and sent to another
	// address could be passed on to the real gateway. Whoever moves a game must know its key.
	if in.URL != g.URL && in.AdminKey == "" {
		invalid(w, "admin_key: enter it again to change the address")
		return
	}
	g.Name, g.URL, g.KeyID, g.SealedKey = in.Name, in.URL, in.KeyID, nil
	detail := g.URL
	if in.AdminKey != "" { // left out: the store keeps the key it has by then
		if g.SealedKey, err = s.seal(r.Context(), id, []byte(in.AdminKey)); err != nil {
			s.storeErr(w, err)
			return
		}
		detail += " (new admin key)"
	}
	if in.Approval != nil && *in.Approval != g.Approval {
		g.Approval = *in.Approval
		detail += " (second person to publish: " + strconv.FormatBool(g.Approval) + ")"
	}
	if err := s.Store.UpdateGame(r.Context(), g); err != nil {
		s.storeErr(w, err)
		return
	}
	s.record(r.Context(), who, "game.update", id, detail)
	reply(w, http.StatusOK, view(g, who))
}

func (s *server) deleteGame(w http.ResponseWriter, r *http.Request, who Staff) {
	id := r.PathValue("id")
	if err := s.Store.DeleteGame(r.Context(), id); err != nil {
		s.storeErr(w, err)
		return
	}
	s.record(r.Context(), who, "game.delete", id, "")
	w.WriteHeader(http.StatusNoContent)
}

// ---- staff

type staffView struct {
	ID        string    `json:"id"`
	Login     string    `json:"login"`
	Access    Access    `json:"access"`
	Disabled  bool      `json:"disabled"`
	Local     bool      `json:"local"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *server) listStaff(w http.ResponseWriter, r *http.Request, _ Staff) {
	all, err := s.Store.ListStaff(r.Context())
	if err != nil {
		s.storeErr(w, err)
		return
	}
	out := []staffView{}
	for _, p := range all {
		out = append(out, staffView{ID: p.ID, Login: p.Login, Access: p.Access, Disabled: p.Disabled, Local: p.Local(), CreatedAt: p.CreatedAt})
	}
	reply(w, http.StatusOK, map[string]any{"staff": out})
}

// target finds the person in the path and refuses one who may do more than who.
func (s *server) target(w http.ResponseWriter, r *http.Request, who Staff) (Staff, bool) {
	all, err := s.Store.ListStaff(r.Context())
	if err != nil {
		s.storeErr(w, err)
		return Staff{}, false
	}
	for _, p := range all {
		if p.ID != r.PathValue("id") {
			continue
		}
		if !who.Covers(p.Access) {
			fail(w, http.StatusForbidden, "above_you")
			return Staff{}, false
		}
		return p, true
	}
	fail(w, http.StatusNotFound, "not_found")
	return Staff{}, false
}

// checkAccess refuses unknown roles, unknown games and more than who has, and answers when it does.
func (s *server) checkAccess(w http.ResponseWriter, r *http.Request, who Staff, a Access) bool {
	if a == nil {
		invalid(w, "access: required, a map of game id (or *) to role")
		return false
	}
	for game, role := range a {
		if !who.Roles.valid(role) {
			invalid(w, "access: unknown role "+strconv.Quote(role))
			return false
		}
		if game == AllGames {
			continue
		}
		err := ErrNotFound
		if gameID.MatchString(game) {
			_, err = s.Store.Game(r.Context(), game)
		}
		if errors.Is(err, ErrNotFound) {
			invalid(w, "access: unknown game "+strconv.Quote(game))
			return false
		} else if err != nil {
			s.storeErr(w, err)
			return false
		}
	}
	if !who.Covers(a) {
		fail(w, http.StatusForbidden, "above_you")
		return false
	}
	return true
}

func describe(a Access) string { b, _ := json.Marshal(a); return string(b) }

func (s *server) updateStaff(w http.ResponseWriter, r *http.Request, who Staff) {
	var in struct {
		Access   Access `json:"access"`
		Disabled bool   `json:"disabled"`
	}
	if !decode(w, r, &in) || !s.checkAccess(w, r, who, in.Access) {
		return
	}
	p, ok := s.target(w, r, who)
	if !ok {
		return
	}
	if err := s.Store.UpdateStaff(r.Context(), who.ID, p.ID, in.Access, in.Disabled); err != nil {
		s.storeErr(w, err)
		return
	}
	s.record(r.Context(), who, "staff.update", "", p.Login+" access "+describe(in.Access)+" disabled "+strconv.FormatBool(in.Disabled))
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) createInvite(w http.ResponseWriter, r *http.Request, who Staff) {
	var in struct {
		Access Access `json:"access"`
	}
	if !decode(w, r, &in) || !s.checkAccess(w, r, who, in.Access) {
		return
	}
	if len(in.Access) == 0 {
		invalid(w, "access: give at least one role")
		return
	}
	code := NewToken()
	inv := Invite{Hash: Hash(code), Access: in.Access, CreatedBy: who.ID, Expires: s.Now().Add(InviteTTL)}
	if err := s.Store.CreateInvite(r.Context(), inv); err != nil {
		s.storeErr(w, err)
		return
	}
	s.record(r.Context(), who, "staff.invite", "", "access "+describe(in.Access))
	// The code is in the fragment, which a browser never sends, so it stays out of access logs.
	reply(w, http.StatusCreated, map[string]any{"link": s.PublicURL + "/#/join/" + code, "expires": inv.Expires})
}

func (s *server) readLog(w http.ResponseWriter, r *http.Request, _ Staff) {
	var before int64
	if q := r.URL.Query().Get("before"); q != "" {
		n, err := strconv.ParseInt(q, 10, 64)
		if err != nil || n < 1 {
			invalid(w, "before: a positive number")
			return
		}
		before = n
	}
	entries, err := s.Store.Log(r.Context(), before, 100)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	type entry struct {
		ID     int64     `json:"id"`
		Time   time.Time `json:"time"`
		Staff  string    `json:"staff_id"` // a login can come back as another person's
		Login  string    `json:"login"`
		Action string    `json:"action"`
		Game   string    `json:"game,omitempty"`
		Detail string    `json:"detail,omitempty"`
	}
	out := []entry{}
	for _, e := range entries {
		out = append(out, entry{e.ID, e.Time, e.StaffID, e.Login, e.Action, e.Game, e.Detail})
	}
	reply(w, http.StatusOK, map[string]any{"entries": out})
}
