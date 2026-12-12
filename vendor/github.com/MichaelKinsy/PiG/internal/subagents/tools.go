package subagents

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/modelroles"
)

var ToolNames = []string{"new_subagent", "get_subagent_result", "steer_subagent"}

type agentRole struct{ Name, Purpose string }

var defaultAgentRoles = map[string]string{
	"task": "Default coding worker. Implement the change, run the checks, and finish the task end to end.",
	"smol": "Research and codebase scout. Read, search, and report findings for a question.",
	"slow": "Heavy brainstorm, review, and analysis. Weigh design options and give a judgment.",
}

func (m *Manager) roleConfig() modelroles.Config {
	if m.host.RoleConfig != nil {
		return m.host.RoleConfig()
	}
	return modelroles.Config{}
}

func (m *Manager) agentRoles() []agentRole {
	roles := []agentRole{}
	for _, name := range m.roleConfig().SubagentRoles() {
		purpose, builtin := defaultAgentRoles[name]
		if !builtin {
			purpose = "Custom role. Use it when its configured model and system prompt match the work."
			if info := m.roleConfig().RoleInfo(name); info.Name != "" && info.Name != name {
				purpose = "Custom " + info.Name + " role. Use it when its configured model and system prompt match the work."
			}
		}
		roles = append(roles, agentRole{Name: "@" + name, Purpose: purpose})
	}
	return roles
}

func (m *Manager) agentRoleNames() []string {
	roles := m.agentRoles()
	names := make([]string, 0, len(roles))
	for _, role := range roles {
		names = append(names, role.Name)
	}
	return names
}

func (m *Manager) defaultAgentRole() string {
	names := m.agentRoleNames()
	if slices.Contains(names, "@task") {
		return "@task"
	}
	if len(names) > 0 {
		return names[0]
	}
	return "@task"
}

func (m *Manager) isAgentRole(name string) bool {
	for _, role := range m.agentRoles() {
		if role.Name == name {
			return true
		}
	}
	return false
}
func (m *Manager) agentRoleGuidance() string {
	roles := m.agentRoles()
	lines := make([]string, 0, len(roles)+1)
	lines = append(lines, "Choose the role whose purpose matches the work. Any other value is rejected:")
	for _, role := range roles {
		lines = append(lines, "- "+role.Name+". "+role.Purpose)
	}
	return strings.Join(lines, "\n")
}

func IsTool(name string) bool {
	for _, n := range ToolNames {
		if n == name {
			return true
		}
	}
	return false
}

type Tool struct {
	Manager                     *Manager
	ToolName, Owner, WorkflowID string
}

