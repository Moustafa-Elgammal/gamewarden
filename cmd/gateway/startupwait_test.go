package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestWaitForDependency(t *testing.T) {
	defer func(b, m time.Duration) { startupBackoff, startupBackoffMax = b, m }(startupBackoff, startupBackoffMax)
	startupBackoff, startupBackoffMax = time.Millisecond, 4*time.Millisecond

	errDown := errors.New("connection refused")
	tests := []struct {
		name         string
		budget       time.Duration
		failFirst    int // attempts that fail before one succeeds; -1 never succeeds
		wantErr      error
		wantAttempts func(int) bool
		wantRetries  func(int) bool
	}{
		{"up at once", time.Second, 0, nil, eq(1), eq(0)},
		{"up after two failures", time.Second, 2, nil, eq(3), eq(2)},
		{"never up: gives up with the last error", 30 * time.Millisecond, -1, errDown, atLeast(2), atLeast(1)},
		{"budget 0: one attempt, no retry", 0, -1, errDown, eq(1), eq(0)},
		{"budget 0 and up: one attempt", 0, 0, nil, eq(1), eq(0)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			attempts, retries := 0, 0
			err := waitForDependency(context.Background(), tt.budget, time.Second,
				func(context.Context) error {
					attempts++
					if tt.failFirst < 0 || attempts <= tt.failFirst {
						return errDown
					}
					return nil
				},
				func(n int, wait time.Duration, err error) {
					retries++
					if n != retries {
						t.Errorf("onRetry attempt number %d, want %d", n, retries)
					}
					if wait <= 0 || wait > startupBackoffMax {
						t.Errorf("onRetry wait %v, want in (0, %v]", wait, startupBackoffMax)
					}
					if !errors.Is(err, errDown) {
						t.Errorf("onRetry err %v, want %v", err, errDown)
					}
				})
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("err = %v, want %v", err, tt.wantErr)
			}
			if !tt.wantAttempts(attempts) {
				t.Errorf("attempts = %d", attempts)
			}
			if !tt.wantRetries(retries) {
				t.Errorf("retries = %d", retries)
			}
		})
	}
}

// Each attempt runs under its own timeout, so a dependency that hangs (a connect that never
// returns) is retried instead of holding the whole budget.
func TestWaitForDependencyPerTryTimeout(t *testing.T) {
	defer func(b, m time.Duration) { startupBackoff, startupBackoffMax = b, m }(startupBackoff, startupBackoffMax)
	startupBackoff, startupBackoffMax = time.Millisecond, time.Millisecond

	attempts := 0
	start := time.Now()
	err := waitForDependency(context.Background(), 100*time.Millisecond, 20*time.Millisecond,
		func(ctx context.Context) error {
			attempts++
			if attempts == 1 {
				<-ctx.Done() // hangs until the per-try timeout
				return ctx.Err()
			}
			return nil
		}, nil)
	if err != nil {
		t.Fatalf("err = %v, want nil after the hung attempt times out", err)
	}
	if attempts != 2 {
		t.Errorf("attempts = %d, want 2", attempts)
	}
	if took := time.Since(start); took > 90*time.Millisecond {
		t.Errorf("took %v: the first attempt was not cut off at its 20ms timeout", took)
	}
}

// A cancelled parent context (the process is shutting down) stops the wait at once.
func TestWaitForDependencyStopsOnCancel(t *testing.T) {
	defer func(b, m time.Duration) { startupBackoff, startupBackoffMax = b, m }(startupBackoff, startupBackoffMax)
	startupBackoff, startupBackoffMax = time.Hour, time.Hour

	ctx, cancel := context.WithCancel(context.Background())
	errDown := errors.New("down")
	done := make(chan error, 1)
	go func() {
		done <- waitForDependency(ctx, time.Hour, time.Second,
			func(context.Context) error { return errDown },
			func(int, time.Duration, error) { cancel() })
	}()
	select {
	case err := <-done:
		if !errors.Is(err, errDown) {
			t.Errorf("err = %v, want the last attempt's error", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waitForDependency kept waiting after its context was cancelled")
	}
}

func eq(n int) func(int) bool      { return func(got int) bool { return got == n } }
func atLeast(n int) func(int) bool { return func(got int) bool { return got >= n } }
