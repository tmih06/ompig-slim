package broker

import "time"

const (
	transientFileBudget     = 2 * time.Second
	transientFileFirstDelay = 10 * time.Millisecond
	transientFileMaxDelay   = 200 * time.Millisecond
)

// retryTransientFile retries a local file read or atomic rename while Windows
// briefly refuses access because a concurrent rename, reader, or scanner holds
// the path without delete sharing. Non-transient errors return immediately.
func retryTransientFile(transient func(error) bool, op func() error, wait func(time.Duration)) error {
	if wait == nil {
		wait = waitTransientFileDelay
	}
	delay := transientFileFirstDelay
	remaining := transientFileBudget
	for {
		err := op()
		if err == nil || !transient(err) || remaining <= 0 {
			return err
		}
		pause := min(delay, remaining)
		wait(pause)
		remaining -= pause
		delay = min(delay*2, transientFileMaxDelay)
	}
}

func waitTransientFileDelay(delay time.Duration) {
	timer := time.NewTimer(delay)
	<-timer.C
	timer.Stop()
}
