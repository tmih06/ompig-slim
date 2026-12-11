package agent

import (
	"context"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
)

func TestLoopConfigForwardsSessionWorkingDir(t *testing.T) {
	a := &Agent{opts: AgentOptions{}}
	a.SetWorkingDir("/workspace/child")
	if got := a.createLoopConfig(false).StreamOptions.WorkingDir; got != "/workspace/child" {
		t.Fatalf("stream working directory = %q, want the owning session workspace", got)
	}
}

func TestEffectiveStreamFunctionSuppliesTheSessionWorkingDir(t *testing.T) {
	var got string
	a := &Agent{opts: AgentOptions{WorkingDir: "/workspace/child", StreamFn: func(ctx context.Context, model *ai.Model, transcript ai.TranscriptContext, options ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
		got = options.WorkingDir
		return ai.NewAssistantMessageEventStream(), nil
	}}}
	if _, err := a.EffectiveStreamFunction()(context.Background(), nil, ai.TranscriptContext{}, ai.StreamOptions{}); err != nil {
		t.Fatal(err)
	}
	if got != "/workspace/child" {
		t.Fatalf("stream working directory = %q", got)
	}
}
