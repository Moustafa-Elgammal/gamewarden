package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/economy"
	"github.com/Moustafa-Elgammal/gamewarden/internal/obs"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
)

type economyStore interface {
	economy.Store
	economy.Writer
}

// startEconomy adds calls up to daily totals in s, and deletes those older than keep once an hour until ctx
// ends. stop writes what is left. Call it after the last call has settled and before the store closes.
//
// A write that failed is sent again with the same number, and the store takes each number once. So a row is
// never counted twice, also when the write had worked and only its answer was lost.
func startEconomy(ctx context.Context, log *slog.Logger, reg *obs.Registry, s economyStore, keep time.Duration) (r *economy.Recorder, stop func()) {
	dropped := reg.NewCounter("gamewarden_economy_dropped_total", "Calls that are missing in the daily economy totals, because they could not be written or kept. No call fails because of it.")
	dropped.Add(0) // there from the start
	r = economy.NewRecorder(s, economy.RecorderConfig{
		OnDrop:  func(calls int64) { dropped.Add(float64(calls)) },
		OnError: func(err error) { log.Error("economy totals", "err", err) },
	})
	if keep > 0 {
		go economyPruneLoop(ctx, log, s, keep)
	}
	return r, func() {
		cctx, cancel := context.WithTimeout(context.Background(), writeTotals)
		defer cancel()
		if err := r.Close(cctx); err != nil {
			log.Error("economy totals were not all written", "err", err)
		}
	}
}

func economyPruneLoop(ctx context.Context, log *slog.Logger, s economy.Store, keep time.Duration) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pctx, cancel := context.WithTimeout(ctx, time.Minute)
			n, err := s.Prune(pctx, time.Now().Add(-keep).UTC().Format(economy.DayFormat))
			cancel()
			if err != nil {
				log.Error("prune economy totals", "err", err, "rows", n)
				continue
			}
			log.Info("pruned economy totals", "rows", n)
		}
	}
}

// gameUsage is p when it can say what all players used today. Otherwise it is nil.
func gameUsage(p policy.Policy) policy.GameUsageReader {
	u, _ := p.(policy.GameUsageReader)
	return u
}
