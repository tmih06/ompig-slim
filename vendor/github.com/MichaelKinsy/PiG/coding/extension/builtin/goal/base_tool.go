// Package goal is ompig-slim's `goal` built-in tool. The declaration lives in
// PiG's built-in registry rather than a compiled-in extension, so it is active
// with --no-extensions and is removed by --no-builtin-tools like the other
// native tools.
package goal

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding/extension"
	"github.com/MichaelKinsy/PiG/coding/goal"
	"github.com/MichaelKinsy/PiG/internal/codingagent/tools"
)

const ToolName = "goal"

func init() {
	tools.RegisterExtendedBuiltinTool(ToolName, func(options tools.ExtendedBuiltinOptions) tools.ExtendedBuiltinTool {
		return tools.ExtendedBuiltinTool{Definition: definition(goal.TrackerForCWD(options.CWD))}
	})
}

func definition(tracker *goal.Tracker) extension.ToolDefinition {
	return extension.ToolDefinition{
		Name: ToolName, Label: "Goal", Description: "Report the state of the session's persistent autonomous objective. Use get, complete, pause, blocked, or progress. Report blocked when the objective needs input or access you do not have, and progress when a turn advanced it without finishing.",
		PromptSnippet: "Report the state of the session's persistent autonomous objective",
		PromptGuidelines: []string{
			"Report a blocker with the goal tool instead of re-explaining it in prose: `blocked` names the missing input or access, and three reports of the same blocker pause the goal",
			"Report `progress` after a turn that advanced the goal, including read-only research, tests, or verification that changed no file",
		},
		Parameters: json.RawMessage(`{"type":"object","required":["op"],"properties":{"op":{"type":"string","enum":["get","complete","pause","blocked","progress"]},"reason":{"type":"string","description":"What the goal is missing: the input, access, or decision only the user can supply"}}}`),
		Execute: func(_ context.Context, _ string, raw json.RawMessage, _ extension.AgentToolUpdateCallback) (extension.AgentToolResult, error) {
			var input struct {
				Op     string `json:"op"`
				Reason string `json:"reason"`
			}
			if err := json.Unmarshal(raw, &input); err != nil {
				return extension.AgentToolResult{}, err
			}
			var err error
			var extra string
			switch input.Op {
			case "get":
			case "blocked":
				var state *goal.State
				state, err = tracker.Blocked(input.Reason)
				if err == nil && state.Status == goal.StatusPaused {
					extra = pausedNotice(state)
				}
			case "progress":
				err = tracker.Progress()
			case "complete":
				err = tracker.Complete()
			case "pause":
				err = tracker.Pause()
			default:
				err = fmt.Errorf("unknown goal operation %q", input.Op)
			}
			if err != nil {
				return extension.AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: err.Error()}}, IsError: true}, nil
			}
			return toolResult(tracker.Get(), extra), nil
		},
	}
}

func pausedNotice(state *goal.State) string {
	return fmt.Sprintf("Goal paused after %d reports of the same blocker: %s. Supply it, then run /goal resume.", state.BlockerCount, state.Blocker)
}

func toolResult(state *goal.State, extra string) extension.AgentToolResult {
	text := render(state)
	if extra != "" {
		text += "\n\n" + extra
	}
	return extension.AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: text}}, Details: state}
}

func render(state *goal.State) string {
	if state == nil {
		return "No active goal."
	}
	out := fmt.Sprintf("Goal: %s\nStatus: %s\nPokes: %d", state.Objective, state.Status, state.Pokes)
	if state.Blocker != "" {
		out += "\nBlocker: " + state.Blocker
		if state.BlockerCount > 0 {
			out += fmt.Sprintf(" (reported %d×)", state.BlockerCount)
		}
	}
	return out
}