func (t *Tool) Name() string { return t.ToolName }
func (t *Tool) Label() string {
	switch t.ToolName {
	case "new_subagent":
		return "New Subagent"
	case "get_subagent_result":
		return "Get Subagent Result"
	case "steer_subagent":
		return "Steer Subagent"
	}
	return t.ToolName
}
func (t *Tool) ExecutionMode() agent.ToolExecutionMode { return agent.ToolModeParallel }
func property(kind, description string) map[string]any {
	return map[string]any{"type": kind, "description": description}
}
func (t *Tool) Schema() ai.ToolSchema {
	props := map[string]any{}
	required := []string{}
	description := ""
	s := t.Manager.Settings()
	switch t.ToolName {
	case "new_subagent":
		description = t.Manager.toolDescription()
		// The enum carries the role names; each role's purpose is in the tool description above,
		// so restating it here would be a second copy to keep in sync.
		defaultRole := t.Manager.defaultAgentRole()
		role := map[string]any{"type": "string", "enum": t.Manager.agentRoleNames(), "description": fmt.Sprintf("Optional agent role. Defaults to %s; choose the one whose purpose matches the work.", defaultRole)}
		backgroundDefault := s.BackgroundByDefault && t.Owner == ""
		runInBackground := property("boolean", fmt.Sprintf("Run without blocking the caller. Default %t; set false inside codemode when a script must await the result.", backgroundDefault))
		props = map[string]any{"prompt": property("string", "The task for the agent to perform."), "description": property("string", "Short (3-5 word) task description shown in UI."), "role": role, "tool": map[string]any{"type": "array", "items": map[string]any{"type": "string", "minLength": 1}, "description": "Optional list of tool names the agent may use; omit it for the session default."}, "name": property("string", "Optional memorable handle (letters, digits, underscores and hyphens)."), "resume": property("string", "Resume an agent ID or handle after its current run finishes, preserving conversation."), "isolated": property("boolean", "Only built-in tools; omit extension and MCP tools."), "inherit_context": property("boolean", "Fork parent conversation into the agent. Default false."), "run_in_background": runInBackground}
		if s.WorktreeIsolation {
			props["isolation"] = map[string]any{"type": "string", "enum": []string{"off", "worktree"}, "description": "off (default) uses current checkout; worktree creates an isolated copy at HEAD, without uncommitted main-checkout changes."}
		}
		if s.SchedulingEnabled && t.Owner == "" {
			props["schedule"] = property("string", "Six-field cron, recurring interval (5m), relative one-shot (+10m), or ISO timestamp. Cannot combine with resume, inherit_context or foreground.")
		}
		required = []string{"prompt", "description"}
	case "get_subagent_result":
		if t.Owner == "" {
			description = "Retrieve the agent's exact final result. Returns immediately: a finished agent yields its result; a running one returns a pending receipt and its exact result arrives automatically as a completion notification when it finishes. Do not poll or re-request while pending. The result details carry outcome: running, completed, failed, canceled or exhausted, plus partial when the text stopped short of a finished answer. An empty result with outcome completed is the agent's real answer."
			props = map[string]any{"agent_id": property("string", "Agent ID or handle."), "wait": property("boolean", "Accepted for compatibility; the call always returns immediately. Default false.")}
		} else {
			description = "Retrieve the agent's exact final result. Short notifications already contain a preview. Use wait:true when completion is required; do not poll. The result details carry outcome: running, completed, failed, canceled or exhausted, plus partial when the text stopped short of a finished answer. An empty result with outcome completed is the agent's real answer."
			props = map[string]any{"agent_id": property("string", "Agent ID or handle."), "wait": property("boolean", "Wait for completion. Default false.")}
		}
		required = []string{"agent_id"}
	case "steer_subagent":
		description = "Send a message to a running agent. Delivered after the current tool execution as a user message, without restarting."
		props = map[string]any{"agent_id": property("string", "Agent ID or handle."), "message": property("string", "Steering message.")}
		required = []string{"agent_id", "message"}
	}
	return ai.ToolSchema{Name: t.Name(), Description: description, Parameters: map[string]any{"type": "object", "properties": props, "required": required}}
}
func textResult(text string, details any) agent.AgentToolResult {
	return agent.AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: text}}, Details: details}
}

