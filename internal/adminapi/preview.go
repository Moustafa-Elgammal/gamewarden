package adminapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/limitpreview"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
)

// Bounds of the limit preview. It reads every call of its tools in the window, so one runs at a time.
const (
	maxPreviewBody  = 16 << 10
	maxPreviewDays  = 7
	maxPreviewTools = 20
	maxPreviewLimit = 1_000_000_000
	maxPreviewPairs = 200_000 // of player and tool
	previewTime     = 15 * time.Second
)

var toolName = regexp.MustCompile(manifest.NamePattern())

type previewRequest struct {
	Days  int `json:"days"`
	Tools []struct {
		Name            string `json:"name"`
		PerDayCalls     int64  `json:"per_day_calls"`
		CooldownSeconds int64  `json:"cooldown_seconds"`
	} `json:"tools"`
}

// parsePreview returns the days and the limits, or an error that says what is wrong.
func parsePreview(body []byte) (int, []limitpreview.Limit, error) {
	var in previewRequest
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil {
		return 0, nil, errors.New("the body must be JSON with days and tools, and nothing else")
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return 0, nil, errors.New("the body must be one JSON object")
	}
	if in.Days < 1 || in.Days > maxPreviewDays {
		return 0, nil, fmt.Errorf("days must be 1 to %d", maxPreviewDays)
	}
	if len(in.Tools) < 1 || len(in.Tools) > maxPreviewTools {
		return 0, nil, fmt.Errorf("tools must have 1 to %d entries", maxPreviewTools)
	}
	seen := map[string]bool{}
	limits := make([]limitpreview.Limit, 0, len(in.Tools))
	for i, t := range in.Tools {
		if !toolName.MatchString(t.Name) || seen[t.Name] {
			return 0, nil, fmt.Errorf("tools[%d]: name must be a tool name, and each only once", i)
		}
		seen[t.Name] = true
		if min(t.PerDayCalls, t.CooldownSeconds) < 0 || max(t.PerDayCalls, t.CooldownSeconds) > maxPreviewLimit {
			return 0, nil, fmt.Errorf("tools[%d]: limits must be 0 to %d", i, maxPreviewLimit)
		}
		limits = append(limits, limitpreview.Limit{Tool: t.Name, PerDayCalls: int(t.PerDayCalls), CooldownSeconds: int(t.CooldownSeconds)})
	}
	return in.Days, limits, nil
}

type previewAnswer struct {
	From           time.Time           `json:"from"`
	To             time.Time           `json:"to"`
	Complete       bool                `json:"complete"`
	Stopped        string              `json:"stopped"` // time or players when it is not complete
	FirstCall      *time.Time          `json:"first_call"`
	PlayersRefused int64               `json:"players_refused"`
	Tools          []limitpreview.Tool `json:"tools"`
}

// limitsPreview replays the recorded calls of the last days against other limits. It changes nothing and
// answers with totals, never with a player.
func (h *handler) limitsPreview(w http.ResponseWriter, r *http.Request, _ string, body []byte) {
	if len(body) > maxPreviewBody {
		fail(w, http.StatusRequestEntityTooLarge, "too_large")
		return
	}
	days, limits, err := parsePreview(body)
	if err != nil {
		invalid(w, err.Error())
		return
	}
	select {
	case h.preview <- struct{}{}:
		defer func() { <-h.preview }()
	default: // whoever waits would hold a request open for the time of a whole preview
		fail(w, http.StatusServiceUnavailable, "temporarily_unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), previewTime)
	defer cancel()

	// From midnight UTC on, because that is when the count of calls a day starts.
	to := h.Now().UTC()
	from := to.Truncate(24*time.Hour).AddDate(0, 0, 1-days)
	names := make([]string, len(limits))
	for i, l := range limits {
		names[i] = l.Tool
	}
	replay, stopped := limitpreview.New(limits, maxPreviewPairs), ""
	err = h.Activity.Calls(ctx, h.Tenant, names, from, to, func(c audit.Call) bool {
		if !replay.Add(c) {
			stopped = "players"
		}
		return stopped == ""
	})
	res := replay.Result()
	if err != nil {
		// Calls come oldest first, so what was judged until the time was up is right as far as it goes.
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) || res.First.IsZero() {
			unavailable(w, "limits preview", err)
			return
		}
		stopped = "time"
	}
	out := previewAnswer{From: from, To: to, Complete: stopped == "", Stopped: stopped, PlayersRefused: res.PlayersRefused, Tools: res.Tools}
	if !res.First.IsZero() {
		out.FirstCall = &res.First
	}
	if stopped != "" {
		out.To = res.Last
	}
	reply(w, http.StatusOK, out)
}
