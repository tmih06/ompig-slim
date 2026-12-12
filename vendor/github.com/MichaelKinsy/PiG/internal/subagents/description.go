package subagents

import (
	_ "embed"
	"os"
	"path/filepath"
	"strings"
)

// Model-facing descriptions for the built-in delegation tools.
//
//go:embed agent-description.txt
var fullAgentDescription string

//go:embed agent-description-compact.txt
var compactAgentDescription string

func (m *Manager) toolDescription() string {
	return m.toolDescriptionForRoles(m.agentRoles())
}

func (m *Manager) toolDescriptionForRoles(roles []agentRole) string {
	s := m.Settings()
	isolation, shortIsolation, schedule := "", "", ""
	if s.WorktreeIsolation {
		isolation = "\n- Use isolation: \"worktree\" to give the agent its own git worktree (safe parallel file modifications); leave it unset, or pass \"off\", for none. The worktree is removed when the agent finishes; if it made changes, they are committed to a branch and the branch is named in the result."
		shortIsolation = "\n- isolation: \"worktree\" gives the agent its own git worktree (removed on completion); changes land on a branch named in the result."
	}
	if s.SchedulingEnabled {
		schedule = "\n- Use `schedule` only when the user explicitly asked for scheduled / recurring / delayed execution (e.g. \"every Monday\", \"in an hour\"). Don't auto-schedule from vague intent like \"monitor X\" — run once now or ask."
	}
	template := fullAgentDescription
	switch s.ToolDescriptionMode {
	case "compact":
		template = compactAgentDescription
	case "custom":
		for _, path := range []string{filepath.Join(m.host.CWD, ".pi", "agent-tool-description.md"), filepath.Join(m.host.AgentDir, "agent-tool-description.md")} {
			b, err := os.ReadFile(path)
			if err == nil && strings.TrimSpace(string(b)) != "" {
				template = strings.TrimSpace(string(b))
				break
			}
		}
	}
	description := strings.NewReplacer("{{isolationGuideline}}", isolation, "{{isolationCompactGuideline}}", shortIsolation, "{{scheduleGuideline}}", schedule).Replace(template)
	return description + "\n\n" + agentRoleGuidance(roles)
}
