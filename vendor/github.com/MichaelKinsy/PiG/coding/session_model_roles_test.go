package coding

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	_ "github.com/MichaelKinsy/PiG/ai/all"
	icodingagent "github.com/MichaelKinsy/PiG/internal/codingagent"
	"github.com/MichaelKinsy/PiG/internal/modelroles"
)

// roleTestSession builds a real session with fixture-only credentials; tests never call a provider.
func roleTestSession(t *testing.T, chains map[string][]string) *Session {
	t.Helper()
	t.Setenv("PI_OFFLINE", "1")
	t.Setenv("PIG_HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "fixture-not-a-real-key")
	settings := Settings{Config: modelroles.Config{ModelRoles: map[string]string{"default": "openai/gpt-4o", "review": "openai/gpt-4o"}, CycleOrder: []string{"review", "default"}}, Retry: &icodingagent.RetrySettingsJSON{FallbackChains: chains}}
	sm := NewInMemorySettingsManager(settings)
	services, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: t.TempDir(), AgentDir: t.TempDir(), SettingsManager: sm})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { services.Close() })
	model, err := BuildModel("@review", services)
	if err != nil {
		t.Fatal(err)
	}
	session, err := NewSession(services, SessionOptions{Model: model, ModelRole: "review", NoSession: true, NoTools: "all", ResourceLoader: NoResources})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

// appendRoleFailure reproduces a persisted failed response before post-run recovery.
func appendRoleFailure(t *testing.T, s *Session, text string) *agent.AssistantMessage {
	t.Helper()
	m := &agent.AssistantMessage{Role: "assistant", Provider: "openai", ModelID: s.Model().ID, StopReason: ai.StopReasonError, ErrorMessage: text}
	msg := agent.AgentMessage{Assistant: m}
	if _, err := s.inner.AppendMessage(msg); err != nil {
		t.Fatal(err)
	}
	s.agent.SetMessages(s.inner.BuildContext(nil))
	return m
}

// TestCompactionUsesAssignedCompactRole verifies compaction can use a separate assigned model.
func TestCompactionUsesAssignedCompactRole(t *testing.T) {
	s := roleTestSession(t, nil)
	if err := s.SettingsManager().SetModelRole("compact", "openai/gpt-4o-mini", "global"); err != nil {
		t.Fatal(err)
	}
	model, err := s.compactionModel(s.Model())
	if err != nil {
		t.Fatal(err)
	}
	if model == nil || model.ID != "gpt-4o-mini" {
		t.Fatalf("compaction model=%v, want gpt-4o-mini", model)
	}
}

// TestRoleFallbackRecovery checks actual model mutation, chain exhaustion, and logical identity.
func TestRoleFallbackRecovery(t *testing.T) {
	s := roleTestSession(t, map[string][]string{"review": {"missing/no-model", "openai/gpt-4o-mini:off", "openai/gpt-4o"}, "default": {"openai/gpt-4.1"}})
	s.mu.Lock()
	defer s.mu.Unlock()
	message := appendRoleFailure(t, s, "billing quota exceeded")
	hopped, err := s.tryModelFallback(context.Background(), message)
	if err != nil || !hopped || s.Model().ID != "gpt-4o-mini" || s.ActiveModelRole() != "review" || s.ThinkingLevel() != ai.ThinkingOff {
		t.Fatalf("hop=%v err=%v model=%v role=%s effort=%s", hopped, err, s.Model().ID, s.ActiveModelRole(), s.ThinkingLevel())
	}
	if got := branchModelRole(s.inner.GetContextBranch(), s.Model()); got != "review" {
		t.Fatalf("fallback lost persisted role: %q", got)
	}
	message = appendRoleFailure(t, s, "billing quota exceeded")
	if hopped, err = s.tryModelFallback(context.Background(), message); err != nil || hopped {
		t.Fatalf("chain wrapped: %v %v", hopped, err)
	}
}

