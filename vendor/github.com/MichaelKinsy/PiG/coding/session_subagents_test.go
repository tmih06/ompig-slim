package coding

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	icodingagent "github.com/MichaelKinsy/PiG/internal/codingagent"
	"github.com/MichaelKinsy/PiG/internal/modelroles"
	"github.com/MichaelKinsy/PiG/internal/subagents"
)

func TestBuiltinSubagentsToggleAndToolSelection(t *testing.T) {
	t.Setenv("PI_OFFLINE", "1")
	t.Setenv("PIG_HOME", t.TempDir())
	cwd, dir := t.TempDir(), t.TempDir()
	svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: dir, SettingsManager: icodingagent.NewInMemorySettingsManager(Settings{})})
	if err != nil {
		t.Fatal(err)
	}
	defer svcs.Close()
	for _, test := range []struct {
		name string
		opts SessionOptions
		want bool
	}{{"default", SessionOptions{}, true}, {"explicit allowlist", SessionOptions{AllowedTools: map[string]struct{}{"read": {}}}, false}, {"no tools", SessionOptions{NoTools: "all"}, false}, {"no builtins", SessionOptions{SkipBuiltinTools: true}, false}, {"excluded", SessionOptions{ExcludedTools: map[string]struct{}{"new_subagent": {}}}, false}} {
		t.Run(test.name, func(t *testing.T) {
			if err := subagents.SaveSettings(cwd, map[string]any{"enabled": false}); err != nil {
				t.Fatal(err)
			}
			opts := test.opts
			opts.NoSession = true
			opts.ResourceLoader = NoResources
			s, err := NewSession(svcs, opts)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if slices.Contains(s.ActiveToolNames(), "new_subagent") {
				t.Fatal("disabled Agent exposed")
			}
			out, err := s.DispatchSlash("/subagents on")
			if err != nil || len(out) == 0 {
				t.Fatalf("toggle on failed: %v %v", out, err)
			}
			if got := slices.Contains(s.ActiveToolNames(), "new_subagent"); got != test.want {
				t.Fatalf("Agent exposed=%t; want %t, tools=%v", got, test.want, s.ActiveToolNames())
			}
			if _, err = s.DispatchSlash("/subagents off"); err != nil {
				t.Fatal(err)
			}
			for _, name := range s.ActiveToolNames() {
				if subagents.IsTool(name) {
					t.Fatal("disabled tool remains callable", name)
				}
			}
		})
	}
}

func TestSubagentRoleUsesConfiguredSystemPrompt(t *testing.T) {
	s := roleTestSession(t, nil)
	s.sessionDir = t.TempDir()
	if err := os.WriteFile(filepath.Join(s.CWD(), "review-system.md"), []byte("You are the delegated review role."), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.SettingsManager().UpdateGlobal(func(settings *Settings) {
		if settings.ModelTags == nil {
			settings.ModelTags = map[string]modelroles.Tag{}
		}
		tag := settings.ModelTags["review"]
		tag.SetSystemPrompt("review-system.md")
		settings.ModelTags["review"] = tag
	}); err != nil {
		t.Fatal(err)
	}
	child, err := s.createSubagent(context.Background(), subagents.Invocation{ID: "review-child", CWD: t.TempDir(), Config: subagents.Config{Name: "agent", PromptMode: "append"}, Params: subagents.Params{Model: "@review"}})
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()
	session, ok := child.(subagentSession)
	if !ok {
		t.Fatalf("child type %T", child)
	}
	if prompt := session.systemPrompt(); !strings.Contains(prompt, "You are the delegated review role.") {
		t.Fatalf("role prompt missing from child system prompt: %s", prompt)
	}
}

func TestRefreshSubagentToolsAppliesRoleVisibility(t *testing.T) {
	t.Setenv("PI_OFFLINE", "1")
	t.Setenv("PIG_HOME", t.TempDir())
	cwd, dir := t.TempDir(), t.TempDir()
	if err := subagents.SaveSettings(cwd, map[string]any{"enabled": false}); err != nil {
		t.Fatal(err)
	}
	svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: dir, SettingsManager: NewInMemorySettingsManager(Settings{})})
	if err != nil {
		t.Fatal(err)
	}
	defer svcs.Close()
	s, err := NewSession(svcs, SessionOptions{NoSession: true, ResourceLoader: NoResources})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.DispatchSlash("/subagents on"); err != nil {
		t.Fatal(err)
	}
	schema := func() map[string]any {
		t.Helper()
		s.toolRegistryMu.RLock()
		definition, ok := s.toolDefinitionLocked("new_subagent")
		s.toolRegistryMu.RUnlock()
		if !ok {
			t.Fatal("new_subagent missing")
		}
		var parameters map[string]any
		if err := json.Unmarshal(definition.Parameters, &parameters); err != nil {
			t.Fatal(err)
		}
		return parameters
	}
	roles := func() []string {
		props := schema()["properties"].(map[string]any)
		values := props["role"].(map[string]any)["enum"].([]any)
		out := make([]string, 0, len(values))
		for _, value := range values {
			out = append(out, value.(string))
		}
		return out
	}
	if slices.Contains(roles(), "@review") {
		t.Fatalf("review visible before tagging: %v", roles())
	}
	if err := s.SettingsManager().UpdateGlobal(func(settings *Settings) {
		if settings.ModelTags == nil {
			settings.ModelTags = map[string]modelroles.Tag{}
		}
		tag := settings.ModelTags["review"]
		tag.SetSubagent(true)
		settings.ModelTags["review"] = tag
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.RefreshSubagentTools(); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(roles(), "@review") {
		t.Fatalf("review missing after tagging: %v", roles())
	}
}
