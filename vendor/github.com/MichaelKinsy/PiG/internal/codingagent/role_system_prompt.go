package codingagent

import (
	"os"
	"strings"
)

// RoleSystemPrompt resolves a role's authored prompt binding from the settings
// layer that owns it. Project-relative paths stay in the trusted project;
// global-relative paths stay in the agent directory, so opening an untrusted
// checkout cannot redirect a global role at checkout-controlled content. An
// existing path supplies the prompt text; any other nonempty value is literal
// prompt text. The cwd fallback serves in-memory managers that have no layer
// directories of their own.
func RoleSystemPrompt(settings *SettingsManager, role, cwd string) (string, bool) {
	if settings == nil {
		return "", false
	}
	projectSettings := settings.GetProjectSettings()
	globalSettings := settings.GetGlobalSettings()
	merged := settings.Get().Config.ModelTags[role]
	persisted := mergeSettings(globalSettings, projectSettings).Config.ModelTags[role]
	if merged.SystemPrompt != persisted.SystemPrompt || merged.HasSystemPromptOverride() != persisted.HasSystemPromptOverride() {
		// Transient overrides have no settings directory of their own. Resolve
		// their relative paths at the session cwd, as the pre-layering fallback did.
		return resolveRoleSystemPrompt(merged.SystemPrompt, cwd)
	}
	project := projectSettings.Config.ModelTags[role]
	if project.HasSystemPromptOverride() {
		base := settings.CWD()
		if base == "" {
			base = cwd
		}
		return resolveRoleSystemPrompt(project.SystemPrompt, base)
	}
	global := globalSettings.Config.ModelTags[role]
	if global.HasSystemPromptOverride() {
		base := settings.AgentDir()
		if base == "" {
			base = cwd
		}
		return resolveRoleSystemPrompt(global.SystemPrompt, base)
	}
	return resolveRoleSystemPrompt(merged.SystemPrompt, cwd)
}

func resolveRoleSystemPrompt(input, base string) (string, bool) {
	input = strings.TrimSpace(input)
	if input == "" {
		return "", false
	}
	if path, err := ResolvePath(ExpandTildePath(input), base); err == nil {
		if info, statErr := os.Stat(path); statErr == nil && !info.IsDir() {
			if data, readErr := os.ReadFile(path); readErr == nil {
				return strings.TrimPrefix(string(data), "\ufeff"), true
			}
		}
	}
	return input, true
}