// TestRoleEmptyChainAndOverflow ensures another role sharing a model cannot steal recovery.
func TestRoleEmptyChainAndOverflow(t *testing.T) {
	for _, tc := range []struct {
		name, errorText string
		chain           []string
	}{{"empty", "billing quota exceeded", []string{}}, {"overflow", "maximum context length exceeded", []string{"openai/gpt-4o-mini"}}} {
		t.Run(tc.name, func(t *testing.T) {
			s := roleTestSession(t, map[string][]string{"review": tc.chain, "default": {"openai/gpt-4o-mini"}})
			s.mu.Lock()
			defer s.mu.Unlock()
			message := appendRoleFailure(t, s, tc.errorText)
			if hopped, err := s.tryModelFallback(context.Background(), message); err != nil || hopped {
				t.Fatal(hopped, err)
			}
		})
	}
}

// TestRoleFallbackPolicy makes the independent enable and trigger settings effective.
func TestRoleFallbackPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, trigger, errorText string
		disabled                 bool
	}{{"disabled", "any", "billing quota exceeded", true}, {"usage only", "usage-limit", "network error", false}, {"except usage", "except-usage-limit", "billing quota exceeded", false}} {
		t.Run(tc.name, func(t *testing.T) {
			s := roleTestSession(t, map[string][]string{"review": {"openai/gpt-4o-mini"}})
			if err := s.SettingsManager().UpdateGlobal(func(settings *Settings) {
				settings.Retry.ModelFallback = new(!tc.disabled)
				settings.Retry.FallbackOn = tc.trigger
			}); err != nil {
				t.Fatal(err)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			message := appendRoleFailure(t, s, tc.errorText)
			if hopped, err := s.tryModelFallback(context.Background(), message); err != nil || hopped {
				t.Fatal(hopped, err)
			}
		})
	}
}

// TestRoleCycleRemovedScopes reproduces an old scoped-N cycle after its roles
// were removed and Default/Smol reassigned. Both directions switch real models,
// while intentional empty cycles remain disabled and reads never rewrite settings.
func TestRoleCycleRemovedScopes(t *testing.T) {
	s := roleTestSession(t, nil)
	if err := s.SettingsManager().UpdateGlobal(func(settings *Settings) {
		settings.ModelRoles = map[string]string{"default": "openai/gpt-4o:off", "smol": "openai/gpt-4o-mini:off"}
		settings.CycleOrder = []string{"scoped-1", "scoped-2", "scoped-3", "scoped-4"}
	}); err != nil {
		t.Fatal(err)
	}
	for _, direction := range []string{"forward", "backward"} {
		for _, want := range []string{"smol", "default", "smol", "default"} {
			result, err := s.CycleModel(direction)
			if err != nil || result == nil || s.ActiveModelRole() != want {
				t.Fatalf("%s: result=%v err=%v role=%s want=%s", direction, result, err, s.ActiveModelRole(), want)
			}
			id := "gpt-4o"
			if want == "smol" {
				id = "gpt-4o-mini"
			}
			if s.Model().ID != id || s.ThinkingLevel() != ai.ThinkingOff {
				t.Fatalf("model=%s thinking=%s", s.Model().ID, s.ThinkingLevel())
			}
		}
	}
	if got := s.SettingsManager().Get().CycleOrder; len(got) != 4 || got[0] != "scoped-1" {
		t.Fatal("cycling rewrote saved settings", got)
	}
	if err := s.SettingsManager().SetRoleCycleOrder([]string{}, "global"); err != nil {
		t.Fatal(err)
	}
	if result, err := s.CycleModel("forward"); err != nil || result != nil {
		t.Fatalf("disabled cycle switched: %v %v", result, err)
	}
}

