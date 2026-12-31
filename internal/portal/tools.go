package portal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// maxDocument is the largest manifest a gateway takes. In a JSON string it can grow, so the
// request may be larger.
const (
	maxDocument     = 1 << 20
	maxDocumentBody = 3 * maxDocument
	maxTitle        = 100
	maxChanges      = 100
)

// ---- stop and start

// setSwitch stops or starts a tool, a player or the whole game. It never waits for approval.
func (s *server) setSwitch(w http.ResponseWriter, r *http.Request, _ Staff, g Game) {
	var in struct {
		Tool   string `json:"tool"`
		Player string `json:"player"`
		Reason string `json:"reason"`
		Stop   *bool  `json:"stop"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Stop == nil { // an empty body must not stop or start the whole game
		invalid(w, "stop: true or false")
		return
	}
	body, _ := json.Marshal(map[string]string{"tool": in.Tool, "player": in.Player, "reason": in.Reason})
	method, action := http.MethodDelete, "tool.start"
	if *in.Stop {
		method, action = http.MethodPut, "tool.stop"
	}
	target := "every tool"
	if in.Tool != "" {
		target = "tool " + in.Tool
	}
	if in.Player != "" {
		target += " for player " + in.Player
	}
	if in.Reason != "" {
		target += ": " + in.Reason
	}
	a := act{Request{Method: method, Path: switchesPath, Body: body, Type: "application/json"}, PermStop, action, target}
	who, _, ok := s.change(w, r, g, a)
	if !ok {
		return
	}
	s.record(r.Context(), who, a.name, g.ID, a.detail)
	w.WriteHeader(http.StatusNoContent)
}

// ---- versions

const versionPath = manifestPath + "/versions/"

// version is the one in the path. It answers when there is none.
func version(w http.ResponseWriter, r *http.Request) (string, bool) {
	id, err := strconv.ParseInt(r.PathValue("version"), 10, 64)
	if err != nil || id < 1 {
		fail(w, http.StatusNotFound, "not_found")
		return "", false
	}
	return strconv.FormatInt(id, 10), true
}

func (s *server) readVersion(w http.ResponseWriter, r *http.Request, who Staff, g Game) {
	v, ok := version(w, r)
	if !ok {
		return
	}
	if body, ok := s.ask(w, r, who, g, versionPath+v); ok {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body) //nolint:gosec // JSON from the game's gateway, served as JSON with nosniff
	}
}

// indents reports whether src stays under limit when json.Indent spreads it out with two spaces. Deep
// nesting makes a small document huge.
func indents(src []byte, limit int) bool {
	size, depth, quoted := len(src), 0, false
	for i := 0; i < len(src) && size <= limit; i++ {
		switch c := src[i]; {
		case quoted && c == '\\':
			i++
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '{' || c == '[':
			depth++
			size += 1 + 2*depth
		case c == '}' || c == ']':
			depth--
			size += 1 + 2*depth
		case c == ',':
			size += 1 + 2*depth
		case c == ':':
			size++
		}
	}
	return size <= limit
}

// versionFile is a version's manifest as a file that can be edited and uploaded again.
func (s *server) versionFile(w http.ResponseWriter, r *http.Request, who Staff, g Game) {
	v, ok := version(w, r)
	if !ok {
		return
	}
	body, ok := s.ask(w, r, who, g, versionPath+v)
	if !ok {
		return
	}
	var got struct {
		Manifest json.RawMessage `json:"manifest"`
	}
	if json.Unmarshal(body, &got) != nil || len(got.Manifest) == 0 {
		fail(w, http.StatusBadGateway, "gateway_error")
		return
	}
	file := []byte(got.Manifest)
	if indents(file, maxAnswer) {
		var out bytes.Buffer
		_ = json.Indent(&out, file, "", "  ") // it was valid JSON above
		file = out.Bytes()
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="`+g.ID+"-tools-v"+v+`.json"`)
	_, _ = w.Write(file) //nolint:gosec // a download with nosniff, never rendered
}

