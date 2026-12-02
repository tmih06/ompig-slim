package acp

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
)

// The agent loop must settle a harness tool call through the provider: no
// local tool by that name exists, and the result the harness produced is what
// the transcript records.
func TestAgentLoopSettlesHarnessToolCalls(t *testing.T) {
	c := newTestConversation(t)
	loop, err := agent.NewAgent(agent.AgentOptions{
		Model:     c.model,
		SessionID: "loop-session",
		StreamFn: func(ctx context.Context, model *ai.Model, transcript ai.TranscriptContext, options ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
			return c.bridge.stream(ctx, model, transcript, options)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	messages, err := loop.Send(ctx, "please TOOL")
	if err != nil {
		t.Fatal(err)
	}
	var call, result, final bool
	for _, message := range messages {
		switch {
		case message.Assistant != nil && message.Assistant.StopReason == ai.StopReasonToolUse:
			call = true
		case message.ToolResult != nil:
			text, _ := message.ToolResult.Content[0].(ai.TextContent)
			result = message.ToolResult.ToolName == "Bash" && !message.ToolResult.IsError && text.Text == "hi via yes"
		case message.Assistant != nil && message.Assistant.StopReason == ai.StopReasonStop:
			final = textOfAgent(message.Assistant) == "finished"
		}
	}
	if !call || !result || !final {
		t.Fatalf("loop messages = %+v; want a harness tool call, its harness result, and the closing text", messages)
	}
}

func textOfAgent(message *agent.AssistantMessage) string {
	var text strings.Builder
	for _, block := range message.Content {
		if part, ok := block.(ai.TextContent); ok {
			text.WriteString(part.Text)
		}
	}
	return text.String()
}