// TestActiveModelRoleColorMatchesCatalog proves the footer's color source is the
// model manager's: both read Config.RoleInfo, so a built-in role, a modelTags
// override, and a role with no metadata at all report the same token in each.
func TestActiveModelRoleColorMatchesCatalog(t *testing.T) {
	s := roleTestSession(t, nil)
	if err := s.SettingsManager().UpdateGlobal(func(settings *Settings) {
		if settings.ModelTags == nil {
			settings.ModelTags = map[string]modelroles.Tag{}
		}
		settings.ModelTags["review"] = modelroles.Tag{Color: "accent"}
	}); err != nil {
		t.Fatal(err)
	}
	config := s.SettingsManager().Get().Config
	for _, role := range []string{"review", "default", "smol", "task"} {
		tag := *s.activeModelRole.Swap(&role)
		t.Cleanup(func() { s.activeModelRole.Store(&tag) })
		want := config.RoleInfo(role).Color
		if got := s.ActiveModelRoleColor(); got != want {
			t.Fatalf("role %s: footer color %q, catalog color %q", role, got, want)
		}
	}
	// No role has no color: the footer renders the bare model name, so an empty
	// string must not degrade into the default role's hue.
	empty := ""
	s.activeModelRole.Store(&empty)
	if got := s.ActiveModelRoleColor(); got != "" {
		t.Fatalf("roleless session reported color %q", got)
	}
}

// TestRoleCycleSharedModel verifies role identity is not inferred from physical model equality.
func TestRoleCycleSharedModel(t *testing.T) {
	s := roleTestSession(t, nil)
	for _, want := range []string{"default", "review"} {
		result, err := s.CycleModel("forward")
		if err != nil || result == nil || s.ActiveModelRole() != want {
			t.Fatalf("result=%v err=%v role=%s want=%s", result, err, s.ActiveModelRole(), want)
		}
	}
}

func TestRoleSystemPromptReplacesRootPrompt(t *testing.T) {
	s := roleTestSession(t, nil)
	// Interactive sessions start with a caller-built structured prompt and an
	// explicit resource snapshot. Keep one that still renders the base options
	// exactly, as the CLI supplies it.
	s.systemPromptResources.Store(&SystemPromptResources{})
	s.SetSystemPromptSections(s.baseSystemSections)
	if err := s.SettingsManager().UpdateGlobal(func(settings *Settings) {
		if settings.ModelTags == nil {
			settings.ModelTags = map[string]modelroles.Tag{}
		}
		tag := settings.ModelTags["review"]
		tag.SetSystemPrompt("You are the review role.")
		settings.ModelTags["review"] = tag
	}); err != nil {
		t.Fatal(err)
	}
	complete, err := s.BeginModelChange(context.Background(), s.Model(), "user", ModelMutationOptions{Role: "review"})
	if err != nil {
		t.Fatal(err)
	}
	if complete != nil {
		complete()
	}
	options := s.baseSystemPromptOptions.Load()
	if options == nil || options.CustomPrompt != "You are the review role." || !options.CustomPromptSet {
		t.Fatalf("role prompt not applied after role switch: %+v", options)
	}
	if prompt := s.systemPrompt(); !strings.Contains(prompt, "You are the review role.") {
		t.Fatalf("rendered root prompt not rebuilt after role switch: %s", prompt)
	}
	complete, err = s.BeginModelChange(context.Background(), s.Model(), "user", ModelMutationOptions{Role: "default"})
	if err != nil {
		t.Fatal(err)
	}
	if complete != nil {
		complete()
	}
	if prompt := s.systemPrompt(); strings.Contains(prompt, "You are the review role.") {
		t.Fatalf("rendered root prompt kept the switched-away role prompt: %s", prompt)
	}
}

func TestRoleSystemPromptReadsPromptFile(t *testing.T) {
	s := roleTestSession(t, nil)
	path := filepath.Join(s.CWD(), "research-system.md")
	if err := os.WriteFile(path, []byte("You are the research role."), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.SettingsManager().UpdateGlobal(func(settings *Settings) {
		if settings.ModelTags == nil {
			settings.ModelTags = map[string]modelroles.Tag{}
		}
		tag := settings.ModelTags["review"]
		tag.SetSystemPrompt("research-system.md")
		settings.ModelTags["review"] = tag
	}); err != nil {
		t.Fatal(err)
	}
	options := s.buildSystemPromptOptions(nil)
	if options.CustomPrompt != "You are the research role." {
		t.Fatalf("file prompt = %q", options.CustomPrompt)
	}
}
