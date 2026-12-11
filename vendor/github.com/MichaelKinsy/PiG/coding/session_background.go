package coding

// ompig-slim built-in: session-scoped background execution for long-running
// tools, with push completion notifications instead of agent-blocking waits.
import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/coding/extension"
	"github.com/MichaelKinsy/PiG/internal/backgroundtasks"
)

func (s *Session) BackgroundTasks() *backgroundtasks.Manager { return s.backgroundTasks }

func (s *Session) initBackgroundTasks() error {
	s.backgroundTasks = backgroundtasks.NewManager(backgroundtasks.Host{
		Notify: func(text string) {
			_ = s.SendMessage(extension.CustomMessageRef{CustomType: "background:notification", Content: text, Display: true}, &extension.SendMessageOptions{TriggerTurn: new(true), DeliverAs: extension.DeliverAsSteer})
		},
		ParentRunning: s.IsStreaming,
		Subscribe:     func(fn func(agent.AgentEvent)) func() { return s.Subscribe(AgentSessionEventListener(fn)) },
	})
	allowed := s.backgroundTasksAllowed
	s.toolRegistryMu.Lock()
	s.toolRegistry.base = slices.DeleteFunc(s.toolRegistry.base, func(e sessionToolEntry) bool { _, builtin := e.tool.(*backgroundtasks.Tool); return builtin })
	if allowed {
		tool := &backgroundtasks.Tool{Manager: s.backgroundTasks}
		definition, err := toolDefinition(tool)
		if err != nil {
			s.toolRegistryMu.Unlock()
			return err
		}
		s.toolRegistry.base = append(s.toolRegistry.base, sessionToolEntry{tool: tool, registration: extension.RegisteredTool{Definition: definition, SourceInfo: syntheticToolSource(backgroundtasks.ToolName, "builtin")}})
	}
	s.toolRegistryMu.Unlock()
	return s.RefreshTools()
}

func backgroundTaskSummary(toolName string, args map[string]json.RawMessage) string {
	field := "command"
	if toolName == "codemode" {
		field = "code"
	}
	var value string
	if raw, ok := args[field]; ok {
		_ = json.Unmarshal(raw, &value)
	}
	value = strings.Join(strings.Fields(value), " ")
	const maxSummary = 160
	if len(value) > maxSummary {
		value = value[:maxSummary-1] + "…"
	}
	return value
}

func backgroundableTool(name string) bool {
	return name == "bash" || name == "powershell" || name == "codemode"
}

func backgroundRequested(args json.RawMessage) bool {
	var input struct {
		RunInBackground bool `json:"run_in_background"`
	}
	return json.Unmarshal(args, &input) == nil && input.RunInBackground
}

func stripBackgroundFlag(args json.RawMessage) json.RawMessage {
	var input map[string]json.RawMessage
	if json.Unmarshal(args, &input) != nil {
		return args
	}
	delete(input, "run_in_background")
	out, err := json.Marshal(input)
	if err != nil {
		return args
	}
	return out
}

func (tool *sessionBoundTool) executeInBackground(ctx context.Context, id string, args json.RawMessage) (agent.AgentToolResult, bool) {
	session := tool.session
	if session.backgroundTasks == nil || !backgroundableTool(tool.Name()) || !backgroundRequested(args) {
		return agent.AgentToolResult{}, false
	}
	var input map[string]json.RawMessage
	_ = json.Unmarshal(args, &input)
	summary := backgroundTaskSummary(tool.Name(), input)
	foregroundArgs := stripBackgroundFlag(args)
	snapshot, err := session.backgroundTasks.Start(ctx, tool.Name(), summary, func(taskCtx context.Context, onUpdate agent.ToolUpdateCallback) (agent.AgentToolResult, error) {
		return tool.AgentTool.Execute(taskCtx, id, foregroundArgs, onUpdate)
	})
	if err != nil {
		return backgroundtasks.TextResult("Unable to start background task: "+err.Error(), true), true
	}
	result := backgroundtasks.TextResult("Background task started.\ntask_id: "+snapshot.ID+"\ntool: "+snapshot.Tool+"\nYou will be notified when it completes. Continue other work; use background_task only when you need its latest output or want to cancel it.", false)
	result.Details = map[string]any{"background_task_id": snapshot.ID, "status": string(snapshot.Status), "tool": snapshot.Tool}
	return result, true
}
