package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
)

type captureTimeoutOps struct {
	seenTimeout *float64
	err         error
	output      string
}

func (o *captureTimeoutOps) Exec(_ context.Context, _, _ string, opts BashOperationsExecOptions) (BashOperationsResult, error) {
	if opts.Timeout != nil {
		v := *opts.Timeout
		o.seenTimeout = &v
	}
	if o.output != "" && opts.OnData != nil {
		opts.OnData([]byte(o.output))
	}
	if o.err != nil {
		return BashOperationsResult{}, o.err
	}
	code := 0
	return BashOperationsResult{ExitCode: &code}, nil
}

func TestShellToolAppliesDefaultTimeoutWhenOmitted(t *testing.T) {
	ops := &captureTimeoutOps{}
	tool := &BashTool{CWD: t.TempDir(), Operations: ops}
	params, err := json.Marshal(map[string]any{"command": "echo hi"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(context.Background(), "tc_default", params, nil)
	if err != nil || res.IsError {
		t.Fatalf("unexpected error: err=%v res=%+v", err, res)
	}
	if ops.seenTimeout == nil || *ops.seenTimeout != defaultShellTimeoutSeconds {
		t.Fatalf("seenTimeout=%v, want %v", ops.seenTimeout, defaultShellTimeoutSeconds)
	}
}

func TestShellToolRespectsExplicitTimeoutOverride(t *testing.T) {
	ops := &captureTimeoutOps{}
	tool := &BashTool{CWD: t.TempDir(), Operations: ops}
	params, err := json.Marshal(map[string]any{"command": "make test", "timeout": 600})
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(context.Background(), "tc_explicit", params, nil)
	if err != nil || res.IsError {
		t.Fatalf("unexpected error: err=%v res=%+v", err, res)
	}
	if ops.seenTimeout == nil || *ops.seenTimeout != 600 {
		t.Fatalf("seenTimeout=%v, want 600", ops.seenTimeout)
	}
}

func TestShellToolTimeoutErrorIncludesPartialOutputAndHint(t *testing.T) {
	ops := &captureTimeoutOps{
		output: "started solver\n",
		err:    errors.New("timeout:120"),
	}
	tool := &BashTool{CWD: t.TempDir(), Operations: ops}
	params, err := json.Marshal(map[string]any{"command": "python3 slow.py"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(context.Background(), "tc_timeout", params, nil)
	if err != nil || !res.IsError {
		t.Fatalf("expected timeout tool error, got err=%v res=%+v", err, res)
	}
	text := res.Content[0].(ai.TextContent).Text
	for _, want := range []string{"started solver", "Command timed out after 120 seconds", "larger timeout parameter"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in timeout message: %q", want, text)
		}
	}
}