// toolResultPreview bounds model-visible completion text while keeping the full
// result in Record for explicit retrieval and persistence.
func toolResultPreview(text string) string {
	return clip(text, maxToolResultPreview)
}
func (t *Tool) Execute(ctx context.Context, callID string, raw json.RawMessage, update agent.ToolUpdateCallback) (result agent.AgentToolResult, err error) {
	defer func() {
		if err == nil {
			result.Usage = t.Manager.DrainUsage(t.Owner)
		}
	}()
	if !t.Manager.Settings().Enabled {
		return agent.AgentToolResult{}, fmt.Errorf("subagents are disabled; enable with /subagents on")
	}
	switch t.ToolName {
	case "new_subagent":
		var p Params
		if err := json.Unmarshal(raw, &p); err != nil {
			return agent.AgentToolResult{}, err
		}
		if strings.TrimSpace(p.Role) == "" {
			p.Role = t.Manager.defaultAgentRole()
		}
		if !t.Manager.isAgentRole(p.Role) {
			return agent.AgentToolResult{}, fmt.Errorf("role must be one of %s", strings.Join(t.Manager.agentRoleNames(), ", "))
		}
		for _, name := range p.Tools {
			if strings.TrimSpace(name) == "" {
				return agent.AgentToolResult{}, fmt.Errorf("tool names must not be empty")
			}
		}
		p.Model = p.Role
		p.Type = ""
		// The parent model must not be able to choose a tiny cap that truncates
		// the child before it can complete. Explicit agent configuration remains
		// the owner of any deliberate turn limit.
		p.MaxTurns = nil
		r, err := t.Manager.Spawn(ctx, p, t.Owner, t.WorkflowID)
		if err != nil {
			return agent.AgentToolResult{}, err
		}
		if r.Status == "scheduled" {
			return textResult(r.Result, r), nil
		}
		if r.Background {
			return textResult(backgroundResult(r), r), nil
		}
		waitCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		done := make(chan struct{})
		updatesDone := make(chan struct{})
		agentID := r.ID
		if update != nil {
			go func() {
				defer close(updatesDone)
				ticker := time.NewTicker(200 * time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-done:
						return
					case <-waitCtx.Done():
						return
					case <-ticker.C:
						if current, e := t.Manager.Consume(agentID, t.Owner); e == nil {
							update(textResult("", current))
						}
					}
				}
			}()
		} else {
			close(updatesDone)
		}
		r, err = t.Manager.Wait(ctx, r.ID, t.Owner, true)
		cancel()
		close(done)
		<-updatesDone
		if err != nil {
			return agent.AgentToolResult{}, err
		}
		if r.Active() {
			return textResult(backgroundResult(r), r), nil
		}
		// The envelope carries the outcome, so the text keeps the exact result for
		// a completed child and states an incomplete one instead of returning
		// nothing the model could read as success.
		result := textResult(toolResultPreview(retrievalText(r)), r.Envelope())
		result.IsError = r.Outcome() != OutcomeCompleted && r.Outcome() != OutcomeRunning
		return result, nil
	case "get_subagent_result":
		var p struct {
			ID   string `json:"agent_id"`
			Wait bool
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return agent.AgentToolResult{}, err
		}
		var r Record
		if t.Owner != "" {
			// A nested agent has no notification route of its own, so it keeps
			// the synchronous contract: wait:true blocks for its own child and
			// wait:false observes without claiming anything.
			var err error
			if p.Wait {
				r, err = t.Manager.Wait(ctx, p.ID, t.Owner, false)
			} else {
				r, err = t.Manager.Consume(p.ID, t.Owner)
			}
			if err != nil {
				if wf, ok := t.Manager.Workflow(p.ID); ok {
					if p.Wait || !wf.Active() {
						var waitErr error
						wf, waitErr = t.Manager.WaitWorkflow(ctx, p.ID)
						if waitErr != nil {
							return agent.AgentToolResult{}, waitErr
						}
					}
					return textResult(wf.ResultText(), wf), nil
				}
				return agent.AgentToolResult{}, err
			}
		} else {
			if err := ctx.Err(); err != nil {
				return agent.AgentToolResult{}, err
			}
			var d resultDisposition
			var reqErr error
			r, d, reqErr = t.Manager.RequestResult(p.ID)
			if reqErr != nil {
				wf, wd, werr := t.Manager.RequestWorkflowResult(p.ID)
				if werr != nil {
					return agent.AgentToolResult{}, reqErr
				}
				if wd != resultReady {
					return textResult(resultRequestText(wf.ID, "a workflow", wd), wf), nil
				}
				return textResult(wf.ResultText(), wf), nil
			}
			if d != resultReady {
				return textResult(resultRequestText(r.ID, "an agent", d), r.Envelope()), nil
			}
		}
		// Retrieval reports an incomplete child as a failure result as well, so a
		// caller that reads only the result shape is not told it succeeded.
		result := textResult(retrievalText(r), r.Envelope())
		result.IsError = r.Outcome() != OutcomeCompleted && r.Outcome() != OutcomeRunning
		return result, nil
	case "steer_subagent":
		var p struct {
			ID      string `json:"agent_id"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return agent.AgentToolResult{}, err
		}
		if err := t.Manager.Steer(p.ID, p.Message, t.Owner); err != nil {
			return agent.AgentToolResult{}, err
		}
		return textResult("Steering message sent to agent "+p.ID, nil), nil
	}
	return agent.AgentToolResult{}, fmt.Errorf("unknown subagent tool %q", t.ToolName)
}
func backgroundResult(r Record) string {
	return fmt.Sprintf("Subagent launched in background.\nagent_id: %s\nhandle: @%s\noutput_file: %s\nYou will be notified on completion. Continue other work; use get_subagent_result for the full result or steer_subagent to redirect it.", r.ID, r.Handle, r.OutputFile)
}

func resultRequestText(id, kind string, d resultDisposition) string {
	status := fmt.Sprintf("Result pending: %s %s is still running.", kind, id)
	if d == resultRepeated {
		status += " Its exact result is already pending"
	} else {
		status += " Its exact result is pending"
	}
	return status + " and will arrive automatically when the subagent finishes; do not re-request or poll."
}
