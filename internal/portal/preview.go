package portal

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	previewPath     = "/v1/studio/admin/limits/preview"
	previewsPerHour = 20 // by one person. Each reads up to a week of calls from the game's database
	maxPreviewDays  = 7
	maxPreviewTools = 20
	// maxPreviewLimit is the largest limit a gateway takes in a preview. More than that is no limit within
	// a week, so a larger one gives the same answer.
	maxPreviewLimit = 1_000_000_000
)

// previewTool is a tool with the limits a draft gives it.
type previewTool struct {
	Name            string `json:"name"`
	PerDayCalls     int64  `json:"per_day_calls"`
	CooldownSeconds int64  `json:"cooldown_seconds"`
}

// notCovered is a change of limits that the preview says nothing about.
type notCovered struct {
	Tool string `json:"tool"`
	Why  string `json:"why"` // amount, game, variants or too_many
}

type previewResult struct {
	Name            string `json:"name"`
	Calls           int64  `json:"calls"`
	Players         int64  `json:"players"`
	RefusedCooldown int64  `json:"refused_cooldown"`
	RefusedDay      int64  `json:"refused_day"`
	PlayersRefused  int64  `json:"players_refused"`
	RefusedBefore   int64  `json:"refused_before"`
}

// previewAnswer is the gateway's. From and To are missing when it was not asked.
type previewAnswer struct {
	From           *time.Time      `json:"from,omitempty"`
	To             *time.Time      `json:"to,omitempty"`
	Complete       bool            `json:"complete"`
	Stopped        string          `json:"stopped"`
	FirstCall      *time.Time      `json:"first_call"`
	PlayersRefused int64           `json:"players_refused"`
	Tools          []previewResult `json:"tools"`
}

// fits reports whether a is an answer about exactly the tools asked for, with numbers that can be true.
// People choose limits by them, so a strange answer is better not shown.
func (a previewAnswer) fits(asked []previewTool) bool {
	if a.From == nil || a.To == nil || a.To.Before(*a.From) || a.Complete != (a.Stopped == "") ||
		!slices.Contains([]string{"", "time", "players"}, a.Stopped) || len(a.Tools) != len(asked) {
		return false
	}
	var most, sum int64 // players refused
	for i, t := range a.Tools {
		// Each number is at least 0 and at most the one after it. Compared like this, none can overflow.
		if t.Name != asked[i].Name || t.RefusedBefore < 0 || t.RefusedCooldown < 0 || t.RefusedDay < 0 || t.PlayersRefused < 0 ||
			t.PlayersRefused > t.Players || t.Players > t.Calls || t.RefusedCooldown > t.Calls || t.RefusedDay > t.Calls-t.RefusedCooldown ||
			t.PlayersRefused > t.RefusedCooldown+t.RefusedDay || (t.PlayersRefused == 0) != (t.RefusedCooldown+t.RefusedDay == 0) ||
			(a.FirstCall == nil && t.Calls+t.RefusedBefore != 0) {
			return false
		}
		most, sum = max(most, t.PlayersRefused), sum+t.PlayersRefused
	}
	return a.PlayersRefused >= most && a.PlayersRefused <= sum
}

