package portal

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/auth"
)

// reads are the gateway endpoints a person who can see a game may read, by the name the browser
// uses. The list is fixed and only the named parameters pass, so the portal is not an open door
// to the rest of the admin API.
var reads = map[string]struct {
	path   string
	params []string
}{
	"tools":    {manifestPath, nil},
	"versions": {manifestPath + "/versions", nil},
	"switches": {switchesPath, nil},
	"usage":    {"/v1/studio/admin/usage", []string{"hours"}},
	"activity": {activityPath, []string{"player", "tool", "outcome", "since", "before", "limit"}},
	"players":  {"/v1/studio/admin/players", []string{"minutes", "limit"}},
	"clients":  {"/v1/studio/admin/relay/clients", []string{"limit"}},
	"agents":   {"/v1/studio/admin/grants", []string{"player", "cursor", "limit"}},
	"economy":  {"/v1/studio/admin/economy", []string{"days"}},
	"group":    {"/v1/studio/admin/player-groups", []string{"player"}},
}

const (
	activityPath = "/v1/studio/admin/activity"
	manifestPath = "/v1/studio/manifest"
	switchesPath = "/v1/studio/switches"
)

// MaxExport is the most events one export holds.
const MaxExport = 5000

// exportTime is less than the server's write timeout, so that a slow gateway gives a clean error.
const exportTime = 35 * time.Second

func pick(q url.Values, names []string) string {
	out := url.Values{}
	for _, n := range names {
		if v := q.Get(n); v != "" {
			out.Set(n, v)
		}
	}
	if len(out) == 0 {
		return ""
	}
	return "?" + out.Encode()
}

// call asks a gateway. Everything the portal wants from one passes here.
func (s *server) call(ctx context.Context, who Staff, g Game, limit auth.RateLimiter, q Request) (int, []byte, error) {
	if !s.limits.allow(ctx, limit, who, refusedSlowDown) {
		return 0, nil, fmt.Errorf("%w: %w", errNotSent, errSlowDown)
	}
	code, body, err := s.Gateways.Call(ctx, g, who.Login, q)
	s.Metrics.gatewayCall(ctx, code, err)
	return code, body, err
}

// ask reads from the gateway and answers for every failure.
func (s *server) ask(w http.ResponseWriter, r *http.Request, who Staff, g Game, path string) ([]byte, bool) {
	return s.send(w, r, who, g, Request{Method: http.MethodGet, Path: path})
}

// send is ask for any request that changes nothing on the gateway. See change for the others.
func (s *server) send(w http.ResponseWriter, r *http.Request, who Staff, g Game, q Request) ([]byte, bool) {
	if q.Large == nil {
		q.Large = func(context.Context) error { return s.limits.room(r.Context(), who, g) }
	}
	code, body, err := s.call(r.Context(), who, g, s.limits.reads, q)
	switch {
	case err != nil:
		s.noAnswer(w, g, err)
	case done(code):
		return body, true
	default:
		s.refused(w, g, code, body)
	}
	return nil, false
}

func done(code int) bool {
	return code == http.StatusOK || code == http.StatusCreated || code == http.StatusNoContent
}

// noAnswer answers for a call that failed on the way.
func (s *server) noAnswer(w http.ResponseWriter, g Game, err error) {
	switch {
	case errors.Is(err, errSlowDown):
		fail(w, http.StatusTooManyRequests, "slow_down")
	case errors.Is(err, errBusy):
		fail(w, http.StatusServiceUnavailable, "busy")
	default:
		s.Log.Warn("gateway call", "game", g.ID, "err", err)
		fail(w, http.StatusBadGateway, "gateway_unreachable")
	}
}

