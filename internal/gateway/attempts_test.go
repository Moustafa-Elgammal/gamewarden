package gateway

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
)

// A call that has no chance is still an attempt: it is counted, and it makes one audit event. The text
// an agent sends as a tool name is not stored.
func TestEveryAttemptIsCountedAndRecorded(t *testing.T) {
	coach := core.Principal{TenantID: "t", PlayerID: "p1", Scope: core.ScopeCoach}
	long := strings.Repeat("x\x00\n", 100_000)
	tests := []struct {
		name       string
		who        core.Principal
		tool, args string
		code       string // of the attempts within the limit
		stored     string // tool of the audit events
	}{
		{"unknown tool", player, "no_such_tool", `{}`, "unknown_tool", "(unknown)"},
		{"unknown tool, a name like a book", player, long, `{}`, "unknown_tool", "(unknown)"},
		{"unknown tool named like the stand-in", player, "(unknown)", `{}`, "unknown_tool", "(unknown)"},
		{"sensitive tool", player, "gift", `{}`, "tier_disabled", "gift"},
		{"outside the grant", coach, "sell_resource", `{}`, "scope_insufficient", "sell_resource"},
		{"invalid arguments", player, "sell_resource", `{}`, "invalid_arguments", "sell_resource"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t, policy.Limits{ActionsPerMinute: 2, ReadsPerMinute: 2})
			for i, want := range []string{tc.code, tc.code, "rate_limited", "rate_limited"} {
				res := f.svc.Call(context.Background(), tc.who, tc.tool, json.RawMessage(tc.args))
				if res.OK || res.Code != want {
					t.Fatalf("attempt %d = %+v, want %s", i+1, res, want)
				}
				if len(res.Message) > 500 {
					t.Fatalf("message of %d bytes", len(res.Message))
				}
				ev := f.audit.Events()
				if len(ev) != i+1 {
					t.Fatalf("%d audit events after %d attempts", len(ev), i+1)
				}
				if e := ev[i]; e.Tool != tc.stored || e.Outcome != "denied" || e.Code != want {
					t.Fatalf("audit event = %+v", e)
				}
			}
			if *f.hits != 0 {
				t.Fatal("reached the game")
			}
		})
	}
}
