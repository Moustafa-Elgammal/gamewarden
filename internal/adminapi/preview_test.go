package adminapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/adminapi"
	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/pkg/agentsig"
)

const previewPath = "/v1/studio/admin/limits/preview"

type preview struct {
	From, To       time.Time
	Complete       bool
	Stopped        string
	FirstCall      *time.Time `json:"first_call"`
	PlayersRefused int        `json:"players_refused"`
	Tools          []map[string]any
}

var idem int

func ask(ctx context.Context, h http.Handler, body string) (int, string, preview) {
	idem++
	req := httptest.NewRequestWithContext(ctx, "POST", previewPath, strings.NewReader(body))
	agentsig.Sign(req, "admin-1", []byte(secret), "ops-alice", "preview"+strconv.Itoa(idem), []byte(body), time.Now())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var p preview
	_ = json.Unmarshal(w.Body.Bytes(), &p)
	return w.Code, w.Body.String(), p
}

func TestLimitsPreview(t *testing.T) {
	r := newRig(t)
	rec := func(tenant, player, tool, tier, outcome, code string, at time.Time) {
		r.events.Record(t.Context(), audit.Event{Tenant: tenant, Player: player, Tool: tool, Tier: tier, Outcome: outcome, Code: code, Time: at})
	}
	today := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC) // the rig's clock is at noon
	rec("t", "secret-player", "sell", "medium", "ok", "", today.Add(-time.Second))
	rec("t", "secret-player", "sell", "medium", "ok", "", today)
	rec("t", "secret-player", "sell", "medium", "ok", "", today.Add(30*time.Second))
	rec("t", "secret-player", "sell", "medium", "ok", "", today.Add(time.Hour))
	rec("t", "secret-player", "sell", "medium", "denied", "cooldown", today.Add(time.Hour))
	rec("other", "mallory", "sell", "medium", "ok", "", today.Add(time.Hour))
	rec("t", "ops", "sell", audit.AdminTier, "ok", "", today.Add(time.Hour))
	h := adminapi.Handler(r.cfg)
	body := func(days int) string {
		return fmt.Sprintf(`{"days":%d,"tools":[{"name":"zoo"},{"name":"sell","per_day_calls":1,"cooldown_seconds":60}]}`, days)
	}

	code, text, p := ask(t.Context(), h, body(1))
	if code != 200 || !p.Complete || p.Stopped != "" || !p.From.Equal(today) || !p.To.Equal(now) || p.FirstCall == nil || !p.FirstCall.Equal(today) || p.PlayersRefused != 1 {
		t.Fatalf("%d %s", code, text)
	}
	if strings.Contains(text, "secret-player") {
		t.Error("the answer names a player")
	}
	want := `[map[calls:0 name:zoo players:0 players_refused:0 refused_before:0 refused_cooldown:0 refused_day:0] ` +
		`map[calls:3 name:sell players:1 players_refused:1 refused_before:1 refused_cooldown:1 refused_day:1]]`
	if got := fmt.Sprint(p.Tools); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}

	// Two days start a day earlier. The call a second before midnight counts for its own day.
	if _, text, p = ask(t.Context(), h, body(2)); !p.From.Equal(today.AddDate(0, 0, -1)) || p.Tools[1]["calls"] != 4.0 {
		t.Errorf("two days: %s", text)
	}
	if code, text, p = ask(t.Context(), h, `{"days":7,"tools":[{"name":"zoo"}]}`); code != 200 || !p.Complete || p.FirstCall != nil || !strings.Contains(text, `"first_call":null`) {
		t.Errorf("no calls: %d %s", code, text)
	}
}

func TestLimitsPreviewRefusesBadValues(t *testing.T) {
	h := adminapi.Handler(newRig(t).cfg)
	tool := func(name string) string { return `{"name":"` + name + `"}` }
	var many []string
	for i := range 21 {
		many = append(many, tool("tool_"+strconv.Itoa(i)))
	}
	list := func(tools string) string { return `{"days":1,"tools":[` + tools + `]}` }
	for name, tc := range map[string]struct {
		body string
		want int
	}{
		"20 tools":          {list(strings.Join(many[:20], ",")), 200},
		"the largest limit": {list(`{"name":"sell","per_day_calls":1000000000,"cooldown_seconds":1000000000}`), 200},
		"21 tools":          {list(strings.Join(many, ",")), 400},
		"no tools":          {list(""), 400},
		"no days":           {`{"tools":[` + tool("sell") + `]}`, 400},
		"8 days":            {`{"days":8,"tools":[` + tool("sell") + `]}`, 400},
		"negative days":     {`{"days":-1,"tools":[` + tool("sell") + `]}`, 400},
		"twice":             {list(tool("sell") + "," + tool("sell")), 400},
		"a bad name":        {list(tool("admin.switch.on")), 400},
		"no name":           {list(`{}`), 400},
		"negative limit":    {list(`{"name":"sell","per_day_calls":-1}`), 400},
		"too large":         {list(`{"name":"sell","cooldown_seconds":1000000001}`), 400},
		"an amount":         {list(`{"name":"sell","per_day_amount":5}`), 400},
		"another tenant":    {`{"days":1,"tenant":"other","tools":[` + tool("sell") + `]}`, 400},
		"two documents":     {list(tool("sell")) + `{}`, 400},
		"empty":             {``, 400},
		"17 KiB":            {list(tool("sell")) + strings.Repeat(" ", 17<<10), 413},
	} {
		if code, text, _ := ask(t.Context(), h, tc.body); code != tc.want || (code == 400 && !strings.Contains(text, `"detail"`)) {
			t.Errorf("%s: %d %s", name, code, text)
		}
	}
}

