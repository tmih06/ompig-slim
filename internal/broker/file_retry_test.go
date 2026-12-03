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
		if waits[0] != transientFileFirstDelay || waits[1] != transientFileFirstDelay*2 {
			t.Fatalf("waits=%v, want exponential backoff", waits)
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
		var total time.Duration
		err := retryTransientFile(isTransient, func() error {
			return errTransient
		}, func(d time.Duration) { total += d })
		if !errors.Is(err, errTransient) {
			t.Fatalf("err=%v, want %v", err, errTransient)
		}
		if total != transientFileBudget {
			t.Fatalf("total wait=%v, want %v", total, transientFileBudget)
		}
	})
}
