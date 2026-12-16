package main

import (
	"context"
	"time"
)

// startupBackoff is the wait before the second attempt; it doubles after each failure up to
// startupBackoffMax. Variables so tests can shrink them.
var (
	startupBackoff    = 250 * time.Millisecond
	startupBackoffMax = 5 * time.Second
)

// waitForDependency runs attempt until it succeeds, budget is spent, or ctx ends, and returns the
// last error when it gives up. Each attempt gets its own perTry timeout. A budget of 0 makes one
// attempt.
//
// It is for the dependencies the gateway needs before it can serve (Redis, Postgres). Pods that
// start together can fail to reach a ready Service for their first seconds, and a single short
// attempt then exits the process and counts as a restart. Retrying for a bounded time rides that
// out. A dependency that never answers still ends the process when the budget runs out: the
// gateway never starts without its stores.
//
// onRetry, if not nil, is called after each failed attempt that will be retried, with the attempt
// number (from 1), the wait before the next one, and the error.
func waitForDependency(ctx context.Context, budget, perTry time.Duration, attempt func(context.Context) error, onRetry func(n int, wait time.Duration, err error)) error {
	deadline := time.Now().Add(budget)
	wait := startupBackoff
	for n := 1; ; n++ {
		actx, cancel := context.WithTimeout(ctx, perTry)
		err := attempt(actx)
		cancel()
		if err == nil {
			return nil
		}
		left := time.Until(deadline)
		if left <= 0 || ctx.Err() != nil {
			return err
		}
		sleep := min(wait, left)
		if onRetry != nil {
			onRetry(n, sleep, err)
		}
		t := time.NewTimer(sleep)
		select {
		case <-ctx.Done():
			t.Stop()
			return err
		case <-t.C:
		}
		wait = min(wait*2, startupBackoffMax)
	}
}
