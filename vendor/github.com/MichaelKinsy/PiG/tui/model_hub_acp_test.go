package tui

// ompig-slim addition: the ACP harness section of the model hub sidebar.

import (
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/modelroles"
)

func TestModelHubGroupsACPHarnessesInTheirOwnSection(t *testing.T) {
	harness := &ai.Model{ID: "opus", ProviderMeta: ai.ProviderMetadata{ProviderID: "acp-claude", API: ai.APIACP}}
	items := []ModelSelectorItem{{Provider: "acp-claude", ID: "opus", Model: harness}, {Provider: "openai", ID: "gpt"}}
	config := modelroles.Config{ModelRoles: map[string]string{}}
	h := NewModelHub(ModelHubConfig{
		Models: items, AllModels: items, Providers: []string{"acp-devin"}, Height: func() int { return 30 },
		Snapshot: func() (modelroles.Config, map[string][]string) { return config.Clone(), nil },
		Resolve:  func(s string) (string, error) { return config.Resolve(s, "") },
	})
	ids := []string{}
	for _, entry := range h.entries {
		ids = append(ids, entry.id)
	}
	got := strings.Join(ids, ",")
	want := "roles,all,separator:acp,provider:acp-claude,provider:acp-devin,separator:false,provider:openai"
	if got != want {
		t.Fatalf("sidebar = %s, want %s", got, want)
	}
	for _, entry := range h.entries {
		if entry.provider == "acp-devin" && entry.locked {
			t.Fatal("a detected harness without discovered models must not read as signed out")
		}
	}
	frame := strings.Join(h.Render(100), "\n")
	if !strings.Contains(frame, "ACP") || !strings.Contains(frame, "claude") {
		t.Fatalf("sidebar does not label the ACP section:\n%s", frame)
	}
	if cells := GetModelMetricCells(harness); cells.Cost != acpCostLabel {
		t.Fatalf("harness cost cell = %q, want the plan label rather than free", cells.Cost)
	}
}