// slowCalls gives a call every gap, for ever.
type slowCalls struct {
	audit.Store
	gap     time.Duration
	started chan struct{}
	err     error // after the second call
}

func (s slowCalls) Calls(ctx context.Context, _ string, _ []string, from, _ time.Time, each func(audit.Call) bool) error {
	s.started <- struct{}{}
	for i := 0; ; i++ {
		if i == 2 && s.err != nil {
			return s.err
		}
		select {
		case <-time.After(s.gap):
		case <-ctx.Done():
			return ctx.Err()
		}
		if !each(audit.Call{Player: "p" + strconv.Itoa(i), Tool: "sell", Outcome: "ok", Time: from.Add(time.Duration(i) * time.Second)}) {
			return nil
		}
	}
}

const oneLimit = `{"days":1,"tools":[{"name":"sell","per_day_calls":1}]}`

func TestLimitsPreviewBounds(t *testing.T) {
	today := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	run := func(t *testing.T, s slowCalls, check func(t *testing.T, h http.Handler)) {
		synctest.Test(t, func(t *testing.T) {
			s.started = make(chan struct{}, 10)
			r := newRig(t)
			r.cfg.Activity = audit.Throttled(s, 1, 20*time.Second) // as cmd/gateway does
			check(t, adminapi.Handler(r.cfg))
		})
	}
	t.Run("the time ends", func(t *testing.T) {
		run(t, slowCalls{gap: 2 * time.Second}, func(t *testing.T, h http.Handler) {
			start := time.Now()
			code, text, p := ask(t.Context(), h, oneLimit)
			// The calls came after 2, 4 and so on to 14 seconds.
			if code != 200 || p.Complete || p.Stopped != "time" || !p.To.Equal(today.Add(6*time.Second)) || p.Tools[0]["calls"] != 7.0 || time.Since(start) != 15*time.Second {
				t.Errorf("%d %s after %s", code, text, time.Since(start))
			}
		})
	})
	t.Run("before the first call", func(t *testing.T) {
		run(t, slowCalls{gap: time.Minute}, func(t *testing.T, h http.Handler) {
			if code, text, _ := ask(t.Context(), h, oneLimit); code != 503 {
				t.Errorf("%d %s", code, text)
			}
		})
	})
	t.Run("the store fails halfway", func(t *testing.T) {
		run(t, slowCalls{gap: time.Second, err: errors.New("store down")}, func(t *testing.T, h http.Handler) {
			if code, text, _ := ask(t.Context(), h, oneLimit); code != 503 || strings.Contains(text, "store down") {
				t.Errorf("%d %s", code, text)
			}
		})
	})
	t.Run("too many players", func(t *testing.T) {
		run(t, slowCalls{}, func(t *testing.T, h http.Handler) {
			code, text, p := ask(t.Context(), h, oneLimit)
			if code != 200 || p.Complete || p.Stopped != "players" || p.Tools[0]["players"] != 200000.0 || !p.To.Equal(today.Add(199_999*time.Second)) {
				t.Errorf("%d %s", code, text)
			}
		})
	})
	t.Run("one at a time", func(t *testing.T) {
		s := slowCalls{gap: 2 * time.Second, started: nil}
		synctest.Test(t, func(t *testing.T) {
			s.started = make(chan struct{}, 10)
			r := newRig(t)
			r.cfg.Activity = s
			h := adminapi.Handler(r.cfg)
			first := make(chan int)
			go func() { code, _, _ := ask(t.Context(), h, oneLimit); first <- code }()
			synctest.Wait()
			start := time.Now()
			if code, text, _ := ask(t.Context(), h, oneLimit); code != 503 || time.Since(start) != 0 {
				t.Errorf("the second: %d %s after %s", code, text, time.Since(start))
			}
			if n := len(s.started); n != 1 {
				t.Errorf("the store was asked %d times", n)
			}
			if code := <-first; code != 200 {
				t.Errorf("the first: %d", code)
			}
			if code, _, _ := ask(t.Context(), h, oneLimit); code != 200 {
				t.Errorf("after it: %d", code)
			}
		})
	})
}
