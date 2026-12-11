package broker

import (
	"errors"
	"testing"
	"time"
)

func TestRetryTransientFile(t *testing.T) {
	errTransient := errors.New("sharing violation")
	errPermanent := errors.New("permission denied")
	isTransient := func(err error) bool { return errors.Is(err, errTransient) }

	t.Run("retries transient error until success", func(t *testing.T) {
		attempts := 0
		var waits []time.Duration
		err := retryTransientFile(isTransient, func() error {
			attempts++
			if attempts < 3 {
				return errTransient
			}
			return nil
		}, func(d time.Duration) { waits = append(waits, d) })
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if attempts != 3 || len(waits) != 2 {
			t.Fatalf("attempts=%d waits=%v, want 3 attempts and 2 waits", attempts, waits)
		}
		// The delay policy itself (the exact backoff curve) is tuning, not
		// behavior: what must hold is that waits happen between attempts and
		// grow, so a transient fault is not hammered.
		if waits[0] <= 0 || waits[1] <= waits[0] {
			t.Fatalf("waits=%v, want positive, growing waits", waits)
		}
	})

	t.Run("stops immediately on non-transient error", func(t *testing.T) {
		attempts := 0
		waited := 0
		err := retryTransientFile(isTransient, func() error {
			attempts++
			return errPermanent
		}, func(time.Duration) { waited++ })
		if !errors.Is(err, errPermanent) {
			t.Fatalf("err=%v, want %v", err, errPermanent)
		}
		if attempts != 1 || waited != 0 {
			t.Fatalf("attempts=%d waited=%d, want 1 attempt and 0 waits", attempts, waited)
		}
	})

	t.Run("stops once retry budget is exhausted", func(t *testing.T) {
		attempts := 0
		var total time.Duration
		err := retryTransientFile(isTransient, func() error {
			attempts++
			return errTransient
		}, func(d time.Duration) { total += d })
		if !errors.Is(err, errTransient) {
			t.Fatalf("err=%v, want %v", err, errTransient)
		}
		// Behavior, not the tuned budget: a permanently transient fault is
		// retried some bounded number of times and then given up on, never
		// spun forever and never abandoned after a single attempt.
		if attempts < 2 || attempts > 10000 {
			t.Fatalf("attempts=%d, want a bounded retry count above one", attempts)
		}
		if total <= 0 {
			t.Fatalf("total wait=%v, want waits between attempts", total)
		}
	})
}
