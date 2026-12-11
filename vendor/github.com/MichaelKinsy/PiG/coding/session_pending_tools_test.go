package coding

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding/extension"
	icodingagent "github.com/MichaelKinsy/PiG/internal/codingagent"
)

func newSessionWithPendingTool(t *testing.T) (*Session, func(context.Context) error) {
	t.Helper()
	t.Setenv("PI_OFFLINE", "1")
	t.Setenv("PIG_HOME", t.TempDir())
	agentDir, cwd := t.TempDir(), t.TempDir()
	settings := icodingagent.NewInMemorySettingsManager(Settings{})
	services, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{
		CWD: cwd, AgentDir: agentDir, SettingsManager: settings,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { services.Close() })
	var lateAPI extension.API
	inactive := false
	toolDefinition := extension.ToolDefinition{
		Name: "mcp__fixture__search", Label: "Search", Description: "Search fixture", DefaultActive: &inactive,
		Parameters: json.RawMessage(`{"type":"object","properties":{}}`),
		Execute: func(context.Context, string, json.RawMessage, extension.AgentToolUpdateCallback) (extension.AgentToolResult, error) {
			return extension.AgentToolResult{}, nil
		},
	}
	loader := NewDefaultResourceLoader(DefaultResourceLoaderOptions{
		CWD: cwd, AgentDir: agentDir, SettingsManager: settings,
		NoExtensions: true, NoContextFiles: true, NoSkills: true, NoThemes: true, NoPromptTemplates: true,
		ExtensionFactories: []extension.InlineExtension{extension.NamedInlineExtension{
			Name: "late-tools",
			Factory: func(pi extension.API) error {
				lateAPI = pi
				return nil
			},
		}},
	})
	if err := loader.Reload(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { loader.Close() })
	session, err := NewSession(services, SessionOptions{
		NoSession: true, ResourceLoader: loader, InitialActiveToolNames: []string{"read", "bash"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })

	transcript := []agent.AgentMessage{{System: &ai.SystemMessage{ToolsAdded: []ai.ToolSchema{
		{Name: "read"}, {Name: "mcp__fixture__search"},
	}}}}
	session.applyTranscriptTools(transcript, nil)
	if !slices.Contains(session.ActiveToolNames(), "read") {
		t.Fatalf("restored tools omit read: %v", session.ActiveToolNames())
	}
	// A newly selected tool that was not in the restored loadout can be removed
	// without replacing the restored loadout's still-pending MCP tool.
	session.SetActiveToolsByName([]string{"read", "bash"})
	if !slices.Contains(session.ActiveToolNames(), "bash") {
		t.Fatalf("fixture tools omit bash: %v", session.ActiveToolNames())
	}
	lateRegistration := func(context.Context) error {
		lateAPI.RegisterTool(toolDefinition)
		return nil
	}
	return session, lateRegistration
}

func TestSetActiveToolsKeepsPendingToolsWhenNewToolDeactivated(t *testing.T) {
	session, lateRegistration := newSessionWithPendingTool(t)
	session.SetActiveToolsByName([]string{"read"})
	if err := lateRegistration(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(session.ActiveToolNames(), "mcp__fixture__search") {
		t.Fatalf("late-registered restored tool missing: %v", session.ActiveToolNames())
	}
}

func TestSetActiveToolsDropsPendingToolsWhenRestoredToolDeactivated(t *testing.T) {
	session, lateRegistration := newSessionWithPendingTool(t)
	session.SetActiveToolsByName([]string{"bash"})
	if err := lateRegistration(t.Context()); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(session.ActiveToolNames(), "mcp__fixture__search") {
		t.Fatalf("deactivated restored tool returned: %v", session.ActiveToolNames())
	}
}
