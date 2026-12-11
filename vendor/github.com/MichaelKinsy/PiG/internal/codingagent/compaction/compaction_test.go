package compaction

import (
	"context"
	"testing"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
)

// TestShouldCompactUsesEightyPercentOfTheModelWindow keeps the default policy
// tied to the model's advertised window rather than a fixed reserve amount.
func TestShouldCompactUsesEightyPercentOfTheModelWindow(t *testing.T) {
	settings := DefaultCompactionSettings
	if ShouldCompact(79_999, 100_000, settings) {
		t.Fatal("compaction triggered below the 80% threshold")
	}
	if !ShouldCompact(80_000, 100_000, settings) {
		t.Fatal("compaction did not trigger at the 80% threshold")
	}
	settings.TriggerTokens = 90_000
	if ShouldCompact(85_000, 100_000, settings) {
		t.Fatal("explicit trigger was ignored")
	}
}

type captureSimpleCompleter struct{ options ai.StreamOptions }

func (c *captureSimpleCompleter) CompleteSimple(ctx context.Context, model *ai.Model, systemPrompt string, messages []agent.AgentMessage, options ai.StreamOptions) (string, *ai.Usage, error) {
	c.options = options
	return "summary", &ai.Usage{}, nil
}

func TestSummarizationRequestsAreExplicitlyOneShot(t *testing.T) {
	completer := &captureSimpleCompleter{}
	if _, _, err := completeSummarization(context.Background(), nil, completer, nil, nil, ai.RetryCallbacks{}, "system", nil, ai.StreamOptions{SessionID: "owning-session"}); err != nil {
		t.Fatal(err)
	}
	if !completer.options.OneShot {
		t.Fatal("summarization kept conversational-session semantics")
	}
	if completer.options.SessionID != "owning-session" {
		t.Fatalf("cache/account affinity session = %q", completer.options.SessionID)
	}
}
