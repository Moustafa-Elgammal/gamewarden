package confirm_test

import (
	"context"
	"errors"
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
		{"no such confirmation", alice, true, "00000000000000000000000000000000", ""},
		{"not an id", alice, true, "nope", ""},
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

// flaky loses the answer of the first decisions. The store under it may have made them.
type flaky struct {
	confirm.Store
	lose  int
	moves bool // the decision is stored before its answer is lost
	tries int
}

func (f *flaky) Approve(ctx context.Context, p core.Principal, id, trace string) (confirm.Confirmation, error) {
	f.tries++
	if f.tries > f.lose {
		return f.Store.Approve(ctx, p, id, trace)
	}
	if f.moves {
		_, _ = f.Store.Approve(ctx, p, id, trace)
	}
	return confirm.Confirmation{}, errors.New("connection reset")
}

// An approval never works without a trace in the log, also when the store's answer gets lost.
func TestADecisionWhoseAnswerIsLost(t *testing.T) {
	for _, tc := range []struct {
		name  string
		store flaky
		fails bool
		want  audit.Event
	}{
		{"stored, answer lost once", flaky{lose: 1, moves: true}, false, audit.Event{Tool: "player.approve.sell", Outcome: "ok"}},
		{"not stored, second try works", flaky{lose: 1}, false, audit.Event{Tool: "player.approve.sell", Outcome: "ok"}},
		{"stored, both answers lost", flaky{lose: 2, moves: true}, true, audit.Event{Tool: "player.approve.(unknown)", Outcome: "error", Code: "outcome_unknown"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := &audit.Memory{}
			tc.store.Store = confirm.NewMemory(nil)
			s := confirm.Audited(&tc.store, log)
			alice := pr("alice")
			id := mustGate(t, s, alice, "sell")
			if err := confirm.Decide(context.Background(), s, alice, id, true); (err != nil) != tc.fails {
				t.Fatalf("err = %v, want one: %v", err, tc.fails)
			}
			ev := log.Events()
			if len(ev) != 1 || ev[0].Tool != tc.want.Tool || ev[0].Outcome != tc.want.Outcome || ev[0].Code != tc.want.Code ||
				ev[0].Player != "alice" || ev[0].Tier != audit.PlayerTier || ev[0].Time.IsZero() {
				t.Fatalf("events = %+v", ev)
			}
			if tc.store.tries > 2 {
				t.Errorf("%d tries", tc.store.tries)
			}
		})
	}
}

// An id that no store ever gave out does not reach the store: a database may refuse its text, which is not unclear.
func TestOnlyIDsReachTheStore(t *testing.T) {
	for _, id := range []string{"", "nope", "\x00", "\xff", "0123456789abcdef0123456789abcdeg", "0123456789abcdef0123456789abcdef00"} {
		log, store := &audit.Memory{}, &flaky{Store: confirm.NewMemory(nil), lose: 9}
		if _, err := confirm.Audited(store, log).Approve(context.Background(), pr("alice"), id, ""); !errors.Is(err, confirm.ErrNotFound) {
			t.Errorf("%q: err = %v", id, err)
		}
		if store.tries != 0 || len(log.Events()) != 0 {
			t.Errorf("%q: %d tries, %d events", id, store.tries, len(log.Events()))
		}
	}
}