// rollBack makes an older version live again. Every version a gateway holds has been live before,
// so this does not wait for a second person either.
func (s *server) rollBack(w http.ResponseWriter, r *http.Request, _ Staff, g Game) {
	v, ok := version(w, r)
	if !ok {
		return
	}
	err := s.Store.Exclusive(r.Context(), g.ID, func(ctx context.Context) error {
		g, err := s.Store.Game(ctx, g.ID) // its address or key may be new by now
		if err != nil {
			return err
		}
		a := act{Request{Method: http.MethodPost, Path: versionPath + v + "/activate"}, PermPublish, "tools.rollback", "version " + v}
		if who, _, ok := s.change(w, r, g, a); ok {
			s.record(ctx, who, a.name, g.ID, a.detail)
			w.WriteHeader(http.StatusNoContent)
		}
		return nil
	})
	if err != nil {
		s.storeErr(w, err)
	}
}

type liveVersion struct {
	ID    int64  `json:"id"`
	SHA   string `json:"sha256"`
	Tools int    `json:"tools"`
}

// readLive finds the active version in the gateway's answer to manifestPath.
func readLive(body []byte) (liveVersion, bool) {
	var got struct {
		Version liveVersion `json:"version"`
	}
	err := json.Unmarshal(body, &got)
	return got.Version, err == nil && got.Version.ID > 0 && len(got.Version.SHA) <= 64
}

// live asks the gateway which version is active. It is part of publishing, which must not wait for a
// place. Exclusive lets only a few do that at a time.
func (s *server) live(w http.ResponseWriter, r *http.Request, who Staff, g Game) (liveVersion, bool) {
	body, ok := s.send(w, r, who, g, Request{Method: http.MethodGet, Path: manifestPath, Large: func(context.Context) error { return nil }})
	if !ok {
		return liveVersion{}, false
	}
	v, ok := readLive(body)
	if !ok {
		fail(w, http.StatusBadGateway, "gateway_error")
	}
	return v, ok
}

// ---- changes

type changeView struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	State     string    `json:"state"`
	Rev       int       `json:"rev"`
	Tools     int       `json:"tools"`
	Base      int64     `json:"base"`
	Author    string    `json:"author"`
	UpdatedBy string    `json:"updated_by"`
	UpdatedAt time.Time `json:"updated_at"`
	Version   int64     `json:"version,omitempty"`
	// Publish says whether this person may publish it: yes, or why not (forbidden, second_person).
	Publish  string          `json:"publish,omitempty"`
	Manifest json.RawMessage `json:"manifest,omitempty"`
}

// mayPublish is empty when who may publish c, or the reason they may not.
func mayPublish(c Change, who Staff, g Game) string {
	switch {
	case !who.Can(PermPublish, g.ID):
		return "forbidden"
	case g.Approval && slices.Contains(c.Editors, who.ID):
		return "second_person"
	}
	return ""
}

func viewChange(c Change, who Staff, g Game) changeView {
	v := changeView{ID: c.ID, Title: c.Title, State: c.State, Rev: c.Rev, Tools: c.Tools, Base: c.Base, Author: c.Author,
		UpdatedBy: c.UpdatedBy, UpdatedAt: c.UpdatedAt, Version: c.Version, Manifest: c.Doc}
	if c.State == Draft {
		if v.Publish = mayPublish(c, who, g); v.Publish == "" {
			v.Publish = "yes"
		}
	}
	return v
}

func (s *server) listChanges(w http.ResponseWriter, r *http.Request, who Staff, g Game) {
	all, err := s.Store.ListChanges(r.Context(), g.ID, maxChanges)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	out := []changeView{}
	for _, c := range all {
		out = append(out, viewChange(c, who, g))
	}
	reply(w, http.StatusOK, map[string]any{"changes": out})
}

