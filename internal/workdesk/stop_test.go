package workdesk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestStopWaitsForTheRunningTool(t *testing.T) {
	path := filepath.Join(t.TempDir(), DefaultControlFile)
	if err := os.WriteFile(path, []byte(`{"stop":true}`+"\n"+`{"seq":9,"content":"too late"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	busy, stopped := true, 0
	watcher := &controlWatcher{path: path, diagnostics: io.Discard, stopper: &residentStopper{
		busy: func() bool { return busy },
		stop: func() { stopped++ },
	}}
	watcher.poll(t.Context())
	if stopped != 0 {
		t.Fatal("stopped during a tool call")
	}
	busy = false
	watcher.poll(t.Context())
	if stopped == 0 {
		t.Error("did not stop once the tool finished")
	}
}

func TestStopExitsCleanlyOnlyForItsOwnCancellation(t *testing.T) {
	stopped, stop := context.WithCancelCause(t.Context())
	stop(errStopRequested)
	shutdown, cancel := context.WithCancelCause(t.Context())
	cancel(nil)
	lost := errors.New("write the receipt: broken pipe")
	for name, test := range map[string]struct {
		ctx       context.Context
		err, want error
	}{
		"stop cancels the wait":  {stopped, fmt.Errorf("wait: %w", context.Canceled), nil},
		"stop cancels the model": {stopped, fmt.Errorf("model: %w", errStopRequested), nil},
		"stop between turns":     {stopped, nil, nil},
		"a failure after a stop": {stopped, lost, lost},
		"a cancel without stop":  {shutdown, context.Canceled, context.Canceled},
	} {
		if got := residentExit(test.ctx, test.err); !errors.Is(got, test.want) {
			t.Errorf("%s: %v, want %v", name, got, test.want)
		}
	}
}
