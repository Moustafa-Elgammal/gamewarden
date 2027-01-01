package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/confirm"
	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
)

const groupsDoc = `{"version":1,"groups":["established","subscriber"],"tools":[
 {"name":"look","description":"Look.","tier":"read","http":{"method":"GET","url":"/look"}},
 {"name":"plain","description":"Plain.","tier":"safe","caps":{"per_day_calls":1},"http":{"method":"POST","url":"/plain"}},
 {"name":"sell","description":"Sell.","tier":"medium","confirm":%t,
  "caps":{"per_day_amount":50,"amount_param":"quantity"},
  "caps_by_group":{"established":{"per_day_amount":300},"subscriber":{"per_day_amount":600}},
  "seasons":[{"name":"winter-event","from":"2027-01-10T00:00:00Z","to":"2027-01-20T00:00:00Z",
   "caps":{"per_day_amount":90},"caps_by_group":{"subscriber":{"per_day_amount":700}}}],
  "http":{"method":"POST","url":"/sell"},"params":{"quantity":{"type":"integer","min":1,"max":1000}}},
 {"name":"gift","description":"Gift.","tier":"safe","caps":{"per_day_calls":1,"cooldown_seconds":5},
  "seasons":[{"name":"winter-event","from":"2027-01-10T00:00:00Z","to":"2027-01-20T00:00:00Z",
   "caps_by_group":{"subscriber":{"per_day_calls":2}}}],"http":{"method":"POST","url":"/gift"}}
]}`

// fakeGroups answers with a group, and counts.
type fakeGroups struct {
	group string
	err   error
	asked int
}

func (f *fakeGroups) Group(_ context.Context, tenant, id string) (string, error) {
	if tenant != player.TenantID || id != player.PlayerID {
		return "", errors.New("asked for somebody else")
	}
	f.asked++
	return f.group, f.err
}

// seenCaps remembers what the policy store was given.
type seenCaps struct {
	policy.Policy
	caps []core.Caps
}

func (s *seenCaps) Reserve(ctx context.Context, p core.Principal, t core.Tool, amount int64) (policy.Reservation, policy.Decision, error) {
	s.caps = append(s.caps, t.Caps)
	return s.Policy.Reserve(ctx, p, t, amount)
}

var (
	before = time.Date(2027, 1, 9, 12, 0, 0, 0, time.UTC)
	during = time.Date(2027, 1, 10, 0, 0, 0, 0, time.UTC)
)

func groupsService(t *testing.T, needsApproval bool, now *time.Time, opts ...Option) (*Service, *seenCaps, *audit.Memory) {
	t.Helper()
	m, err := manifest.Parse(strings.NewReader(fmt.Sprintf(groupsDoc, needsApproval)))
	if err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return *now }
	pol, aud := &seenCaps{Policy: policy.NewMemory(policy.DefaultLimits, clock)}, &audit.Memory{}
	svc := New(m, pol, okConn{}, aud, opts...)
	svc.now = clock
	return svc, pol, aud
}

func TestLimitsByGroupAndSeason(t *testing.T) {
	sell := func(n int) string { return fmt.Sprintf(`{"quantity":%d}`, n) }
	tests := []struct {
		name, tool, group string
		at                time.Time
		args              []string // one call each. The last one is refused
		wantCode          string
		wantAsked         int
	}{
		{"no group", "sell", "", before, []string{sell(50), sell(1)}, "daily_amount_cap", 2},
		{"a group that the manifest does not name", "sell", "vip", before, []string{sell(50), sell(1)}, "daily_amount_cap", 2},
		{"a group", "sell", "established", before, []string{sell(300), sell(1)}, "daily_amount_cap", 2},
		{"no group in the season", "sell", "", during, []string{sell(90), sell(1)}, "daily_amount_cap", 2},
		{"the season does not raise a group", "sell", "established", during, []string{sell(300), sell(1)}, "daily_amount_cap", 2},
		{"a group that the season names", "sell", "subscriber", during, []string{sell(700), sell(1)}, "daily_amount_cap", 2},
		{"groups only in a season", "gift", "subscriber", before, []string{`{}`, `{}`}, "cooldown", 2},
		{"a tool without groups", "plain", "subscriber", during, []string{`{}`, `{}`}, "daily_call_cap", 0},
		{"arguments that are wrong", "sell", "subscriber", before, []string{`{"quantity":0}`}, "invalid_arguments", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := &fakeGroups{group: tt.group}
			now := tt.at
			svc, _, _ := groupsService(t, false, &now, WithGroups(g))
			for i, args := range tt.args {
				res := svc.Call(context.Background(), player, tt.tool, json.RawMessage(args))
				if last := i == len(tt.args)-1; res.OK == last || (last && res.Code != tt.wantCode) {
					t.Fatalf("call %d: %+v", i, res)
				}
				for _, word := range []string{"group", "season", "winter", "established", "subscriber"} {
					if strings.Contains(strings.ToLower(res.Message), word) {
						t.Errorf("the agent reads %q", res.Message)
					}
				}
			}
			if g.asked != tt.wantAsked {
				t.Errorf("asked for the group %d times, want %d", g.asked, tt.wantAsked)
			}
		})
	}
}