func (s *server) readChange(w http.ResponseWriter, r *http.Request, who Staff, g Game) {
	if !s.room(w, r, who, g) {
		return
	}
	c, err := s.Store.Change(r.Context(), g.ID, r.PathValue("change"))
	if err != nil {
		s.storeErr(w, err)
		return
	}
	reply(w, http.StatusOK, viewChange(c, who, g))
}

type changeInput struct {
	Title    string `json:"title"`
	Document string `json:"document"` // the whole manifest
	Format   string `json:"format"`   // json (default) or yaml
	Base     int64  `json:"base"`     // the version the person compared it with
	Rev      int    `json:"rev"`      // the revision the person has seen
}

// readInput decodes a change and has the gateway check its manifest, so a draft is always
// something that gateway can read. It may break a rule that is newer than the live tools it was copied
// from: the page says so, and the gateway refuses to publish it. It answers for every failure. It can take a while, so the caller
// looks at the person again before it stores anything.
func (s *server) readInput(w http.ResponseWriter, r *http.Request, who Staff, g Game) (in changeInput, checked Change, ok bool) {
	if !s.room(w, r, who, g) || !decodeUpTo(w, r, &in, maxDocumentBody) {
		return in, checked, false
	}
	in.Title = strings.TrimSpace(in.Title)
	contentType, known := map[string]string{"": "application/json", "json": "application/json", "yaml": "application/yaml"}[in.Format]
	switch {
	case in.Title == "" || len(in.Title) > maxTitle || strings.ContainsFunc(in.Title, unicode.IsControl):
		invalid(w, "title: 1 to 100 characters")
		return in, checked, false
	case !known:
		invalid(w, "format: json or yaml")
		return in, checked, false
	case in.Document == "" || len(in.Document) > maxDocument:
		invalid(w, "document: a manifest of at most 1 MiB")
		return in, checked, false
	case in.Base < 1:
		invalid(w, "base: the version it was compared with")
		return in, checked, false
	}
	body, ok := s.send(w, r, who, g, Request{Method: http.MethodPost, Path: manifestPath + "/validate?draft=1", Body: []byte(in.Document), Type: contentType})
	if !ok {
		return in, checked, false
	}
	var got struct {
		Tools    int             `json:"tools"`
		SHA      string          `json:"sha256"`
		Manifest json.RawMessage `json:"manifest"`
	}
	if json.Unmarshal(body, &got) != nil || got.SHA == "" || len(got.Manifest) == 0 {
		fail(w, http.StatusBadGateway, "gateway_error")
		return in, checked, false
	}
	return in, Change{Doc: got.Manifest, SHA: got.SHA, Tools: got.Tools}, true
}

func (s *server) createChange(w http.ResponseWriter, r *http.Request, who Staff, g Game) {
	in, c, ok := s.readInput(w, r, who, g)
	if !ok {
		return
	}
	if who, ok = s.again(w, r, PermDraft, g.ID); !ok {
		return
	}
	r, done := lasting(r)
	defer done()
	now := s.Now()
	c.ID, c.Game, c.Title, c.State, c.Rev, c.Base = NewToken()[:16], g.ID, in.Title, Draft, 1, in.Base
	c.Editors, c.Author, c.UpdatedBy, c.CreatedAt, c.UpdatedAt = []string{who.ID}, who.Login, who.Login, now, now
	if err := s.Store.CreateChange(r.Context(), c); err != nil {
		s.storeErr(w, err)
		return
	}
	s.record(r.Context(), who, "draft.create", g.ID, c.Title)
	reply(w, http.StatusCreated, viewChange(c, who, g))
}

