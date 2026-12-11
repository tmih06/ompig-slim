package codingagent

import (
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
)

func TestFormatElapsedDurationIncludesDays(t *testing.T) {
	for _, test := range []struct {
		elapsed time.Duration
		want    string
	}{
		{elapsed: 24 * time.Hour, want: "1d"},
		{elapsed: 25*time.Hour + 2*time.Minute + 3*time.Second, want: "1d 1h2m3s"},
	} {
		if got := formatElapsedDuration(test.elapsed); got != test.want {
			t.Errorf("formatElapsedDuration(%s) = %q, want %q", test.elapsed, got, test.want)
		}
	}
}

func TestFormatThroughputFormatsLongElapsedTimeReadably(t *testing.T) {
	durationMs := int64(1550700)
	message := agent.AgentMessage{Assistant: &agent.AssistantMessage{
		Role:       "assistant",
		Usage:      &ai.Usage{Output: 1, TotalTokens: 1},
		DurationMs: &durationMs,
	}}

	got := formatThroughput([]agent.AgentMessage{message})
	want := "TPS 0.0 tok/s. out 1, in 0, cache r/w 0/0, total 1, 25m50.7s"
	if got != want {
		t.Fatalf("formatThroughput() = %q, want %q", got, want)
	}
}

func TestFormatThroughputExcludesTimeBetweenModelResponses(t *testing.T) {
	firstDuration, secondDuration := int64(1000), int64(2000)
	messages := []agent.AgentMessage{
		{Assistant: &agent.AssistantMessage{
			Role:       "assistant",
			Timestamp:  1000,
			Usage:      &ai.Usage{Input: 100, Output: 10, TotalTokens: 110},
			DurationMs: &firstDuration,
		}},
		// Eight seconds pass between the first response and the second request, for example while a tool runs.
		{Assistant: &agent.AssistantMessage{
			Role:       "assistant",
			Timestamp:  10000,
			Usage:      &ai.Usage{Input: 150, Output: 20, TotalTokens: 170},
			DurationMs: &secondDuration,
		}},
	}

	got := formatThroughput(messages)
	want := "TPS 10.0 tok/s. out 30, in 250, cache r/w 0/0, total 280, 3s"
	if got != want {
		t.Fatalf("formatThroughput() = %q, want %q", got, want)
	}
}
