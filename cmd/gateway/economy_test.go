package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/Moustafa-Elgammal/gamewarden/internal/economy"
	"github.com/Moustafa-Elgammal/gamewarden/internal/obs"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy/redisstore"
)

type noStore struct{ *economy.Memory }

func (noStore) AddOnce(context.Context, string, int64, []economy.Row) error {
	return errors.New("down")
}

// A stop writes what is left. What cannot be written is in the metric and in the log.
func TestEconomyAtShutdown(t *testing.T) {
	row := economy.Row{Key: economy.Key{Tenant: "t", Tool: "sell", Unit: "coins", Flow: "in", Day: "2027-01-01"}, Totals: economy.Totals{Calls: 1, Total: 5}}
	good := economy.NewMemory()
	for _, tc := range []struct {
		name    string
		store   economyStore
		dropped string
	}{{"works", good, "0"}, {"down", noStore{economy.NewMemory()}, "2"}} {
		t.Run(tc.name, func(t *testing.T) {
			var log, metrics bytes.Buffer
			reg := obs.NewRegistry()
			r, stop := startEconomy(t.Context(), slog.New(slog.NewTextHandler(&log, nil)), reg, tc.store, 0)
			r.Record(row)
			r.Record(row)
			stop()
			if _, err := reg.WriteTo(&metrics); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(metrics.String(), "\ngamewarden_economy_dropped_total "+tc.dropped+"\n") {
				t.Errorf("metrics:\n%s", metrics.String())
			}
			if said := strings.Contains(log.String(), "not all written"); said != (tc.dropped != "0") {
				t.Errorf("log: %s", log.String())
			}
		})
	}
	rows, err := good.Days(t.Context(), "t", "2027-01-01", "2027-01-01")
	if err != nil || len(rows) != 1 || rows[0].Calls != 2 || rows[0].Total != 10 {
		t.Errorf("stored %v, %v", rows, err)
	}
}

// Without it the page of staff would show zeros.
func TestPolicyStoresTellTheGameUsage(t *testing.T) {
	for _, p := range []policy.Policy{policy.NewMemory(policy.DefaultLimits, nil), redisstore.New(nil, "", policy.DefaultLimits, nil)} {
		if gameUsage(p) == nil {
			t.Errorf("%T does not", p)
		}
	}
}
