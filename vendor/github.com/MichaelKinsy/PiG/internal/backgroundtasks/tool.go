package backgroundtasks

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
)

const ToolName = "background_task"

type Tool struct {
	Manager *Manager
}

func (t *Tool) Name() string  { return ToolName }
func (t *Tool) Label() string { return "Background Task" }
func (t *Tool) ExecutionMode() agent.ToolExecutionMode {
	return agent.ToolModeParallel
}

func (t *Tool) Schema() ai.ToolSchema {
	return ai.ToolSchema{
		Name:        ToolName,
		Description: "Inspect or cancel background tasks started by bash, powershell, or codemode with run_in_background:true. Completion arrives automatically as a notification, so do not poll output in a loop. Actions: list shows task state; output returns the latest partial output or consumes a terminal result; cancel requests termination.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action":  map[string]any{"type": "string", "enum": []string{"list", "output", "cancel"}, "description": "Operation to perform."},
				"task_id": map[string]any{"type": "string", "description": "Background task id, required for output and cancel."},
			},
			"required": []string{"action"},
		},
	}
}

type toolParams struct {
	Action string `json:"action"`
	TaskID string `json:"task_id"`
}

func (t *Tool) Execute(ctx context.Context, toolCallID string, params json.RawMessage, onUpdate agent.ToolUpdateCallback) (agent.AgentToolResult, error) {
	_ = ctx
	_ = toolCallID
	_ = onUpdate
	var parsed toolParams
	if err := json.Unmarshal(params, &parsed); err != nil {
		return TextResult("Invalid background_task arguments: "+err.Error(), true), nil
	}
	switch parsed.Action {
	case "list":
		return TextResult(formatList(t.Manager.List()), false), nil
	case "output":
		if strings.TrimSpace(parsed.TaskID) == "" {
			return TextResult("task_id is required for action=\"output\"", true), nil
		}
		s, err := t.Manager.Output(parsed.TaskID)
		if err != nil {
			return TextResult(err.Error(), true), nil
		}
		return TextResult(formatOutput(s), s.Status == StatusFailed || s.Status == StatusCancelled), nil
	case "cancel":
		if strings.TrimSpace(parsed.TaskID) == "" {
			return TextResult("task_id is required for action=\"cancel\"", true), nil
		}
		s, err := t.Manager.Cancel(parsed.TaskID)
		if err != nil {
			return TextResult(err.Error(), true), nil
		}
		if s.Status == StatusRunning {
			return TextResult(fmt.Sprintf("Cancellation requested for %s. You will be notified when it exits.", s.ID), false), nil
		}
		return TextResult(fmt.Sprintf("Task %s is already %s.", s.ID, s.Status), false), nil
	default:
		return TextResult(fmt.Sprintf("unknown action %q; expected list, output, or cancel", parsed.Action), true), nil
	}
}

func formatList(items []Snapshot) string {
	if len(items) == 0 {
		return "No background tasks in this session."
	}
	var b strings.Builder
	b.WriteString("Background tasks:\n")
	for _, item := range items {
		fmt.Fprintf(&b, "- %s [%s] %s", item.ID, item.Status, item.Tool)
		if item.Summary != "" {
			fmt.Fprintf(&b, ": %s", item.Summary)
		}
		b.WriteByte('\n')
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func formatOutput(s Snapshot) string {
	var b strings.Builder
	fmt.Fprintf(&b, "task_id: %s\ntool: %s\nstatus: %s\n", s.ID, s.Tool, s.Status)
	if s.Status == StatusRunning {
		b.WriteString("note: task is still running; completion will arrive automatically as a notification\n")
	}
	if strings.TrimSpace(s.Output) == "" {
		b.WriteString("output: (none yet)")
	} else {
		b.WriteString("output:\n")
		b.WriteString(s.Output)
	}
	return b.String()
}
