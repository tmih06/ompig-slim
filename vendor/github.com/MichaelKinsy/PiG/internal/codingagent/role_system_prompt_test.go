package codingagent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/MichaelKinsy/PiG/internal/modelroles"
)

func writeRoleSettings(t *testing.T, path, prompt string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(prompt)
	if err != nil {
		t.Fatal(err)
	}
	settings := `{"modelTags":{"research":{"systemPrompt":` + string(encoded) + `}}}`
	if err := os.WriteFile(path, []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writePromptFile(t *testing.T, dir, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "research-system.md"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRoleSystemPromptRelativePathsStayInTheirSettingsLayer(t *testing.T) {
	cwd := t.TempDir()
	agentDir := t.TempDir()
	writeRoleSettings(t, filepath.Join(agentDir, "settings.json"), "research-system.md")
	writePromptFile(t, agentDir, "GLOBAL_AGENT_PROMPT")
	writePromptFile(t, cwd, "CHECKOUT_CONTROLLED_PROMPT")
	settings := NewSettingsManager(cwd, agentDir)

	got, ok := RoleSystemPrompt(settings, "research", cwd)
	if !ok || got != "GLOBAL_AGENT_PROMPT" {
		t.Fatalf("global relative prompt = %q, %v; want the agent-dir file", got, ok)
	}

	writeRoleSettings(t, filepath.Join(ProjectConfigDir(cwd), "settings.json"), "research-system.md")
	settings = NewSettingsManager(cwd, agentDir)
	got, ok = RoleSystemPrompt(settings, "research", cwd)
	if !ok || got != "CHECKOUT_CONTROLLED_PROMPT" {
		t.Fatalf("trusted project relative prompt = %q, %v; want the project file", got, ok)
	}
}

func TestRoleSystemPromptGlobalRelativePathIgnoresCheckoutWithoutAgentFile(t *testing.T) {
	cwd := t.TempDir()
	agentDir := t.TempDir()
	writeRoleSettings(t, filepath.Join(agentDir, "settings.json"), "research-system.md")
	writePromptFile(t, cwd, "CHECKOUT_CONTROLLED_PROMPT")
	settings := NewSettingsManager(cwd, agentDir)

	got, ok := RoleSystemPrompt(settings, "research", cwd)
	if !ok || got != "research-system.md" {
		t.Fatalf("missing global prompt file = %q, %v; want the binding as literal text", got, ok)
	}
}

func TestRoleSystemPromptHonorsTransientOverrides(t *testing.T) {
	cwd := t.TempDir()
	saved := modelroles.Tag{}
	saved.SetSystemPrompt("SAVED_ROLE_PROMPT")
	settings := NewInMemorySettingsManager(Settings{Config: modelroles.Config{ModelTags: map[string]modelroles.Tag{"research": saved}}})

	replacement := modelroles.Tag{}
	replacement.SetSystemPrompt("OVERRIDE_ROLE_PROMPT")
	settings.ApplyOverrides(Settings{Config: modelroles.Config{ModelTags: map[string]modelroles.Tag{"research": replacement}}})
	got, ok := RoleSystemPrompt(settings, "research", cwd)
	if !ok || got != "OVERRIDE_ROLE_PROMPT" {
		t.Fatalf("override prompt = %q, %v; want the transient replacement", got, ok)
	}

	cleared := modelroles.Tag{}
	cleared.SetSystemPrompt("")
	settings.ApplyOverrides(Settings{Config: modelroles.Config{ModelTags: map[string]modelroles.Tag{"research": cleared}}})
	got, ok = RoleSystemPrompt(settings, "research", cwd)
	if ok || got != "" {
		t.Fatalf("cleared prompt = %q, %v; want no role prompt", got, ok)
	}
}
