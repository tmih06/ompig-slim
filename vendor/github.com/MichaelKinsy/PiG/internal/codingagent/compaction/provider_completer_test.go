package compaction

import (
	"context"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
)

func TestReplayUnsafeSummaryFailureIsNotRetried(t *testing.T) {
	calls := 0
	completer := ProviderCompleter{StreamFn: func(context.Context, *ai.Model, ai.TranscriptContext, ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
		calls++
		stream := ai.NewAssistantMessageEventStream()
		stream.End(&ai.AssistantMessage{StopReason: ai.StopReasonError, ErrorMessage: "connection reset by peer", ReplayUnsafe: true})
		return stream, nil
	}}
	_, _, err := completeSimpleWithRetries(t.Context(), &ai.RetryPolicy{Enabled: true, MaxRetries: 3, BaseDelayMs: 1}, ai.RetryCallbacks{}, func() (string, *ai.Usage, error) {
		return completer.CompleteSimple(t.Context(), nil, "summary", []agent.AgentMessage{}, ai.StreamOptions{})
	})
	if err == nil || !strings.Contains(err.Error(), "connection reset by peer") {
		t.Fatalf("summary error = %v", err)
	}
	if calls != 1 {
		t.Fatalf("replay-unsafe summary retried hidden harness work: calls=%d", calls)
	}
}
