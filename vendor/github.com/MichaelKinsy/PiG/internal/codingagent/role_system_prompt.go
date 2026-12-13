package codingagent

import (
	"os"
	"strings"

	"github.com/MichaelKinsy/PiG/coding/extension"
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
	settings.mu.RLock()
	merged := settings.merged.Config.ModelTags[role]
	project := settings.project.Config.ModelTags[role]
	global := settings.global.Config.ModelTags[role]
	projectBase := settings.cwd
	globalBase := settings.agentDir
	settings.mu.RUnlock()

	// Mirror Config.Merge's systemPrompt overlay for only the one tag needed
	// here. Reading the layers under one lock avoids cloning whole settings
	// snapshots on every prompt construction.
	persistedPrompt := global.SystemPrompt
	persistedSet := global.HasSystemPromptOverride()
	if project.SystemPrompt != "" || project.HasSystemPromptOverride() {
		persistedPrompt = project.SystemPrompt
		persistedSet = project.HasSystemPromptOverride()
	}
	if merged.SystemPrompt != persistedPrompt || merged.HasSystemPromptOverride() != persistedSet {
		// Transient overrides have no settings directory of their own. Resolve
		// their relative paths at the session cwd, as the pre-layering fallback did.
		return resolveRoleSystemPrompt(merged.SystemPrompt, cwd)
	}
	prompt := merged.SystemPrompt
	base := cwd
	if project.HasSystemPromptOverride() {
		prompt = project.SystemPrompt
		base = projectBase
	} else if global.HasSystemPromptOverride() {
		prompt = global.SystemPrompt
		base = globalBase
	}
	if base == "" {
		base = cwd
	}
	return resolveRoleSystemPrompt(prompt, base)
}

// WithRoleSystemPrompt returns prompt construction options with the active
// role's custom prompt overlaid. The input is left unchanged because stored
// base options are shared with reload and extension callers.
func WithRoleSystemPrompt(options *extension.BuildSystemPromptOptions, settings *SettingsManager, role, cwd string) *extension.BuildSystemPromptOptions {
	if options == nil || role == "" {
		return options
	}
	custom, ok := RoleSystemPrompt(settings, role, cwd)
	if !ok {
		return options
	}
	overlaid := *options
	overlaid.CustomPrompt = custom
	overlaid.CustomPromptSet = true
	return &overlaid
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
