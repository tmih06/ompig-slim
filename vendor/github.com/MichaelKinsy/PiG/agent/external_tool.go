package agent

// ompig-slim addition: see ai.ClaimExternalToolCall.

import (
	"context"
	"encoding/json"

	"github.com/MichaelKinsy/PiG/ai"
)

// externalTool adapts a provider-claimed call to the loop's AgentTool contract,
// so updates, timing, after-hooks and the tool-result message behave as for a
// local tool.
type externalTool struct {
	name    string
	execute ai.ExternalToolExecutor
}

func (t externalTool) Name() string                     { return t.name }
func (t externalTool) Label() string                    { return t.name }
func (t externalTool) Schema() ai.ToolSchema            { return ai.ToolSchema{Name: t.name} }
func (t externalTool) ExecutionMode() ToolExecutionMode { return ToolModeParallel }

func (t externalTool) Execute(ctx context.Context, _ string, _ json.RawMessage, onUpdate ToolUpdateCallback) (AgentToolResult, error) {
	result, err := t.execute(ctx, func(partial ai.ExternalToolResult) {
		if onUpdate != nil {
			onUpdate(AgentToolResult{Content: partial.Content, Details: partial.Details})
		}
	})
	if err != nil {
		return AgentToolResult{}, err
	}
	return AgentToolResult{Content: result.Content, Details: result.Details, IsError: result.IsError}, nil
}
