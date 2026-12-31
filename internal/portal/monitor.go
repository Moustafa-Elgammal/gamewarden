package portal

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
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
}

const (
	activityPath = "/v1/studio/admin/activity"
	manifestPath = "/v1/studio/manifest"
	switchesPath = "/v1/studio/switches"
)

// MaxExport is the most events one export holds.
const MaxExport = 5000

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

// ask calls the gateway and answers for every failure. The gateway's 401 is about the game's key
// and must not look like the person's own session ended, so it becomes a 502.
func (s *server) ask(w http.ResponseWriter, r *http.Request, who Staff, g Game, method, path string) ([]byte, bool) {
	return s.send(w, r, who, g, method, path, "", nil)
}

// send is ask with a body.
func (s *server) send(w http.ResponseWriter, r *http.Request, who Staff, g Game, method, path, contentType string, body []byte) ([]byte, bool) {
	code, body, err := s.Gateways.Call(r.Context(), g, who.Login, method, path, contentType, body)
	if err != nil {
		s.Log.Warn("gateway call", "game", g.ID, "err", err)
		fail(w, http.StatusBadGateway, "gateway_unreachable")
		return nil, false
	}
	switch code {
	case http.StatusOK, http.StatusCreated, http.StatusNoContent:
		return body, true
	case http.StatusBadRequest:
		var e struct {
			Detail string `json:"detail"`
		}
		_ = json.Unmarshal(body, &e)
		if e.Detail == "" {
			e.Detail = "the gateway refused a value"
		}
		invalid(w, e.Detail)
	case http.StatusUnprocessableEntity: // a manifest with mistakes, and the detail lists them
		var e struct {
			Detail string `json:"detail"`
		}
		_ = json.Unmarshal(body, &e)
		reply(w, http.StatusUnprocessableEntity, map[string]string{"error": "invalid_manifest", "detail": strings.TrimPrefix(e.Detail, "manifeststore: invalid manifest: ")})
	case http.StatusUnauthorized:
		fail(w, http.StatusBadGateway, "gateway_key_refused")
	case http.StatusNotFound:
		fail(w, http.StatusNotFound, "not_available")
	case http.StatusServiceUnavailable:
		fail(w, http.StatusBadGateway, "gateway_busy")
	default:
		s.Log.Warn("gateway call", "game", g.ID, "status", code)
		fail(w, http.StatusBadGateway, "gateway_error")
	}
	return nil, false
}

func (s *server) read(w http.ResponseWriter, r *http.Request, who Staff, g Game) {
	view, ok := reads[r.PathValue("view")]
	if !ok {
		fail(w, http.StatusNotFound, "not_found")
		return
	}
	body, ok := s.ask(w, r, who, g, http.MethodGet, view.path+pick(r.URL.Query(), view.params))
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

func (s *server) revokeAgent(w http.ResponseWriter, r *http.Request, who Staff, g Game) {
	id, player := r.PathValue("grant"), r.URL.Query().Get("player")
	if player == "" {
		invalid(w, "player: required")
		return
	}
	path := "/v1/studio/admin/grants/" + url.PathEscape(id) + "?" + url.Values{"player": {player}}.Encode()
	if _, ok := s.ask(w, r, who, g, http.MethodDelete, path); !ok {
		return
	}
	s.record(r.Context(), who, "agent.revoke", g.ID, "player "+player+" agent "+id)
	w.WriteHeader(http.StatusNoContent)
}

// cell keeps a spreadsheet from running a value as a formula. Player ids come from outside.
func cell(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}

// export writes the filtered activity as CSV, newest first, up to MaxExport events. It is built
// in memory first, so a gateway that fails halfway gives an error and not half a file.
func (s *server) export(w http.ResponseWriter, r *http.Request, who Staff, g Game) {
	q := r.URL.Query()
	q.Del("before")
	q.Set("limit", "200")
	var buf bytes.Buffer
	out := csv.NewWriter(&buf)
	_ = out.Write([]string{"time", "player", "tool", "tier", "outcome", "code", "args_sha256"})
	for n := 0; n < MaxExport; {
		body, ok := s.ask(w, r, who, g, http.MethodGet, activityPath+pick(q, reads["activity"].params))
		if !ok {
			return
		}
		var page struct {
			Events []struct {
				Time    time.Time `json:"time"`
				Player  string    `json:"player"`
				Tool    string    `json:"tool"`
				Tier    string    `json:"tier"`
				Outcome string    `json:"outcome"`
				Code    string    `json:"code"`
				Args    string    `json:"args_sha256"`
			} `json:"events"`
			Next int64 `json:"next_before"`
		}
		if json.Unmarshal(body, &page) != nil {
			fail(w, http.StatusBadGateway, "gateway_error")
			return
		}
		for _, e := range page.Events {
			_ = out.Write([]string{e.Time.UTC().Format(time.RFC3339), cell(e.Player), cell(e.Tool), cell(e.Tier), cell(e.Outcome), cell(e.Code), cell(e.Args)})
		}
		n += len(page.Events)
		if page.Next == 0 || len(page.Events) == 0 {
			break
		}
		q.Set("before", strconv.FormatInt(page.Next, 10))
	}
	out.Flush()
	s.record(r.Context(), who, "activity.export", g.ID, "")
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+g.ID+`-activity.csv"`)
	_, _ = w.Write(buf.Bytes()) //nolint:gosec // a download with nosniff, never rendered
}