// What was used stays counted when a season begins and ends, and the shared manifest is never changed.
func TestASeasonBeginsAndEndsByItself(t *testing.T) {
	now := during.Add(-time.Second)
	svc, pol, _ := groupsService(t, false, &now, WithGroups(&fakeGroups{}))
	for _, at := range []time.Time{now, during, during.AddDate(0, 0, 10)} {
		now = at
		svc.Call(context.Background(), player, "sell", json.RawMessage(`{"quantity":1}`))
	}
	want := []int64{50, 90, 50}
	for i, c := range pol.caps {
		if c.PerDayAmount != want[i] || c.AmountParam != "quantity" {
			t.Errorf("call %d got %+v, want %d", i, c, want[i])
		}
	}
	if tool, _ := findTool(svc, "sell"); tool.Caps.PerDayAmount != 50 {
		t.Errorf("the manifest was changed: %+v", tool.Caps)
	}
}

// Without the group nobody knows the limit. The call is refused, the approval is good for another try, and tools
// without groups go on.
func TestGroupStoreFailuresFailClosed(t *testing.T) {
	down := &fakeGroups{err: errors.New("down")}
	for name, opts := range map[string][]Option{"the store fails": {WithGroups(down)}, "no store": nil} {
		t.Run(name, func(t *testing.T) {
			now := during
			approvals := confirm.NewMemory(func() time.Time { return now })
			up := &fakeGroups{}
			ok, pol, _ := groupsService(t, true, &now, WithGroups(up), WithConfirmations(approvals))
			broken, brokenPol, aud := groupsService(t, true, &now, append(opts, WithConfirmations(approvals))...)
			call := func(s *Service, tool, args string) core.Result {
				return s.Call(context.Background(), player, tool, json.RawMessage(args))
			}
			id := idOf(t, call(ok, "sell", `{"quantity":5}`))
			if _, err := approvals.Approve(context.Background(), player, id, ""); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if res := call(broken, "sell", `{"quantity":5}`); res.OK || res.Code != "policy_unavailable" || strings.Contains(res.Message, "group") {
					t.Fatalf("%+v", res)
				}
			}
			if ev := aud.Events(); len(ev) != 2 || ev[0].Outcome != "error" || ev[0].Code != "policy_unavailable" || ev[0].Tool != "sell" {
				t.Errorf("audit = %+v", ev)
			}
			if len(brokenPol.caps) != 0 {
				t.Error("something was reserved")
			}
			for _, tool := range []string{"look", "plain"} {
				if res := call(broken, tool, `{}`); !res.OK {
					t.Errorf("%s: %+v", tool, res)
				}
			}
			if res := call(ok, "sell", `{"quantity":5}`); !res.OK || len(pol.caps) != 1 {
				t.Errorf("the approval must still be good: %+v", res)
			}
		})
	}
}

func TestHasGroupFollowsTheManifest(t *testing.T) {
	now := before
	svc, _, _ := groupsService(t, false, &now)
	if !svc.HasGroup("subscriber") || svc.HasGroup("vip") || svc.HasGroup("") {
		t.Error("the groups are those of the manifest")
	}
	svc.SetManifest(&manifest.Manifest{})
	if svc.HasGroup("subscriber") {
		t.Error("the group is gone with the new manifest")
	}
}
