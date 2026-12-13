package codingagent

import (
	"testing"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
)

func TestToolBodyRendererForCallLeavesMultiReadAsPlainOutput(t *testing.T) {
	result := agent.AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "--- one.txt ---\none\n\n--- two.txt ---\ntwo\n"}}}

	multi := ai.ToolCall{Name: "read", Arguments: map[string]any{"path": []any{"one.txt", "two.txt"}}}
	if body := toolBodyRendererForCall(multi, result, nil); body != nil {
		t.Fatal("multi-path read kept a single-file body renderer instead of the generic plain-output fallback")
	}

	single := ai.ToolCall{Name: "read", Arguments: map[string]any{"path": "one.txt"}}
	if body := toolBodyRendererForCall(single, result, nil); body == nil {
		t.Fatal("single-path read lost its structured body renderer")
	}
}