func (s *server) updateChange(w http.ResponseWriter, r *http.Request, who Staff, g Game) {
	in, next, ok := s.readInput(w, r, who, g)
	if !ok {
		return
	}
	if who, ok = s.again(w, r, PermDraft, g.ID); !ok {
		return
	}
	r, done := lasting(r)
	defer done()
	c, err := s.Store.Change(r.Context(), g.ID, r.PathValue("change"))
	if err != nil {
		s.storeErr(w, err)
		return
	}
	c.Rev, c.Title, c.Base, c.Doc, c.SHA, c.Tools = in.Rev, in.Title, in.Base, next.Doc, next.SHA, next.Tools
	if !slices.Contains(c.Editors, who.ID) {
		c.Editors = append(c.Editors, who.ID)
	}
	c.UpdatedBy, c.UpdatedAt = who.Login, s.Now()
	if err := s.Store.UpdateChange(r.Context(), c); err != nil {
		s.storeErr(w, err)
		return
	}
	c.Rev++
	s.record(r.Context(), who, "draft.update", g.ID, c.Title)
	reply(w, http.StatusOK, viewChange(c, who, g))
}

func (s *server) discardChange(w http.ResponseWriter, r *http.Request, who Staff, g Game) {
	if !s.room(w, r, who, g) {
		return
	}
	r, done := lasting(r)
	defer done()
	c, err := s.Store.Change(r.Context(), g.ID, r.PathValue("change"))
	if err != nil {
		s.storeErr(w, err)
		return
	}
	c.State, c.UpdatedBy, c.UpdatedAt = Discarded, who.Login, s.Now()
	if err := s.Store.UpdateChange(r.Context(), c); err != nil {
		s.storeErr(w, err)
		return
	}
	s.record(r.Context(), who, "draft.discard", g.ID, c.Title)
	w.WriteHeader(http.StatusNoContent)
}

// publishChange uploads a draft to the gateway. It publishes exactly what the person looked at: the
// revision they name, over the version they compared it with.
func (s *server) publishChange(w http.ResponseWriter, r *http.Request, _ Staff, g Game) {
	var in struct {
		Rev int `json:"rev"`
	}
	if !decode(w, r, &in) {
		return
	}
	err := s.Store.Exclusive(r.Context(), g.ID, func(ctx context.Context) error {
		// Read again under the lock: approval, the draft and the game's key may have changed.
		g, err := s.Store.Game(ctx, g.ID)
		if err != nil {
			return err
		}
		c, err := s.Store.Change(ctx, g.ID, r.PathValue("change"))
		if err != nil {
			return err
		}
		if c.State != Draft || c.Rev != in.Rev {
			return ErrStale
		}
		who, ok := s.again(w, r, PermPublish, g.ID) // the wait for the lock can be long
		if !ok {
			return nil
		}
		if why := mayPublish(c, who, g); why != "" {
			fail(w, http.StatusForbidden, why)
			return nil
		}
		now, ok := s.live(w, r, who, g)
		if !ok {
			return nil
		}
		// The same content is live already when an earlier try reached the gateway but its answer
		// got lost. Then only the draft's state is missing.
		if now.SHA != c.SHA {
			if now.ID != c.Base {
				reply(w, http.StatusConflict, map[string]any{"error": "live_changed", "live": now.ID})
				return nil
			}
			a := act{Request{Method: http.MethodPut, Path: manifestPath, Body: c.Doc, Type: "application/json"}, PermPublish, "tools.publish", c.Title + ", by " + c.Author}
			var body []byte
			if who, body, ok = s.change(w, r, g, a); !ok {
				return nil
			}
			if json.Unmarshal(body, &now) != nil || now.ID < 1 {
				s.unclear(w, r, who, g, a)
				return nil
			}
		}
		// It is live. The draft must say so although the browser may be gone.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTime)
		defer cancel()
		s.record(ctx, who, "tools.publish", g.ID, c.Title+", version "+strconv.FormatInt(now.ID, 10)+", by "+c.Author)
		c.State, c.Version, c.UpdatedBy, c.UpdatedAt = Published, now.ID, who.Login, s.Now()
		if err := s.Store.UpdateChange(ctx, c); err != nil && !errors.Is(err, ErrStale) {
			return err
		}
		c.Rev++
		reply(w, http.StatusOK, viewChange(c, who, g))
		return nil
	})
	if err != nil {
		s.storeErr(w, err)
	}
}
