package confirm_test

import (
	"context"
	"testing"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/confirm"
	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
)

func TestDecisionsAreRecorded(t *testing.T) {
	alice, bob := pr("alice"), pr("bob")
	tests := []struct {
		name    string
		who     core.Principal
		approve bool
		id      string // empty: the pending one
		want    string // tool of the one event, "" for none
	}{
		{"approve", alice, true, "", "player.approve.sell"},
		{"deny", alice, false, "", "player.deny.sell"},
		{"somebody else's", bob, true, "", ""},
		{"no such confirmation", alice, true, "nope", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			log := &audit.Memory{}
			s := confirm.Audited(confirm.NewMemory(nil), log)
			id := mustGate(t, s, alice, "sell")
			if tc.id != "" {
				id = tc.id
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel() // the caller is gone: the decision and its event still happen
			_ = confirm.Decide(ctx, s, tc.who, id, tc.approve)
			ev := log.Events()
			if tc.want == "" {
				if len(ev) != 0 {
					t.Fatalf("nothing was decided, but %+v was recorded", ev)
				}
				return
			}
			for range 5 { // the same button again
				if err := confirm.Decide(ctx, s, tc.who, id, tc.approve); err != nil {
					t.Fatal(err)
				}
			}
			ev = log.Events()
			if len(ev) != 1 || ev[0].Tool != tc.want || ev[0].Player != "alice" || ev[0].Tenant != tenant ||
				ev[0].Tier != audit.PlayerTier || ev[0].Outcome != "ok" || ev[0].ArgsSHA == "" || ev[0].Time.IsZero() {
				t.Fatalf("events = %+v", ev)
			}
		})
	}
}