// refused answers for a call that the gateway did not carry out. Its 401 is about the game's key and
// must not look like the person's own session ended, so it becomes a 502.
func (s *server) refused(w http.ResponseWriter, g Game, code int, body []byte) {
	var e struct {
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(body, &e)
	detail := cut(e.Detail)
	switch code {
	case http.StatusBadRequest:
		if detail == "" {
			detail = "the gateway refused a value"
		}
		invalid(w, detail)
	case http.StatusUnprocessableEntity: // a manifest with mistakes, and the detail lists them
		reply(w, http.StatusUnprocessableEntity, map[string]string{"error": "invalid_manifest", "detail": strings.TrimPrefix(detail, "manifeststore: invalid manifest: ")})
	case http.StatusUnauthorized:
		s.Log.Warn("gateway call", "game", g.ID, "status", code) // the metric cannot say which game
		fail(w, http.StatusBadGateway, "gateway_key_refused")
	case http.StatusNotFound:
		fail(w, http.StatusNotFound, "not_available")
	case http.StatusServiceUnavailable:
		fail(w, http.StatusBadGateway, "gateway_busy")
	default:
		s.Log.Warn("gateway call", "game", g.ID, "status", code)
		fail(w, http.StatusBadGateway, "gateway_error")
	}
}

// act is something that changes a game's gateway.
type act struct {
	Request
	needs        Permission
	name, detail string // for the staff log
}

// change does a. It looks at the person once more right before, because they may have been blocked while
// the request waited. From then on it is not stopped when the browser leaves, so the staff log always has
// what happened. The caller notes success there. An answer that leaves open what happened is noted here.
func (s *server) change(w http.ResponseWriter, r *http.Request, g Game, a act) (who Staff, body []byte, ok bool) {
	if who, ok = s.again(w, r, a.needs, g.ID); !ok {
		return who, nil, false
	}
	code, body, err := s.call(context.WithoutCancel(r.Context()), who, g, s.limits.changes, a.Request)
	switch {
	case errors.Is(err, errNotSent):
		s.noAnswer(w, g, err)
	case err == nil && done(code):
		return who, body, true
	case err == nil && code >= 400 && code < 500:
		s.refused(w, g, code, body)
	default:
		s.Log.Warn("no clear answer from a gateway", "game", g.ID, "action", a.name, "status", code, "err", err)
		s.unclear(w, r, who, g, a)
	}
	return who, nil, false
}

func (s *server) unclear(w http.ResponseWriter, r *http.Request, who Staff, g Game, a act) {
	s.record(r.Context(), who, a.name, g.ID, a.detail+" (no clear answer from the gateway, it may have happened)")
	fail(w, http.StatusBadGateway, "unclear")
}

func (s *server) read(w http.ResponseWriter, r *http.Request, who Staff, g Game) {
	view, ok := reads[r.PathValue("view")]
	if !ok {
		fail(w, http.StatusNotFound, "not_found")
		return
	}
	body, ok := s.ask(w, r, who, g, view.path+pick(r.URL.Query(), view.params))
	if !ok {
		return
	}
	if !json.Valid(body) {
		fail(w, http.StatusBadGateway, "gateway_error")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body) //nolint:gosec // JSON from the game's gateway, served as JSON with nosniff
}

func (s *server) revokeAgent(w http.ResponseWriter, r *http.Request, _ Staff, g Game) {
	id, player := r.PathValue("grant"), r.URL.Query().Get("player")
	if player == "" {
		invalid(w, "player: required")
		return
	}
	path := "/v1/studio/admin/grants/" + url.PathEscape(id) + "?" + url.Values{"player": {player}}.Encode()
	a := act{Request{Method: http.MethodDelete, Path: path}, PermRevoke, "agent.revoke", "player " + player + " agent " + id}
	who, _, ok := s.change(w, r, g, a)
	if !ok {
		return
	}
	s.record(r.Context(), who, a.name, g.ID, a.detail)
	w.WriteHeader(http.StatusNoContent)
}

// cell keeps a spreadsheet from running a value as a formula. Player ids come from outside.
func cell(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}

type event struct {
	Time    time.Time `json:"time"`
	Player  string    `json:"player"`
	Tool    string    `json:"tool"`
	Tier    string    `json:"tier"`
	Outcome string    `json:"outcome"`
	Code    string    `json:"code"`
	Args    string    `json:"args_sha256"`
}

// events is one page of them. More than were asked for would take many times their size in memory.
type events []event

const exportPage = 200

func (e *events) UnmarshalJSON(b []byte) error {
	d := json.NewDecoder(bytes.NewReader(b))
	if t, err := d.Token(); err != nil || t != json.Delim('[') {
		return errors.New("portal: not a list of events")
	}
	for d.More() {
		var one event
		if len(*e) == exportPage {
			return errors.New("portal: more events than asked for")
		} else if err := d.Decode(&one); err != nil {
			return err
		}
		*e = append(*e, one)
	}
	return nil
}

// export writes the filtered activity as CSV, newest first, up to MaxExport events. It is built
// in memory first, so a gateway that fails halfway gives an error and not half a file.
func (s *server) export(w http.ResponseWriter, r *http.Request, who Staff, g Game) {
	if !s.room(w, r, who, g) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), exportTime)
	defer cancel()
	r = r.WithContext(ctx)
	q := r.URL.Query()
	q.Del("before")
	q.Set("limit", strconv.Itoa(exportPage))
	var buf bytes.Buffer
	out := csv.NewWriter(&buf)
	_ = out.Write([]string{"time", "player", "tool", "tier", "outcome", "code", "args_sha256"})
	for range MaxExport / exportPage {
		body, ok := s.ask(w, r, who, g, activityPath+pick(q, reads["activity"].params))
		if !ok {
			return
		}
		var page struct {
			Events events `json:"events"`
			Next   int64  `json:"next_before"`
		}
		if json.Unmarshal(body, &page) != nil || buf.Len()+len(body) > maxAnswer {
			fail(w, http.StatusBadGateway, "gateway_error")
			return
		}
		for _, e := range page.Events {
			_ = out.Write([]string{e.Time.UTC().Format(time.RFC3339), cell(e.Player), cell(e.Tool), cell(e.Tier), cell(e.Outcome), cell(e.Code), cell(e.Args)})
		}
		out.Flush()
		if page.Next == 0 || len(page.Events) == 0 {
			break
		}
		q.Set("before", strconv.FormatInt(page.Next, 10))
	}
	s.record(r.Context(), who, "activity.export", g.ID, "")
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+g.ID+`-activity.csv"`)
	_, _ = w.Write(buf.Bytes()) //nolint:gosec // a download with nosniff, never rendered
}