// limitChanges compares the limits of two manifests: the tools a preview can judge, by name, and what it
// cannot. A tool that is new has no limits in live. One that is gone has nothing to judge.
func limitChanges(live, draft json.RawMessage) (ask []previewTool, not []notCovered, err error) {
	type caps struct {
		PerDayCalls      int64  `json:"per_day_calls"`
		PerDayAmount     int64  `json:"per_day_amount"`
		AmountParam      string `json:"amount_param"`
		CooldownSeconds  int64  `json:"cooldown_seconds"`
		GamePerDayCalls  int64  `json:"game_per_day_calls"`
		GamePerDayAmount int64  `json:"game_per_day_amount"`
	}
	// variants are other limits for a group or a season. They are only compared, with fields that a newer gateway may have.
	type variants struct {
		CapsByGroup map[string]any `json:"caps_by_group"`
		Seasons     []any          `json:"seasons"`
	}
	type tool struct {
		Name string `json:"name"`
		Caps caps   `json:"caps"`
		variants
	}
	var was, is struct {
		Tools []tool `json:"tools"`
	}
	if err := json.Unmarshal(live, &was); err != nil {
		return nil, nil, err
	}
	if err := json.Unmarshal(draft, &is); err != nil {
		return nil, nil, err
	}
	before := map[string]tool{}
	for _, t := range was.Tools {
		before[t.Name] = t
	}
	slices.SortFunc(is.Tools, func(a, b tool) int { return strings.Compare(a.Name, b.Name) })
	ask, not = []previewTool{}, []notCovered{}
	for _, t := range is.Tools {
		old := before[t.Name]
		b, c := old.Caps, t.Caps
		// Another input for the amount changes what the limit means.
		if c.PerDayAmount != b.PerDayAmount || (c.PerDayAmount != 0 && c.AmountParam != b.AmountParam) {
			not = append(not, notCovered{t.Name, "amount"})
		}
		if c.GamePerDayCalls != b.GamePerDayCalls || c.GamePerDayAmount != b.GamePerDayAmount {
			not = append(not, notCovered{t.Name, "game"})
		}
		// Nobody knows the group of a past call, so a tool is judged as if nobody were in one and no season were on.
		judged := c.PerDayCalls != b.PerDayCalls || c.CooldownSeconds != b.CooldownSeconds
		if (judged && len(t.CapsByGroup)+len(t.Seasons) > 0) || !reflect.DeepEqual(t.variants, old.variants) {
			not = append(not, notCovered{t.Name, "variants"})
		}
		if !judged {
			continue
		}
		if len(ask) == maxPreviewTools {
			not = append(not, notCovered{t.Name, "too_many"})
			continue
		}
		ask = append(ask, previewTool{t.Name, min(c.PerDayCalls, maxPreviewLimit), min(c.CooldownSeconds, maxPreviewLimit)})
	}
	return ask, not, nil
}

// draftLimits is what limitChanges finds in the draft that r names, with the draft's revision and the live
// version it was compared with. It answers for every failure.
func (s *server) draftLimits(w http.ResponseWriter, r *http.Request, who Staff, g Game) (ask []previewTool, not []notCovered, rev int, live int64, ok bool) {
	r, leave := withPlace(r) // for the two documents only, not for as long as the gateway needs afterwards
	defer leave()
	if !s.room(w, r, who, g) {
		return
	}
	c, err := s.Store.Change(r.Context(), g.ID, r.PathValue("change"))
	if err == nil && c.State != Draft {
		err = ErrStale
	}
	if err != nil {
		s.storeErr(w, err)
		return
	}
	body, ok := s.ask(w, r, who, g, manifestPath)
	if !ok {
		return
	}
	var now struct {
		Manifest json.RawMessage `json:"manifest"`
	}
	v, ok := readLive(body)
	if ok {
		ok = json.Unmarshal(body, &now) == nil && len(now.Manifest) > 0
	}
	if ok {
		ask, not, err = limitChanges(now.Manifest, c.Doc)
		ok = err == nil
	}
	if !ok {
		fail(w, http.StatusBadGateway, "gateway_error")
	}
	return ask, not, c.Rev, v.ID, ok
}

// previewChange answers what the limits of a draft would have refused in the last days.
func (s *server) previewChange(w http.ResponseWriter, r *http.Request, who Staff, g Game) {
	days := maxPreviewDays
	if q := r.URL.Query().Get("days"); q != "" {
		n, err := strconv.Atoi(q)
		if err != nil || n < 1 || n > maxPreviewDays {
			invalid(w, "days: 1 to 7")
			return
		}
		days = n
	}
	if !s.limits.allow(r.Context(), s.limits.previews, who, refusedSlowDown) {
		fail(w, http.StatusTooManyRequests, "slow_down")
		return
	}
	ask, not, rev, live, ok := s.draftLimits(w, r, who, g)
	if !ok {
		return
	}
	out := struct {
		previewAnswer
		NotCovered []notCovered `json:"not_covered"`
		// What was compared. The page shows the numbers only next to the same draft and live version.
		Rev  int   `json:"rev"`
		Live int64 `json:"live"`
	}{previewAnswer{Complete: true, Tools: []previewResult{}}, not, rev, live}
	if len(ask) > 0 {
		body, _ := json.Marshal(map[string]any{"days": days, "tools": ask})
		got, ok := s.send(w, r, who, g, Request{Method: http.MethodPost, Path: previewPath, Body: body, Type: "application/json",
			Large: func(context.Context) error { return errTooLarge }})
		if !ok {
			return
		}
		var a previewAnswer
		if json.Unmarshal(got, &a) != nil || !a.fits(ask) {
			s.Log.Warn("gateway call", "game", g.ID, "err", "a limit preview that cannot be right")
			fail(w, http.StatusBadGateway, "gateway_error")
			return
		}
		out.previewAnswer = a
	}
	reply(w, http.StatusOK, out)
}
