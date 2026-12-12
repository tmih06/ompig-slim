package codingagent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/MichaelKinsy/PiG/internal/modelroles"
)

type rolePromptHandle struct {
	InteractiveSessionHandle
	role string
}

func (h *rolePromptHandle) ActiveModelRole() string      { return h.role }
func (h *rolePromptHandle) ActiveModelRoleColor() string { return "" }

func TestInteractiveRoleSwitchUsesConfiguredSystemPrompt(t *testing.T) {
	cwd := t.TempDir()
	const sentinel = "INTERACTIVE_ROLE_PROMPT_SENTINEL"
	if err := os.WriteFile(filepath.Join(cwd, "research-system.md"), []byte(sentinel), 0o600); err != nil {
		t.Fatal(err)
	}
	tag := modelroles.Tag{Name: "Research"}
	tag.SetSystemPrompt("research-system.md")
	settings := NewInMemorySettingsManager(Settings{})
	settings.ApplyOverrides(Settings{Config: modelroles.Config{ModelTags: map[string]modelroles.Tag{"research": tag}}})
	handle := &rolePromptHandle{}
	mode := &InteractiveMode{opts: InteractiveModeOptions{CWD: cwd, SettingsManager: settings, SessionHandle: handle}}

	if got := mode.currentSystemPromptOptions().CustomPrompt; got != "" {
		t.Fatalf("roleless prompt = %q", got)
	}
	handle.role = "research"
	if got := mode.currentSystemPromptOptions().CustomPrompt; got != sentinel {
		t.Fatalf("role prompt = %q, want %q", got, sentinel)
	}
	if stored := mode.baseSystemPromptOptions.Load(); stored == nil || stored.CustomPrompt != "" {
		t.Fatalf("role prompt mutated the stored base options: %+v", stored)
	}
	handle.role = ""
	if got := mode.currentSystemPromptOptions().CustomPrompt; got != "" {
		t.Fatalf("switched-away prompt = %q", got)
	}
}
