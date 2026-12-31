package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
)

// switchSyncEvery is how often the policy store and the lasting record of the kill switches are compared.
const switchSyncEvery = 5 * time.Second

// switchLoop keeps the kill switches of the policy store and of their record the same until ctx ends. A
// failure changes nothing: what is switched off stays off. It logs when that starts and when it ends.
func switchLoop(ctx context.Context, log *slog.Logger, s policy.SwitchSyncer, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	failing := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := s.SyncSwitches(sctx)
		cancel()
		switch {
		case err != nil && ctx.Err() == nil && !failing:
			log.Error("kill switches are not compared with their record", "err", err)
		case err == nil && failing:
			log.Info("kill switches are compared with their record again")
		}
		failing = err != nil
	}
}
